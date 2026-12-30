package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
)

const (
	openAIBaseURL     = "https://api.openai.com/v1"
	maxOpenAIErrorLen = 1 << 20
)

// OpenAIOption configures an OpenAI client.
type OpenAIOption func(*OpenAI)

// WithOpenAIBaseURL overrides the API base URL (without a trailing slash).
func WithOpenAIBaseURL(baseURL string) OpenAIOption {
	return func(c *OpenAI) {
		c.baseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithOpenAIHTTPClient overrides the HTTP client used for API requests.
func WithOpenAIHTTPClient(client *http.Client) OpenAIOption {
	return func(c *OpenAI) {
		if client != nil {
			c.client = client
		}
	}
}

// OpenAI implements Client with the OpenAI Responses API.
type OpenAI struct {
	client  *http.Client
	baseURL string
	apiKey  string
	model   string
	effort  string
	usage   Usage
}

func NewOpenAI(apiKey, model, effort string, opts ...OpenAIOption) *OpenAI {
	c := &OpenAI{
		client:  &http.Client{Timeout: 5 * time.Minute},
		baseURL: openAIBaseURL,
		apiKey:  apiKey,
		model:   model,
		effort:  effort,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *OpenAI) Model() string { return c.model }
func (c *OpenAI) Usage() Usage  { return c.usage }

func (c *OpenAI) Score(ctx context.Context, r Request) (*Score, error) {
	var s Score
	err := c.ask(ctx, scorePrompt, r.Resume, scoreUserMessage(r), "job_score", scoreSchema, &s, func() error {
		return validateScore(&s)
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *OpenAI) Tailor(ctx context.Context, r Request, s *Score) ([]resume.Edit, error) {
	user, err := tailorUserMessage(r, s)
	if err != nil {
		return nil, err
	}
	var out struct {
		Lines []resume.Edit `json:"lines"`
	}
	err = c.ask(ctx, tailorPrompt, r.Resume, user, "resume_tailor", tailorSchema, &out, func() error {
		return validateTailor(out.Lines)
	})
	return out.Lines, err
}

func (c *OpenAI) DraftAnswers(ctx context.Context, r Request, questions []ApplicationQuestion) ([]ApplicationAnswer, error) {
	if len(questions) == 0 {
		return nil, nil
	}
	user, err := draftUserMessage(r, questions)
	if err != nil {
		return nil, err
	}
	var out struct {
		Answers []ApplicationAnswer `json:"answers"`
	}
	err = c.ask(ctx, draftPrompt, r.Resume, user, "application_answers", draftSchema, &out, func() error {
		return validateDraft(out.Answers, questions)
	})
	return out.Answers, err
}

type openAIRequest struct {
	Model           string           `json:"model"`
	Instructions    string           `json:"instructions"`
	Input           string           `json:"input"`
	MaxOutputTokens int              `json:"max_output_tokens"`
	Store           bool             `json:"store"`
	Reasoning       *openAIReasoning `json:"reasoning,omitempty"`
	Text            openAITextConfig `json:"text"`
}

type openAIReasoning struct {
	Effort string `json:"effort"`
}

type openAITextConfig struct {
	Format openAITextFormat `json:"format"`
}

type openAITextFormat struct {
	Type   string         `json:"type"`
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema map[string]any `json:"schema"`
}

type openAIResponse struct {
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Output []struct {
		Content []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"output"`
	Usage struct {
		InputTokens        int64 `json:"input_tokens"`
		OutputTokens       int64 `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens     int64 `json:"cached_tokens"`
			CacheWriteTokens int64 `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

func (c *OpenAI) ask(ctx context.Context, system, resumeText, user, schemaName string, schema map[string]any, out any, valid func() error) error {
	payload := openAIRequest{
		Model: c.model,
		// Keep the static prompt and redacted resume together at the prefix for
		// prompt caching, and keep untrusted job postings out of instructions.
		Instructions:    system + "\n\n<resume>\n" + resumeText + "\n</resume>",
		Input:           user,
		MaxOutputTokens: maxTokens,
		Store:           false,
		Text: openAITextConfig{
			Format: openAITextFormat{
				Type:   "json_schema",
				Name:   schemaName,
				Strict: true,
				Schema: schema,
			},
		},
	}
	if c.effort != "" && supportsOpenAIReasoning(c.model) {
		payload.Reasoning = &openAIReasoning{Effort: c.effort}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("OpenAI API: encode request: %w", err)
	}

	var problem error
	for range attempts {
		resp, err := c.do(ctx, body)
		if err != nil {
			return err
		}

		uncached := max(int64(0), resp.Usage.InputTokens-resp.Usage.InputTokensDetails.CachedTokens)
		c.usage.Input += uncached
		c.usage.CacheRead += resp.Usage.InputTokensDetails.CachedTokens
		c.usage.CacheWrite += resp.Usage.InputTokensDetails.CacheWriteTokens
		c.usage.Output += resp.Usage.OutputTokens

		if resp.Status == "incomplete" {
			reason := ""
			if resp.IncompleteDetails != nil {
				reason = resp.IncompleteDetails.Reason
			}
			if reason == "content_filter" {
				return fmt.Errorf("%w: the request was declined", ErrJob)
			}
			problem = fmt.Errorf("%w: incomplete answer (%s)", ErrJob, reason)
			continue
		}
		if resp.Status != "completed" {
			msg := resp.Status
			if resp.Error != nil && resp.Error.Message != "" {
				msg = resp.Error.Message
			}
			problem = fmt.Errorf("%w: incomplete answer (%s)", ErrJob, msg)
			continue
		}

		var text strings.Builder
		for _, item := range resp.Output {
			for _, content := range item.Content {
				if content.Type == "refusal" {
					return fmt.Errorf("%w: the request was declined", ErrJob)
				}
				if content.Type == "output_text" {
					text.WriteString(content.Text)
				}
			}
		}

		if err := json.Unmarshal([]byte(text.String()), out); err != nil {
			problem = fmt.Errorf("%w: the answer was not valid JSON", ErrJob)
			continue
		}
		if err := valid(); err != nil {
			problem = fmt.Errorf("%w: %w", ErrJob, err)
			continue
		}
		return nil
	}
	return problem
}

func (c *OpenAI) do(ctx context.Context, body []byte) (*openAIResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/responses", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("OpenAI API: %s", c.sanitize(err.Error()))
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	res, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("OpenAI API: %s", c.sanitize(err.Error()))
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, maxOpenAIErrorLen))
		var apiErr struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(res.Status)
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error.Message != "" {
			msg = fmt.Sprintf("HTTP %d: %s", res.StatusCode, apiErr.Error.Message)
		}
		return nil, fmt.Errorf("OpenAI API: %s", c.sanitize(msg))
	}

	var out openAIResponse
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("OpenAI API: decode response: %s", c.sanitize(err.Error()))
	}
	return &out, nil
}

func (c *OpenAI) sanitize(s string) string {
	if c.apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiKey, "[REDACTED]")
}

func supportsOpenAIReasoning(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{"gpt-5", "gpt-6", "codex", "o1", "o3", "o4"} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

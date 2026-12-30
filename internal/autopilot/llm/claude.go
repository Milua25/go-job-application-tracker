package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Claude implements Client with the Anthropic API.
type Claude struct {
	client anthropic.Client
	model  string
	effort string
	usage  Usage
}

func NewClaude(apiKey, model, effort string, opts ...option.RequestOption) *Claude {
	return &Claude{
		client: anthropic.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)...),
		model:  model, effort: effort,
	}
}

func (c *Claude) Model() string { return c.model }
func (c *Claude) Usage() Usage  { return c.usage }

func (c *Claude) Score(ctx context.Context, r Request) (*Score, error) {
	var s Score
	err := c.ask(ctx, scorePrompt, r.Resume, scoreUserMessage(r), scoreSchema, &s, func() error {
		return validateScore(&s)
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Claude) Tailor(ctx context.Context, r Request, s *Score) ([]resume.Edit, error) {
	user, err := tailorUserMessage(r, s)
	if err != nil {
		return nil, err
	}
	var out struct {
		Lines []resume.Edit `json:"lines"`
	}
	err = c.ask(ctx, tailorPrompt, r.Resume, user, tailorSchema, &out, func() error {
		return validateTailor(out.Lines)
	})
	return out.Lines, err
}

func (c *Claude) DraftAnswers(ctx context.Context, r Request, questions []ApplicationQuestion) ([]ApplicationAnswer, error) {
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
	err = c.ask(ctx, draftPrompt, r.Resume, user, draftSchema, &out, func() error {
		return validateDraft(out.Answers, questions)
	})
	return out.Answers, err
}

func (c *Claude) ask(ctx context.Context, system, resumeText, user string, schema map[string]any, out any, valid func() error) error {
	params := anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(c.model),
		MaxTokens: maxTokens,
		System: []anthropic.BetaTextBlockParam{
			{Text: system},
			// The resume is the same for every job in a run, so cache it.
			{Text: "<resume>\n" + resumeText + "</resume>", CacheControl: anthropic.NewBetaCacheControlEphemeralParam()},
		},
		Messages: []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(user))},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffort(c.effort),
			Format: anthropic.BetaJSONOutputFormatParam{Schema: schema},
		},
	}
	if supportsFallback(c.model) {
		// If a safety classifier declines a posting by mistake, let Anthropic
		// retry it on another Claude model.
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}

	var problem error
	for range attempts {
		msg, err := c.client.Beta.Messages.New(ctx, params)
		if err != nil {
			return fmt.Errorf("Anthropic API: %w", err)
		}
		c.usage.Input += msg.Usage.InputTokens
		c.usage.CacheWrite += msg.Usage.CacheCreationInputTokens
		c.usage.CacheRead += msg.Usage.CacheReadInputTokens
		c.usage.Output += msg.Usage.OutputTokens

		switch msg.StopReason {
		case anthropic.BetaStopReasonEndTurn:
		case anthropic.BetaStopReasonRefusal:
			return fmt.Errorf("%w: the request was declined", ErrJob)
		default:
			problem = fmt.Errorf("%w: incomplete answer (%s)", ErrJob, msg.StopReason)
			continue
		}
		text := ""
		for _, b := range msg.Content {
			if t, ok := b.AsAny().(anthropic.BetaTextBlock); ok {
				text = t.Text
			}
		}
		if err := json.Unmarshal([]byte(text), out); err != nil {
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

func supportsFallback(model string) bool {
	return strings.HasPrefix(model, "claude-opus-5") || strings.HasPrefix(model, "claude-fable-5") ||
		model == "claude-sonnet-5-5" || model == "claude-sonnet-5-6"
}

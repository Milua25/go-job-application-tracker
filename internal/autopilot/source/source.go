// Package source fetches job postings from job search APIs and job boards.
package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

const (
	userAgent       = "autopilot-job-fetcher/1.0"
	maxResponseSize = 50 << 20
)

// Query is what the user is looking for. Sources that cannot search return
// everything they have, and the caller filters it.
type Query struct {
	Roles         []string
	Keywords      []string
	Location      string
	IncludeRemote bool
}

// JobSource finds job postings. Find can return jobs together with an error
// when only part of the search failed.
type JobSource interface {
	Name() string
	Find(ctx context.Context, q Query) ([]*job.Job, error)
}

func NewHTTPClient() *http.Client {
	return &http.Client{Timeout: 45 * time.Second}
}

type statusError struct {
	code int
}

func (e *statusError) Error() string {
	switch e.code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("access refused (HTTP %d): check the API key and plan", e.code)
	case http.StatusNotFound:
		return "not found (HTTP 404)"
	case http.StatusTooManyRequests:
		return "rate limit or quota reached (HTTP 429)"
	default:
		return fmt.Sprintf("unexpected response (HTTP %d)", e.code)
	}
}

func hasStatus(err error, code int) bool {
	var se *statusError
	return errors.As(err, &se) && se.code == code
}

func getJSON(ctx context.Context, c *http.Client, url string, header http.Header, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &statusError{code: resp.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(out); err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	return nil
}

func postJSON(ctx context.Context, c *http.Client, target string, header http.Header, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &statusError{code: resp.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(out); err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	return nil
}

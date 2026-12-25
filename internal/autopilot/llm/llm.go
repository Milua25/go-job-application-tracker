// Package llm scores jobs and proposes resume edits with a language model.
package llm

import (
	"context"
	"errors"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
)

// Client is what matching needs from a language model.
type Client interface {
	Model() string
	Score(ctx context.Context, r Request) (*Score, error)
	Tailor(ctx context.Context, r Request, s *Score) ([]resume.Edit, error)
	Usage() Usage
}

// Request is the only data a Client may send. Resume and Job must already have
// the person's contact details removed.
type Request struct {
	Resume     string // from resume.Master.ForLLM
	Job        string // title, company, location and full description
	Preference string // where the person wants to work
}

type Score struct {
	Score        int           `json:"score"`
	Reasons      []string      `json:"reasons"`
	Requirements []Requirement `json:"requirements"`
}

const (
	Met     = "met"
	Partial = "partial"
	Missing = "missing"
)

type Requirement struct {
	Text     string   `json:"requirement"`
	Required bool     `json:"required"`
	Status   string   `json:"status"`
	Evidence []string `json:"evidence"`
	Terms    []string `json:"terms"`
}

// Usage counts tokens over the life of a Client.
type Usage struct {
	Input, CacheWrite, CacheRead, Output int64
}

// ErrJob marks a failure that concerns one job only; other errors, such as a
// bad API key, will affect every job.
var ErrJob = errors.New("the model could not process this job")

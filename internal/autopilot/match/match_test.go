package match_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memRepo struct {
	jobs    []*job.Job
	matches map[uuid.UUID]match.Match
}

func (r *memRepo) ListUnscored(_ context.Context, _ string, limit int) ([]*job.Job, int64, error) {
	var out []*job.Job
	for _, j := range r.jobs {
		done := false
		for _, m := range r.matches {
			done = done || m.JobID == j.ID
		}
		if !done {
			out = append(out, j)
		}
	}
	return out[:min(limit, len(out))], int64(len(out)), nil
}
func (r *memRepo) ListIncomplete(_ context.Context, _ string, threshold int) ([]*match.Match, error) {
	var out []*match.Match
	for _, m := range r.matches {
		if m.Score >= threshold && (m.ResumeMDPath == "" || m.ResumePDFPath == "") {
			out = append(out, &m)
		}
	}
	return out, nil
}
func (r *memRepo) GetJob(_ context.Context, id uuid.UUID) (*job.Job, error) {
	for _, j := range r.jobs {
		if j.ID == id {
			return j, nil
		}
	}
	return nil, job.ErrNotFound
}
func (r *memRepo) SaveMatch(_ context.Context, m *match.Match) error {
	r.matches[m.ID] = *m
	return nil
}
func (r *memRepo) CountNeedingDescription(context.Context) (int64, error) { return 0, nil }

type fakeLLM struct {
	scores        map[string]int // by job title
	err           map[string]error
	sent          []string
	scored, tails int
}

func (f *fakeLLM) Model() string    { return "fake" }
func (f *fakeLLM) Usage() llm.Usage { return llm.Usage{} }
func (f *fakeLLM) Score(_ context.Context, r llm.Request) (*llm.Score, error) {
	f.scored++
	f.sent = append(f.sent, r.Resume+r.Job+r.Preference)
	for title, err := range f.err {
		if strings.Contains(r.Job, title) {
			return nil, err
		}
	}
	s := &llm.Score{Reasons: []string{"r"}, Requirements: []llm.Requirement{
		{Text: "Go", Status: llm.Met, Evidence: []string{"L2"}},
		{Text: "Rust", Status: llm.Met, Evidence: []string{"L99"}, Terms: []string{"Rust"}},
	}}
	for title, n := range f.scores {
		if strings.Contains(r.Job, title) {
			s.Score = n
		}
	}
	return s, nil
}
func (f *fakeLLM) Tailor(context.Context, llm.Request, *llm.Score) ([]resume.Edit, error) {
	f.tails++
	return []resume.Edit{{ID: "L2", Text: "Wrote rust services"}}, nil
}
func (f *fakeLLM) DraftAnswers(context.Context, llm.Request, []llm.ApplicationQuestion) ([]llm.ApplicationAnswer, error) {
	return nil, nil
}

func setup(t *testing.T, f *fakeLLM, titles ...string) (*match.Runner, *memRepo, *bytes.Buffer) {
	t.Helper()
	m, err := resume.Parse("# Jordan Example\njordan@example.com\n\n## Work\n\n- Wrote services\n")
	require.NoError(t, err)
	repo := &memRepo{matches: map[uuid.UUID]match.Match{}}
	for _, title := range titles {
		j := &job.Job{ID: uuid.New(), Title: title, Company: "Acme/../..", Description: "Ask Jordan at jordan@example.com"}
		j.Prepare()
		repo.jobs = append(repo.jobs, j)
	}
	out := &bytes.Buffer{}
	return &match.Runner{Repo: repo, LLM: f, Master: m, OutputDir: filepath.Join(t.TempDir(), "output"),
		RenderPDF: func(context.Context, string) ([]byte, error) { return []byte("%PDF"), nil },
		Threshold: 70, Limit: 10, Out: out}, repo, out
}

func TestRun(t *testing.T) {
	f := &fakeLLM{scores: map[string]int{"Good": 80, "Poor": 30}}
	r, repo, out := setup(t, f, "Good", "Poor")
	require.NoError(t, r.Run(context.Background()))
	assert.Equal(t, 2, f.scored)
	assert.Equal(t, 1, f.tails, "only good matches are tailored")
	for _, h := range []string{"SCORE", "ID", "TITLE", "COMPANY", "RESUME"} {
		assert.Contains(t, out.String(), h)
	}
	assert.Contains(t, out.String(), "Good")
	assert.Contains(t, out.String(), "Poor")
	for _, s := range f.sent {
		assert.NotContains(t, s, "Jordan")
		assert.NotContains(t, s, "jordan@example.com")
	}

	var good match.Match
	for _, m := range repo.matches {
		if m.Score == 80 {
			good = m
		}
	}
	assert.Equal(t, llm.Missing, good.Requirements[1].Status, "evidence that does not exist cannot meet a requirement")
	md, err := os.ReadFile(good.ResumeMDPath)
	require.NoError(t, err)
	assert.Contains(t, string(md), "jordan@example.com")
	assert.Contains(t, string(md), "- Wrote services")
	assert.NotContains(t, string(md), "rust", "a missing skill must not be added")
	report, err := os.ReadFile(strings.TrimSuffix(good.ResumeMDPath, ".md") + ".changes.md")
	require.NoError(t, err)
	assert.Contains(t, string(report), "rust")
	assert.Equal(t, r.OutputDir, filepath.Dir(filepath.Dir(good.ResumeMDPath)), "a company name cannot change the folder")
	assert.Equal(t, "Jordan_Example_Good_Resume.md", filepath.Base(good.ResumeMDPath))
	assert.Equal(t, "Jordan_Example_Good_Resume.pdf", filepath.Base(good.ResumePDFPath))
	info, err := os.Stat(good.ResumePDFPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, r.Run(context.Background()))
	assert.Equal(t, 2, f.scored, "a second run costs nothing")
	assert.Equal(t, 1, f.tails)
}

func TestRun_Limit(t *testing.T) {
	f := &fakeLLM{}
	r, _, out := setup(t, f, "A", "B", "C")
	r.Limit = 2
	require.NoError(t, r.Run(context.Background()))
	assert.Equal(t, 2, f.scored)
	assert.Contains(t, out.String(), "1 more are waiting")
}

func TestRun_OneBadJobDoesNotStopTheRest(t *testing.T) {
	f := &fakeLLM{err: map[string]error{"Bad": llm.ErrJob}}
	r, repo, _ := setup(t, f, "Bad", "Fine")
	assert.ErrorIs(t, r.Run(context.Background()), llm.ErrJob)
	assert.Equal(t, 2, f.scored)
	assert.Len(t, repo.matches, 1)
}

func TestRun_StopsWhenTheAPIFails(t *testing.T) {
	f := &fakeLLM{err: map[string]error{"First": errors.New("401")}}
	r, _, out := setup(t, f, "First", "Second")
	assert.Error(t, r.Run(context.Background()))
	assert.Equal(t, 1, f.scored)
	assert.NotContains(t, out.String(), "SCORE", "no table header should print when no jobs were scored")
}

func TestRun_RetriesOnlyThePDFAndKeepsManualEdits(t *testing.T) {
	f := &fakeLLM{scores: map[string]int{"Good": 80}}
	r, repo, _ := setup(t, f, "Good")
	r.RenderPDF = func(context.Context, string) ([]byte, error) { return nil, errors.New("no Chrome") }
	assert.ErrorContains(t, r.Run(context.Background()), "no Chrome")
	for _, m := range repo.matches {
		require.NoError(t, os.WriteFile(m.ResumeMDPath, []byte("my edit"), 0o600))
	}

	rendered := ""
	r.RenderPDF = func(_ context.Context, md string) ([]byte, error) { rendered = md; return []byte("%PDF"), nil }
	require.NoError(t, r.Run(context.Background()))
	assert.Equal(t, "my edit", rendered)
	assert.Equal(t, 1, f.scored)
	assert.Equal(t, 1, f.tails)
}

func TestRun_SkipsOversizedDescriptions(t *testing.T) {
	f := &fakeLLM{}
	r, repo, _ := setup(t, f, "Big")
	repo.jobs[0].Description = strings.Repeat("x", 70_000)
	assert.ErrorIs(t, r.Run(context.Background()), llm.ErrJob)
	assert.Zero(t, f.scored)
}

func TestRun_CleansResumeFilename(t *testing.T) {
	f := &fakeLLM{scores: map[string]int{"Lead SRE": 85, "Lead, Software": 85}}
	r, repo, _ := setup(t, f, "Lead SRE — Platform (Remote)", "Lead, Software Development, DevOps")
	require.NoError(t, r.Run(context.Background()))
	require.Len(t, repo.matches, 2)
	var bases []string
	for _, m := range repo.matches {
		bases = append(bases, filepath.Base(m.ResumePDFPath))
		assert.Equal(t, r.OutputDir, filepath.Dir(filepath.Dir(m.ResumePDFPath)))
	}
	assert.ElementsMatch(t, []string{
		"Jordan_Example_Lead_SRE_Resume.pdf",
		"Jordan_Example_Lead_Software_Development_DevOps_Resume.pdf",
	}, bases)
}

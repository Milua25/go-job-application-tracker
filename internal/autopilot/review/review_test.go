package review_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/browser"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/review"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRepo struct {
	items     []*review.Item
	decisions map[uuid.UUID]review.Decision
	applied   []uuid.UUID
}

func (f *fakeRepo) SaveMatch(context.Context, *match.Match) error { return nil }
func (f *fakeRepo) ListForReview(context.Context, int, bool) ([]*review.Item, error) {
	return f.items, nil
}
func (f *fakeRepo) SaveDecision(_ context.Context, id uuid.UUID, d review.Decision) error {
	f.decisions[id] = d
	return nil
}
func (f *fakeRepo) RecordApplied(_ context.Context, j *job.Job, _ uuid.UUID, _ time.Time) error {
	f.applied = append(f.applied, j.ID)
	return nil
}
func (f *fakeRepo) FindUser(context.Context, string) (uuid.UUID, error) { return uuid.New(), nil }

type fakePage struct {
	res      browser.Result
	attached string
	closed   bool
	refills  int
}

func (p *fakePage) Fill(context.Context, resume.Contact) (browser.Result, error) { return p.res, nil }
func (p *fakePage) FillCurrent(context.Context, resume.Contact) (browser.Result, error) {
	p.refills++
	return p.res, nil
}
func (p *fakePage) AttachResume(_ context.Context, path string) error { p.attached = path; return nil }
func (p *fakePage) Close()                                            { p.closed = true }

type fixture struct {
	r        *review.Runner
	repo     *fakeRepo
	page     *fakePage
	out      *bytes.Buffer
	opened   []string
	rendered []string
	id       uuid.UUID
}

func setup(t *testing.T, answers ...string) *fixture {
	t.Helper()
	md := filepath.Join(t.TempDir(), "r.md")
	require.NoError(t, os.WriteFile(md, []byte("old"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(md), "r.pdf"), []byte("%PDF"), 0o600))
	j := &job.Job{ID: uuid.New(), Title: "SRE\x1b[2J", Company: "Acme", URL: "https://x.test/1", ApplyURL: "https://x.test/1/apply"}
	m := &match.Match{JobID: j.ID, Score: 82, Reasons: []string{"Good fit"}, ResumeMDPath: md,
		ResumePDFPath: filepath.Join(filepath.Dir(md), "r.pdf"),
		Requirements:  []llm.Requirement{{Text: "Rust", Required: true, Status: llm.Missing}, {Text: "Go", Status: llm.Met}}}
	f := &fixture{id: j.ID, out: &bytes.Buffer{}, page: &fakePage{res: browser.Result{Supported: true, CanAttach: true, Filled: []string{"email"}}},
		repo: &fakeRepo{items: []*review.Item{{Match: m, Job: j}}, decisions: map[uuid.UUID]review.Decision{}}}
	f.r = &review.Runner{
		Repo: f.repo, Out: f.out,
		Ask: func(string) (string, error) {
			if len(answers) == 0 {
				return "", io.EOF
			}
			a := answers[0]
			answers = answers[1:]
			return a, nil
		},
		Open: func(_ context.Context, u string) (review.Page, error) {
			f.opened = append(f.opened, u)
			return f.page, nil
		},
		RenderPDF: func(_ context.Context, s string) ([]byte, error) {
			f.rendered = append(f.rendered, s)
			return []byte("%PDF"), nil
		},
		EditFile: func(_ context.Context, p string) error { return os.WriteFile(p, []byte("edited"), 0o600) },
	}
	return f
}

func (f *fixture) run() error { return f.r.Run(context.Background(), 0, false) }

func TestApprove_RecordsOnlyAfterConfirmation(t *testing.T) {
	f := setup(t, "a", "y")
	require.NoError(t, f.run())
	assert.Equal(t, []string{"https://x.test/1/apply"}, f.opened)
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
	assert.Contains(t, f.page.attached, "r.pdf")
	assert.True(t, f.page.closed)
	for _, s := range []string{"Score: 82", "Good fit", "- Rust", "r.pdf", "https://x.test/1", "Filled in: email"} {
		assert.Contains(t, f.out.String(), s)
	}
	assert.NotContains(t, f.out.String(), "- Go (nice to have)")
	assert.NotContains(t, f.out.String(), "\x1b")
}

func TestApprove_NotSubmittedStaysApproved(t *testing.T) {
	f := setup(t, "a", "maybe", "n")
	require.NoError(t, f.run())
	assert.Empty(t, f.repo.applied)
	assert.Contains(t, f.page.attached, "r.pdf")
	assert.Equal(t, review.Approved, f.repo.decisions[f.id])
	assert.Contains(t, f.out.String(), "Please type one of")
}

func TestApprove_LostInputRecordsNothing(t *testing.T) {
	f := setup(t, "a")
	assert.ErrorIs(t, f.run(), io.EOF)
	assert.Empty(t, f.repo.applied)
	assert.True(t, f.page.closed)
}

func TestApprove_UnsupportedFormAndBrowserFailure(t *testing.T) {
	f := setup(t, "a", "n")
	f.page.res = browser.Result{}
	require.NoError(t, f.run())
	assert.Contains(t, f.out.String(), "not supported")

	f = setup(t, "a", "y")
	f.r.Open = func(context.Context, string) (review.Page, error) { return nil, errors.New("no Chrome") }
	require.NoError(t, f.run())
	assert.Contains(t, f.out.String(), "Open it yourself: https://x.test/1/apply")
	assert.Len(t, f.repo.applied, 1)
}

func TestSkipNextAndQuit(t *testing.T) {
	f := setup(t, "s")
	require.NoError(t, f.run())
	assert.Equal(t, review.Skipped, f.repo.decisions[f.id])
	for _, a := range []string{"n", "q"} {
		f = setup(t, a)
		require.NoError(t, f.run())
		assert.Empty(t, f.repo.decisions)
		assert.Empty(t, f.opened)
	}
}

func TestEdit_RemakesThePDF(t *testing.T) {
	f := setup(t, "e", "done", "q")
	require.NoError(t, f.run())
	assert.Equal(t, []string{"edited"}, f.rendered)

	f = setup(t, "e", "done", "q")
	f.r.RenderPDF = func(context.Context, string) ([]byte, error) { return nil, errors.New("no Chrome") }
	require.NoError(t, f.run())
	assert.Empty(t, f.repo.items[0].Match.ResumePDFPath, "an outdated PDF must not be offered")
	assert.Contains(t, f.out.String(), "no PDF yet")
}

func TestManualEditOutsideReviewIsNoticed(t *testing.T) {
	f := setup(t, "q")
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(f.repo.items[0].Match.ResumeMDPath, later, later))
	require.NoError(t, f.run())
	assert.Equal(t, []string{"old"}, f.rendered)
}

func TestShow_ColorsOurTextButNotThePostings(t *testing.T) {
	f := setup(t, "n")
	f.r.Color, f.r.Threshold = true, 70
	require.NoError(t, f.run())
	out := f.out.String()
	assert.Contains(t, out, "\x1b[32m82 of 100\x1b[0m")
	assert.Contains(t, out, "- \x1b[33mRust\x1b[0m")
	assert.NotContains(t, out, "\x1b[2J")
}

func TestApprove_FillCurrentOnDemand(t *testing.T) {
	f := setup(t, "a", "f", "y")
	require.NoError(t, f.run())
	assert.Equal(t, 1, f.page.refills)
	assert.Contains(t, f.page.attached, "r.pdf")
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
	assert.True(t, f.page.closed)
}

func TestApprove_TailorsOnDemandWhenBelowThreshold(t *testing.T) {
	// Approve flow: prompt asks to generate -> yes -> auto-attaches newly generated PDF.
	f := setup(t, "a", "y", "y")
	f.repo.items[0].Match.ResumeMDPath = ""
	f.repo.items[0].Match.ResumePDFPath = ""
	tailorCalls := 0
	dir := t.TempDir()
	md := filepath.Join(dir, "tailored.md")
	pdf := filepath.Join(dir, "tailored.pdf")
	f.r.Tailor = func(_ context.Context, _ *job.Job, m *match.Match) error {
		tailorCalls++
		require.NoError(t, os.WriteFile(md, []byte("tailored"), 0o600))
		require.NoError(t, os.WriteFile(pdf, []byte("%PDF"), 0o600))
		m.ResumeMDPath = md
		m.ResumePDFPath = pdf
		return nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 1, tailorCalls)
	assert.Equal(t, pdf, f.page.attached)
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)

	// Menu flow: [t]ailor generates the resume, then [e]dit becomes available.
	f = setup(t, "t", "e", "done", "q")
	f.repo.items[0].Match.ResumeMDPath = ""
	f.repo.items[0].Match.ResumePDFPath = ""
	tailorCalls = 0
	f.r.Tailor = func(_ context.Context, _ *job.Job, m *match.Match) error {
		tailorCalls++
		require.NoError(t, os.WriteFile(md, []byte("tailored"), 0o600))
		require.NoError(t, os.WriteFile(pdf, []byte("%PDF"), 0o600))
		m.ResumeMDPath = md
		m.ResumePDFPath = pdf
		return nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 1, tailorCalls)
	assert.Equal(t, []string{"edited"}, f.rendered)
	assert.Empty(t, f.opened)
}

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
	items       []*review.Item
	decisions   map[uuid.UUID]review.Decision
	applied     []uuid.UUID
	appliedJobs []*job.Job
	applyURLs   map[uuid.UUID]string
}

func (f *fakeRepo) SaveMatch(context.Context, *match.Match) error { return nil }
func (f *fakeRepo) ListForReview(context.Context, int, bool) ([]*review.Item, error) {
	return f.items, nil
}
func (f *fakeRepo) SaveDecision(_ context.Context, id uuid.UUID, d review.Decision) error {
	f.decisions[id] = d
	return nil
}
func (f *fakeRepo) UpdateApplyURL(_ context.Context, id uuid.UUID, u string) error {
	if f.applyURLs == nil {
		f.applyURLs = map[uuid.UUID]string{}
	}
	f.applyURLs[id] = u
	return nil
}
func (f *fakeRepo) RecordApplied(_ context.Context, j *job.Job, _ uuid.UUID, _ time.Time) error {
	copied := *j
	f.applied = append(f.applied, j.ID)
	f.appliedJobs = append(f.appliedJobs, &copied)
	return nil
}
func (f *fakeRepo) FindUser(context.Context, string) (uuid.UUID, error) { return uuid.New(), nil }

type fakePage struct {
	res       browser.Result
	attached  string
	closed    bool
	refills   int
	questions []browser.Question
	answers   map[string]string
}

func (p *fakePage) Fill(context.Context, resume.Contact) (browser.Result, error) { return p.res, nil }
func (p *fakePage) FillCurrent(context.Context, resume.Contact) (browser.Result, error) {
	p.refills++
	return p.res, nil
}
func (p *fakePage) ExtractQuestions(context.Context) ([]browser.Question, error) {
	return p.questions, nil
}
func (p *fakePage) FillAnswers(_ context.Context, answers map[string]string) ([]string, error) {
	p.answers = answers
	var ids []string
	for id, v := range answers {
		if v != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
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

func TestApprove_FallbackToSystemBrowserFromPrompt(t *testing.T) {
	f := setup(t, "a", "b", "y")
	var systemOpened []string
	f.r.OpenSystem = func(_ context.Context, u string) error {
		systemOpened = append(systemOpened, u)
		return nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, []string{"https://x.test/1/apply"}, f.opened)
	assert.True(t, f.page.closed)
	assert.Equal(t, []string{"https://x.test/1/apply"}, systemOpened)
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
	assert.Contains(t, f.out.String(), "Opened in your default browser.")
}

func TestUseSystemBrowserFlag(t *testing.T) {
	f := setup(t, "a", "y")
	var systemOpened []string
	f.r.OpenSystem = func(_ context.Context, u string) error {
		systemOpened = append(systemOpened, u)
		return nil
	}
	f.r.UseSystemBrowser = true
	require.NoError(t, f.run())
	assert.Empty(t, f.opened)
	assert.Equal(t, []string{"https://x.test/1/apply"}, systemOpened)
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
}

func TestBrowserOption_FailureStillAllowsConfirm(t *testing.T) {
	f := setup(t, "a", "y")
	f.r.OpenSystem = func(context.Context, string) error { return errors.New("no launcher") }
	f.r.UseSystemBrowser = true
	require.NoError(t, f.run())
	assert.Contains(t, f.out.String(), "Open it yourself: https://x.test/1/apply")
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
}

func TestApprove_EnterKeepsSavedURL(t *testing.T) {
	f := setup(t, "a", "y")
	f.r.AskOptional = func(string) (string, error) { return "", nil }
	require.NoError(t, f.run())
	assert.Equal(t, []string{"https://x.test/1/apply"}, f.opened)
	require.Len(t, f.repo.appliedJobs, 1)
	assert.Equal(t, "https://x.test/1", f.repo.appliedJobs[0].URL)
}

func TestApprove_CustomURLOverridesOpenAndRecord(t *testing.T) {
	f := setup(t, "a", "y")
	inputs := []string{"not-a-url", "https://job-boards.greenhouse.io/acme/jobs/999"}
	f.r.AskOptional = func(string) (string, error) {
		v := inputs[0]
		inputs = inputs[1:]
		return v, nil
	}
	require.NoError(t, f.run())
	assert.Contains(t, f.out.String(), "Please paste a full http:// or https:// URL")
	assert.Equal(t, []string{"https://job-boards.greenhouse.io/acme/jobs/999"}, f.opened)
	require.Len(t, f.repo.appliedJobs, 1)
	assert.Equal(t, "https://job-boards.greenhouse.io/acme/jobs/999", f.repo.appliedJobs[0].URL)
	assert.Equal(t, "https://job-boards.greenhouse.io/acme/jobs/999", f.repo.appliedJobs[0].ApplyURL)
}

func TestApprove_CustomURLUsedInBrowserFallback(t *testing.T) {
	f := setup(t, "a", "b", "y")
	custom := "https://jobs.ashbyhq.com/acme/123"
	f.r.AskOptional = func(string) (string, error) { return custom, nil }
	var systemOpened []string
	f.r.OpenSystem = func(_ context.Context, u string) error {
		systemOpened = append(systemOpened, u)
		return nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, []string{custom}, f.opened)
	assert.True(t, f.page.closed)
	assert.Equal(t, []string{custom}, systemOpened)
	require.Len(t, f.repo.appliedJobs, 1)
	assert.Equal(t, custom, f.repo.appliedJobs[0].URL)
}

func TestApprove_DraftAnswersOnDemand(t *testing.T) {
	f := setup(t, "a", "d", "y")
	f.page.questions = []browser.Question{
		{ID: "q1", Label: "Why do you want to join Acme?", Multiline: true},
	}
	draftCalls := 0
	f.r.Draft = func(_ context.Context, _ *job.Job, qs []browser.Question) (map[string]string, error) {
		draftCalls++
		require.Len(t, qs, 1)
		return map[string]string{"q1": "I build reliable Kubernetes platforms."}, nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 1, draftCalls)
	assert.Equal(t, map[string]string{"q1": "I build reliable Kubernetes platforms."}, f.page.answers)
	assert.Contains(t, f.out.String(), "Why do you want to join Acme?")
	assert.Contains(t, f.out.String(), "I build reliable Kubernetes platforms.")
	assert.Contains(t, f.out.String(), "[filled]")
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
}

func TestApprove_DraftAnswersWhenNoneFound(t *testing.T) {
	f := setup(t, "a", "d", "n")
	draftCalls := 0
	f.r.Draft = func(context.Context, *job.Job, []browser.Question) (map[string]string, error) {
		draftCalls++
		return nil, nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 0, draftCalls)
	assert.Contains(t, f.out.String(), "No unanswered custom text questions found")
}

func TestPrev_GoesBackToPreviousMatch(t *testing.T) {
	f := setup(t, "s", "p", "a", "y", "q")
	dir := filepath.Dir(f.repo.items[0].Match.ResumeMDPath)
	j2 := &job.Job{ID: uuid.New(), Title: "Second Role", Company: "Beta", URL: "https://x.test/2", ApplyURL: "https://x.test/2/apply"}
	m2 := &match.Match{JobID: j2.ID, Score: 75, Reasons: []string{"Second"}, ResumeMDPath: f.repo.items[0].Match.ResumeMDPath, ResumePDFPath: filepath.Join(dir, "r.pdf")}
	f.repo.items = append(f.repo.items, &review.Item{Match: m2, Job: j2})

	require.NoError(t, f.run())
	assert.Equal(t, []string{"https://x.test/1/apply"}, f.opened)
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
	assert.Contains(t, f.out.String(), "You skipped this earlier.")
	_, j2Decided := f.repo.decisions[j2.ID]
	assert.False(t, j2Decided)
}

func TestApprove_BackFromURLPromptCancelsWithoutOpening(t *testing.T) {
	f := setup(t, "a", "s")
	f.r.AskOptional = func(string) (string, error) { return "back", nil }
	require.NoError(t, f.run())
	assert.Empty(t, f.opened)
	assert.Equal(t, review.Skipped, f.repo.decisions[f.id])
}

func TestApprove_BackFromBelowThresholdTailorPrompt(t *testing.T) {
	f := setup(t, "a", "b", "q")
	f.repo.items[0].Match.ResumeMDPath = ""
	f.repo.items[0].Match.ResumePDFPath = ""
	tailorCalls := 0
	f.r.Tailor = func(context.Context, *job.Job, *match.Match) error {
		tailorCalls++
		return nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 0, tailorCalls)
	assert.Empty(t, f.opened)
	assert.Empty(t, f.repo.decisions)
}

func TestApprove_AutoOpensDirectATSWithoutPrompt(t *testing.T) {
	f := setup(t, "a", "y")
	askCalls := 0
	f.r.IsDirectATS = func(string) bool { return true }
	f.r.AskOptional = func(string) (string, error) {
		askCalls++
		return "", nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 0, askCalls)
	assert.Equal(t, []string{"https://x.test/1/apply"}, f.opened)
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
}

func TestApprove_AggregatorPromptsAndPersistsApplyURL(t *testing.T) {
	f := setup(t, "a", "y")
	direct := "https://job-boards.greenhouse.io/acme/jobs/42"
	f.r.IsDirectATS = func(u string) bool { return u == direct }
	f.r.AskOptional = func(string) (string, error) { return direct, nil }
	require.NoError(t, f.run())
	assert.Equal(t, direct, f.repo.applyURLs[f.id])
	assert.Equal(t, []string{direct}, f.opened)
}

func TestApprove_URLOverrideAfterOpening(t *testing.T) {
	f := setup(t, "a", "u", "y")
	direct := "https://jobs.lever.co/acme/99"
	f.r.IsDirectATS = func(string) bool { return true }
	f.r.AskOptional = func(string) (string, error) { return direct, nil }
	require.NoError(t, f.run())
	assert.Equal(t, []string{"https://x.test/1/apply", direct}, f.opened)
	assert.Equal(t, direct, f.repo.applyURLs[f.id])
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
}

func TestSystemBrowser_CopiesResumeRevealsAndDraftsManual(t *testing.T) {
	f := setup(t, "a", "b", "r", "d", "y")
	f.r.Contact = resume.Contact{FullName: "Jordan Example", Email: "jordan@example.com"}
	var copied []string
	var revealed []string
	f.r.OpenSystem = func(context.Context, string) error { return nil }
	f.r.CopyClipboard = func(_ context.Context, text string) error {
		copied = append(copied, text)
		return nil
	}
	f.r.RevealFile = func(_ context.Context, path string) error {
		revealed = append(revealed, path)
		return nil
	}
	f.r.AskOptional = func(label string) (string, error) {
		if label == `Paste the application question (or type "back")` {
			return "Why Acme?", nil
		}
		return "", nil
	}
	f.r.Draft = func(_ context.Context, _ *job.Job, qs []browser.Question) (map[string]string, error) {
		require.Len(t, qs, 1)
		return map[string]string{"q1": "I build reliable cloud platforms."}, nil
	}
	require.NoError(t, f.run())
	assert.True(t, f.page.closed)
	require.Len(t, copied, 2)
	assert.Contains(t, copied[0], "r.pdf")
	assert.Equal(t, "I build reliable cloud platforms.", copied[1])
	require.Len(t, revealed, 1)
	assert.Contains(t, revealed[0], "r.pdf")
	assert.Contains(t, f.out.String(), "Quick-copy contact card:")
	assert.Contains(t, f.out.String(), "jordan@example.com")
	assert.Contains(t, f.out.String(), "Drafted answer copied to clipboard")
}

type fakeBridge struct {
	connected bool
	fillCalls int
	qs        []browser.Question
	answers   map[string]string
}

func (b *fakeBridge) Connected() bool { return b.connected }
func (b *fakeBridge) Fill(context.Context, resume.Contact) (browser.Result, error) {
	b.fillCalls++
	return browser.Result{Supported: true, Filled: []string{"email", "EEO (gender)"}}, nil
}
func (b *fakeBridge) ExtractQuestions(context.Context) ([]browser.Question, error) {
	return b.qs, nil
}
func (b *fakeBridge) FillAnswers(_ context.Context, answers map[string]string) ([]string, error) {
	b.answers = answers
	var ids []string
	for id := range answers {
		ids = append(ids, id)
	}
	return ids, nil
}

func TestApprove_AutoDraftsOnOpenWhenEnabled(t *testing.T) {
	f := setup(t, "a", "y")
	f.r.AutoDraft = true
	f.page.questions = []browser.Question{{ID: "q1", Label: "Cover letter", Multiline: true}}
	draftCalls := 0
	f.r.Draft = func(_ context.Context, _ *job.Job, qs []browser.Question) (map[string]string, error) {
		draftCalls++
		return map[string]string{"q1": "Short cover note."}, nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 1, draftCalls)
	assert.Equal(t, map[string]string{"q1": "Short cover note."}, f.page.answers)
	assert.Contains(t, f.out.String(), "Short cover note.")

	// When no custom questions exist, AutoDraft spends 0 LLM calls and stays quiet.
	f = setup(t, "a", "n")
	f.r.AutoDraft = true
	draftCalls = 0
	f.r.Draft = func(context.Context, *job.Job, []browser.Question) (map[string]string, error) {
		draftCalls++
		return nil, nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 0, draftCalls)
	assert.NotContains(t, f.out.String(), "No unanswered custom text questions")
}

func TestSystemBrowser_BridgeFillAndDraft(t *testing.T) {
	f := setup(t, "a", "b", "f", "y")
	bridge := &fakeBridge{
		connected: true,
		qs:        []browser.Question{{ID: "0:q1", Label: "Why us?", Multiline: true}},
	}
	f.r.OpenSystem = func(context.Context, string) error { return nil }
	f.r.Bridge = bridge
	f.r.AutoDraft = true
	f.r.Draft = func(context.Context, *job.Job, []browser.Question) (map[string]string, error) {
		return map[string]string{"0:q1": "Great SRE mission."}, nil
	}
	require.NoError(t, f.run())
	assert.Equal(t, 1, bridge.fillCalls)
	assert.Equal(t, map[string]string{"0:q1": "Great SRE mission."}, bridge.answers)
	assert.Contains(t, f.out.String(), "Filled in active Chrome tab: EEO (gender), email.")
	assert.Equal(t, []uuid.UUID{f.id}, f.repo.applied)
}

func TestSystemBrowser_BridgeDisconnectedShowsHint(t *testing.T) {
	f := setup(t, "a", "b", "f", "n")
	bridge := &fakeBridge{connected: false}
	f.r.OpenSystem = func(context.Context, string) error { return nil }
	f.r.Bridge = bridge
	require.NoError(t, f.run())
	assert.Equal(t, 0, bridge.fillCalls)
	assert.Contains(t, f.out.String(), "extensions/autopilot-chrome/")
}

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/browser"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/source"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memRepo struct {
	jobs    []*job.Job
	nextDup *uuid.UUID
}

func (m *memRepo) Save(_ context.Context, j *job.Job) (job.SaveResult, error) {
	j.Prepare()
	j.ID = uuid.New()
	if m.nextDup != nil {
		j.PossibleDuplicateOf = m.nextDup
		m.nextDup = nil
	}
	m.jobs = append(m.jobs, j)
	return job.Created, nil
}
func (m *memRepo) FindByIDPrefix(_ context.Context, p string) (*job.Job, error) {
	for _, j := range m.jobs {
		if strings.HasPrefix(j.ID.String(), p) {
			return j, nil
		}
	}
	return nil, job.ErrNotFound
}
func (m *memRepo) SetDescription(_ context.Context, _ uuid.UUID, d string) (*job.Job, error) {
	m.jobs[0].Description, m.jobs[0].DescriptionIsManual = d, true
	m.jobs[0].Prepare()
	return m.jobs[0], nil
}
func (m *memRepo) ListNeedingDescription(context.Context) ([]*job.Job, error) {
	var out []*job.Job
	for _, j := range m.jobs {
		if j.DescriptionStatus == job.DescriptionNeeds && j.PossibleDuplicateOf == nil {
			out = append(out, j)
		}
	}
	return out, nil
}

type fakeSource struct {
	jobs []*job.Job
	err  error
}

func (fakeSource) Name() string                                             { return "fake" }
func (f fakeSource) Find(context.Context, source.Query) ([]*job.Job, error) { return f.jobs, f.err }

type fakeFetcher struct {
	j   *job.Job
	err error
}

func (f fakeFetcher) Fetch(context.Context, string) (*job.Job, error) { return f.j, f.err }

func TestFind_SavesResultsEvenWhenASourceFails(t *testing.T) {
	dupID := uuid.New()
	repo, out := &memRepo{}, &bytes.Buffer{}
	filter := job.NewFilter([]string{"devops"}, nil, nil, nil)
	err := find(context.Background(), []source.JobSource{
		fakeSource{err: errors.New("down")},
		fakeSource{jobs: []*job.Job{
			{Title: "DevOps\x1b[2J Engineer", Company: "Acme", Location: "Toronto, ON", URL: "https://acme.example/1"},
			{Title: "DevOps Engineer Dup", Company: "Acme", Location: "Toronto, ON", URL: "https://acme.example/2", PossibleDuplicateOf: &dupID},
			{Title: "Chef"},
		}},
	}, source.Query{}, filter, repo, out)

	assert.ErrorContains(t, err, "down")
	require.Len(t, repo.jobs, 2)
	assert.Contains(t, out.String(), "1 duplicate, 1 new")
	assert.Contains(t, out.String(), "ID")
	assert.Contains(t, out.String(), "TITLE")
	assert.Contains(t, out.String(), "COMPANY")
	assert.Contains(t, out.String(), "LOCATION")
	assert.NotContains(t, out.String(), "NOTE")
	assert.Contains(t, out.String(), "DevOps[2J Engineer")
	assert.NotContains(t, out.String(), "DevOps Engineer Dup")
	assert.Contains(t, out.String(), "URL")
	assert.Contains(t, out.String(), "1 new jobs saved")
	assert.Contains(t, out.String(), "1 jobs need a full description")
	assert.Contains(t, out.String(), "https://acme.example/1")
	assert.NotContains(t, out.String(), "\x1b")
}

func TestApplyOverrides_RelaxesTheFilterToMatch(t *testing.T) {
	s := &settings.Settings{Filter: settings.Filter{TitleAny: []string{"devops"}, SeniorityAny: []string{"senior"}, LocationAny: []string{"Ontario"}}}
	applyOverrides(s, "security engineer", "aws, go", "Montreal, Quebec")
	assert.Equal(t, []string{"security engineer"}, s.Search.Roles)
	assert.Equal(t, []string{"aws", "go"}, s.Search.Keywords)
	assert.Equal(t, []string{"security"}, s.Filter.TitleAny)
	assert.Empty(t, s.Filter.SeniorityAny)
	assert.Equal(t, []string{"Montreal"}, s.Filter.LocationAny)
}

func TestAdd_BlockedPageAsksForPaste(t *testing.T) {
	repo, out := &memRepo{}, &bytes.Buffer{}
	in := strings.NewReader("Senior SRE\nAcme\nLine one\n\nLine two\nEND\nignored\n")
	err := add(context.Background(), addOptions{url: "https://acme.example/1"}, fakeFetcher{err: source.ErrManual}, repo, in, out)
	require.NoError(t, err)
	require.Len(t, repo.jobs, 1)
	j := repo.jobs[0]
	assert.Equal(t, "Senior SRE", j.Title)
	assert.Equal(t, "Acme", j.Company)
	assert.Equal(t, "Line one\n\nLine two", j.Description)
	assert.Equal(t, job.DescriptionFull, j.DescriptionStatus)
	assert.Equal(t, "https://acme.example/1", j.URL)
}

func TestAdd_File(t *testing.T) {
	file := filepath.Join(t.TempDir(), "job.txt")
	require.NoError(t, os.WriteFile(file, []byte("Platform Engineer\nDetails"), 0o600))
	repo := &memRepo{}
	require.NoError(t, add(context.Background(), addOptions{file: file, company: "Acme"}, nil, repo, strings.NewReader(""), io.Discard))
	assert.Equal(t, "Platform Engineer", repo.jobs[0].Title)
	assert.Equal(t, "file", repo.jobs[0].Source)

	require.NoError(t, os.WriteFile(file, []byte("%PDF-1.7\xff\xfe"), 0o600))
	assert.ErrorContains(t, add(context.Background(), addOptions{file: file}, nil, repo, strings.NewReader(""), io.Discard), "UTF-8")
}

func TestAdd_DescriptionForASavedJob(t *testing.T) {
	repo := &memRepo{}
	j := &job.Job{Title: "SRE"}
	_, _ = repo.Save(context.Background(), j)
	require.NoError(t, add(context.Background(), addOptions{jobID: shortID(j)}, nil, repo, strings.NewReader("Text\nEND\n"), io.Discard))
	assert.Equal(t, "Text", j.Description)
}

func TestAdd_EmptyPasteSavesNothing(t *testing.T) {
	repo := &memRepo{}
	err := add(context.Background(), addOptions{url: "https://a.example", title: "t", company: "c"}, fakeFetcher{err: source.ErrManual}, repo, strings.NewReader("END\n"), io.Discard)
	assert.Error(t, err)
	assert.Empty(t, repo.jobs)
}

func TestPrompter_StopsOnCancel(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newPrompter(ctx, r, io.Discard).paste()
	assert.ErrorIs(t, err, context.Canceled)
}

func TestParseAdd(t *testing.T) {
	o, err := parseAdd([]string{"https://a.example", "--title", "SRE"}, io.Discard)
	require.NoError(t, err)
	assert.Equal(t, "https://a.example", o.url)
	assert.Equal(t, "SRE", o.title)
	for _, bad := range [][]string{{}, {"a", "b"}, {"--job", "1234", "https://a.example"}, {"--nope"}} {
		_, err := parseAdd(bad, io.Discard)
		assert.ErrorIs(t, err, errUsage, bad)
	}
}

func TestMatch_PreviewSendsNothingAndNeedsNoKeyOrDatabase(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("match: {resume: cv.md}"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cv.md"), []byte("# Jordan Example\n\n## Work\n\n- Jordan wrote Go\n"), 0o600))
	out := &bytes.Buffer{}
	require.NoError(t, runMatch(context.Background(), []string{"--preview", "--config", cfg}, out, io.Discard))
	assert.Contains(t, out.String(), "wrote Go")
	assert.NotContains(t, out.String(), "Jordan")
}

func TestBuildLLM(t *testing.T) {
	_, err := buildLLM(&settings.Settings{Match: settings.Match{Provider: "openai", Model: "gpt-5.2-codex"}})
	assert.ErrorContains(t, err, "OPENAI_API_KEY")

	c, err := buildLLM(&settings.Settings{
		Match:        settings.Match{Provider: "openai", Model: "gpt-5.2-codex", Effort: "medium"},
		OpenAIAPIKey: "sk-test",
	})
	require.NoError(t, err)
	assert.Equal(t, "gpt-5.2-codex", c.Model())

	_, err = buildLLM(&settings.Settings{Match: settings.Match{Provider: "anthropic", Model: "claude-opus-5-6"}})
	assert.ErrorContains(t, err, "ANTHROPIC_API_KEY")

	c, err = buildLLM(&settings.Settings{
		Match:           settings.Match{Provider: "anthropic", Model: "claude-opus-5-6", Effort: "medium"},
		AnthropicAPIKey: "ant-test",
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-6", c.Model())
}

type fakePruneRepo struct {
	all           []*job.Job
	jobs          []*job.Job
	includeManual bool
	deleted       []uuid.UUID
	deleteCalls   int
}

func (f *fakePruneRepo) ListAll(context.Context) ([]*job.Job, error) {
	if len(f.all) > 0 {
		return f.all, nil
	}
	return f.jobs, nil
}

func (f *fakePruneRepo) ListPrunable(_ context.Context, includeManual bool) ([]*job.Job, error) {
	f.includeManual = includeManual
	return f.jobs, nil
}

func (f *fakePruneRepo) DeleteJobs(_ context.Context, ids []uuid.UUID) (int64, error) {
	f.deleteCalls++
	f.deleted = append(f.deleted, ids...)
	return int64(len(ids)), nil
}

func TestPrune_DryRunAndDelete(t *testing.T) {
	keep := &job.Job{ID: uuid.New(), Source: "jsearch", Title: "Senior DevOps Engineer", Company: "GoodCo", Location: "Toronto, ON"}
	drop := &job.Job{ID: uuid.New(), Source: "jsearch", Title: "Senior Full Stack Software Engineer", Company: "OtherCo", Location: "Toronto, ON"}
	filter := job.NewFilter([]string{"devops"}, []string{"senior"}, []string{"Toronto"}, nil)

	repo := &fakePruneRepo{jobs: []*job.Job{keep, drop}}
	var out bytes.Buffer
	require.NoError(t, prune(context.Background(), filter, repo, true, false, false, &out))
	assert.False(t, repo.includeManual)
	assert.Zero(t, repo.deleteCalls)
	assert.Contains(t, out.String(), "SOURCE")
	assert.Contains(t, out.String(), "REASON")
	assert.Contains(t, out.String(), shortID(drop))
	assert.NotContains(t, out.String(), shortID(keep))
	assert.Contains(t, out.String(), "filter")
	assert.Contains(t, out.String(), "1 of 2 checked jobs would be removed")

	repo = &fakePruneRepo{jobs: []*job.Job{keep, drop}}
	out.Reset()
	require.NoError(t, prune(context.Background(), filter, repo, false, true, false, &out))
	assert.True(t, repo.includeManual)
	assert.Equal(t, 1, repo.deleteCalls)
	assert.Equal(t, []uuid.UUID{drop.ID}, repo.deleted)
	assert.Contains(t, out.String(), "Removed 1 of 2 checked jobs.")

	repo = &fakePruneRepo{jobs: []*job.Job{keep}}
	out.Reset()
	require.NoError(t, prune(context.Background(), filter, repo, false, false, false, &out))
	assert.Contains(t, out.String(), "No jobs to prune.")
	assert.Zero(t, repo.deleteCalls)

	err := runPrune(context.Background(), []string{"extra"}, io.Discard, io.Discard)
	assert.ErrorIs(t, err, errUsage)
}

func TestPrune_Duplicates(t *testing.T) {
	fullDesc := strings.Repeat("Run Kubernetes clusters. ", 40)
	appliedOrig := &job.Job{
		ID: uuid.New(), Source: "jsearch", ExternalID: "1",
		Title: "Senior DevOps Engineer", Company: "Acme", Location: "Toronto, ON",
		Description: fullDesc,
	}
	appliedOrig.Prepare()

	dupLoc := &job.Job{
		ID: uuid.New(), Source: "jsearch", ExternalID: "2",
		Title: "Senior DevOps Engineer", Company: "Acme", Location: "Toronto, ON, Ontario, Canada",
		Description: fullDesc,
	}
	dupLoc.Prepare()

	distinct := &job.Job{
		ID: uuid.New(), Source: "jsearch", ExternalID: "3",
		Title: "Senior DevOps Engineer", Company: "Other", Location: "Toronto, ON",
		Description: fullDesc,
	}
	distinct.Prepare()

	// appliedOrig is in all, NOT in prunable jobs (simulating an applied job).
	repo := &fakePruneRepo{
		all:  []*job.Job{appliedOrig, dupLoc, distinct},
		jobs: []*job.Job{dupLoc, distinct},
	}
	filter := job.NewFilter([]string{"devops"}, []string{"senior"}, []string{"Toronto"}, nil)
	var out bytes.Buffer
	require.NoError(t, prune(context.Background(), filter, repo, false, false, true, &out))
	assert.Equal(t, []uuid.UUID{dupLoc.ID}, repo.deleted)
	assert.Contains(t, out.String(), "duplicate of "+appliedOrig.ID.String()[:8])
	assert.NotContains(t, out.String(), shortID(distinct))
}

type fakeAppRepo struct {
	apps   []store.Application
	counts map[string]int64
}

func (f *fakeAppRepo) ListApplications(context.Context, uuid.UUID, string, int) ([]store.Application, error) {
	return f.apps, nil
}

func (f *fakeAppRepo) PipelineCounts(context.Context) (map[string]int64, error) {
	return f.counts, nil
}

func TestApplications(t *testing.T) {
	userID := uuid.New()
	var out bytes.Buffer

	empty := &fakeAppRepo{counts: map[string]int64{"undecided": 3}}
	require.NoError(t, listApplications(context.Background(), empty, userID, "", 0, 70, &out))
	assert.Contains(t, out.String(), "No applications recorded yet.")
	assert.Contains(t, out.String(), "Pipeline: 0 applied, 0 approved, 3 undecided, 0 skipped")

	out.Reset()
	require.NoError(t, listApplications(context.Background(), empty, userID, "Offer", 0, 70, &out))
	assert.Contains(t, out.String(), `No applications with status "Offer".`)

	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	appID := uuid.New()
	populated := &fakeAppRepo{
		apps: []store.Application{
			{
				ID: appID, AppliedAt: &at, Status: "Applied", Company: "1Password",
				JobTitle: "Senior SRE", JobURL: "https://jobs.ashbyhq.com/1password/1", Score: 88,
			},
			{
				ID: uuid.New(), Status: "Phone Screen", Company: "Okta",
				JobTitle: "Staff SRE", JobURL: "https://www.okta.com/jobs/2", Score: -1,
			},
		},
		counts: map[string]int64{"applied": 2, "approved": 1, "undecided": 4, "skipped": 3},
	}
	out.Reset()
	require.NoError(t, listApplications(context.Background(), populated, userID, "", 0, 70, &out))
	for _, want := range []string{"ID", "DATE", "STATUS", "SCORE", "COMPANY", "TITLE", "URL", "2026-12-30", "Applied", "88", "1Password", "Senior SRE", "Phone Screen", "2 applications.", "Pipeline: 2 applied, 1 approved, 4 undecided, 3 skipped"} {
		assert.Contains(t, out.String(), want)
	}

	assert.ErrorIs(t, runApplications(context.Background(), []string{"extra"}, io.Discard, io.Discard), errUsage)
	assert.ErrorIs(t, runApplications(context.Background(), []string{"--limit", "-1"}, io.Discard, io.Discard), errUsage)
}

func TestPrompter_OptionalLine(t *testing.T) {
	var out bytes.Buffer
	p := newPrompter(context.Background(), strings.NewReader("\n https://example.com/apply \n"), &out)

	got, err := p.optionalLine("URL")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	got, err = p.optionalLine("URL")
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/apply", got)

	_, err = p.optionalLine("URL")
	assert.EqualError(t, err, "no more input")
}

type fakeDraftLLM struct {
	gotReq llm.Request
	gotQs  []llm.ApplicationQuestion
	out    []llm.ApplicationAnswer
}

func (f *fakeDraftLLM) Model() string    { return "fake" }
func (f *fakeDraftLLM) Usage() llm.Usage { return llm.Usage{} }
func (f *fakeDraftLLM) Score(context.Context, llm.Request) (*llm.Score, error) {
	return nil, errors.New("unexpected")
}
func (f *fakeDraftLLM) Tailor(context.Context, llm.Request, *llm.Score) ([]resume.Edit, error) {
	return nil, errors.New("unexpected")
}
func (f *fakeDraftLLM) DraftAnswers(_ context.Context, r llm.Request, qs []llm.ApplicationQuestion) ([]llm.ApplicationAnswer, error) {
	f.gotReq = r
	f.gotQs = qs
	return f.out, nil
}

func TestDraftApplicationAnswers_RedactsAndSkipsPlaceholders(t *testing.T) {
	master, err := resume.Parse("# Jordan Example\njordan@example.com\n\n## Work\n\n- Built Kubernetes clusters\n")
	require.NoError(t, err)
	client := &fakeDraftLLM{
		out: []llm.ApplicationAnswer{
			{ID: "q1", Answer: "I built Kubernetes clusters."},
			{ID: "q2", Answer: "Reach me at [PRIVATE_1]."},
			{ID: "q3", Answer: "   "},
		},
	}
	j := &job.Job{
		Title:       "Senior SRE",
		Company:     "Acme",
		Description: "Contact jordan@example.com for details.",
	}
	qs := []browser.Question{
		{ID: "q1", Label: "Why Acme? Email jordan@example.com", Multiline: true},
		{ID: "q2", Label: "Best contact method?"},
		{ID: "q3", Label: "Anything else?"},
	}
	got, err := draftApplicationAnswers(context.Background(), client, master, "Canada", j, qs)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"q1": "I built Kubernetes clusters."}, got)
	assert.NotContains(t, client.gotReq.Job, "jordan@example.com")
	assert.NotContains(t, client.gotQs[0].Question, "jordan@example.com")
}

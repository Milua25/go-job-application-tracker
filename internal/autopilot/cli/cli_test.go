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

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/source"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memRepo struct{ jobs []*job.Job }

func (m *memRepo) Save(_ context.Context, j *job.Job) (job.SaveResult, error) {
	j.Prepare()
	j.ID = uuid.New()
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
		if j.DescriptionStatus == job.DescriptionNeeds {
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
	repo, out := &memRepo{}, &bytes.Buffer{}
	filter := job.NewFilter([]string{"devops"}, nil, nil, nil)
	err := find(context.Background(), []source.JobSource{
		fakeSource{err: errors.New("down")},
		fakeSource{jobs: []*job.Job{{Title: "DevOps\x1b[2J Engineer"}, {Title: "Chef"}}},
	}, source.Query{}, filter, repo, out)

	assert.ErrorContains(t, err, "down")
	require.Len(t, repo.jobs, 1)
	assert.Contains(t, out.String(), "1 new jobs saved")
	assert.Contains(t, out.String(), "1 jobs need a full description")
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

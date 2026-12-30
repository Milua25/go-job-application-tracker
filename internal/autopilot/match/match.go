// Package match scores saved jobs against the master resume and prepares
// tailored resumes for the good ones.
package match

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
	"github.com/google/uuid"
)

// maxDescription keeps one oversized page from running up the bill. Real
// postings are well under this.
const maxDescription = 60_000

// Match is the result of scoring one version of a job against one version of
// the resume.
type Match struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	JobID         uuid.UUID `gorm:"type:uuid"`
	JobHash       string
	ResumeHash    string
	Model         string
	Score         int
	Reasons       []string          `gorm:"serializer:json"`
	Requirements  []llm.Requirement `gorm:"serializer:json"`
	Changes       []resume.Change   `gorm:"serializer:json"`
	ResumeMDPath  string            `gorm:"column:resume_md_path"`
	ResumePDFPath string            `gorm:"column:resume_pdf_path"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (Match) TableName() string { return "autopilot_matches" }

type Saver interface {
	SaveMatch(ctx context.Context, m *Match) error
}

type Repository interface {
	Saver
	// ListUnscored returns up to limit jobs with a full description that have
	// no match for their current text and this resume, and the total number.
	ListUnscored(ctx context.Context, resumeHash string, limit int) ([]*job.Job, int64, error)
	// ListIncomplete returns current matches at or above threshold that still
	// lack a tailored resume or its PDF.
	ListIncomplete(ctx context.Context, resumeHash string, threshold int) ([]*Match, error)
	GetJob(ctx context.Context, id uuid.UUID) (*job.Job, error)
	CountNeedingDescription(ctx context.Context) (int64, error)
}

type Runner struct {
	Repo       Repository
	LLM        llm.Client
	Master     *resume.Master
	RenderPDF  func(ctx context.Context, markdown string) ([]byte, error)
	OutputDir  string
	Preference string
	Threshold  int
	Limit      int
	Out        io.Writer
	Color      style.Palette
}

// Run finishes tailored resumes that an earlier run could not, then scores new
// jobs. It continues past problems with a single job and reports them at the
// end, but stops when the API itself fails.
func (r *Runner) Run(ctx context.Context) error {
	var errs []error
	incomplete, err := r.Repo.ListIncomplete(ctx, r.Master.Hash, r.Threshold)
	if err != nil {
		return err
	}
	incompleteJobs := make([]*job.Job, len(incomplete))
	for i, m := range incomplete {
		j, err := r.Repo.GetJob(ctx, m.JobID)
		if err != nil {
			return err
		}
		incompleteJobs[i] = j
	}

	jobs, total, err := r.Repo.ListUnscored(ctx, r.Master.Hash, r.Limit)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}

	tbl := style.NewTable([]style.Column{
		{Header: "SCORE", Right: true},
		{Header: "ID"},
		{Header: "TITLE", MaxWidth: 45},
		{Header: "COMPANY", MaxWidth: 24},
		{Header: "RESUME"},
	}, r.Color)
	var sample [][]string
	for _, j := range incompleteJobs {
		sample = append(sample, []string{
			"100",
			j.ID.String()[:8],
			style.Truncate(job.Printable(j.Title), 45),
			style.Truncate(job.Printable(j.Company), 24),
			"",
		})
	}
	for _, j := range jobs {
		sample = append(sample, []string{
			"100",
			j.ID.String()[:8],
			style.Truncate(job.Printable(j.Title), 45),
			style.Truncate(job.Printable(j.Company), 24),
			"",
		})
	}
	tbl.Fit(sample)

	writeRow := func(j *job.Job, m *Match) {
		resumeCell := r.Color.Dim("-")
		if m.ResumePDFPath != "" {
			resumeCell = r.Color.Dim(m.ResumePDFPath)
		} else if m.ResumeMDPath != "" {
			resumeCell = r.Color.Dim(m.ResumeMDPath)
		}
		tbl.WriteRow(r.Out, []string{
			r.Color.Score(fmt.Sprintf("%d", m.Score), m.Score, r.Threshold),
			j.ID.String()[:8],
			style.Truncate(job.Printable(j.Title), 45),
			style.Truncate(job.Printable(j.Company), 24),
			resumeCell,
		})
	}

	for i, m := range incomplete {
		j := incompleteJobs[i]
		if err := r.prepare(ctx, j, m); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label(j), err))
			if fatal(ctx, err) {
				return errors.Join(errs...)
			}
			continue
		}
		writeRow(j, m)
	}

	scored := 0
	for _, j := range jobs {
		m, err := r.score(ctx, j)
		if err == nil {
			scored++
			if m.Score >= r.Threshold {
				err = r.prepare(ctx, j, m)
			}
			writeRow(j, m)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label(j), err))
			if fatal(ctx, err) {
				break
			}
		}
	}

	fmt.Fprintf(r.Out, "\n%s\n", r.Color.Bold(fmt.Sprintf("%d jobs scored.", scored)))
	if left := total - int64(len(jobs)); left > 0 {
		fmt.Fprintf(r.Out, "%d more are waiting because of the limit of %d per run.\n", left, r.Limit)
	}
	needs, err := r.Repo.CountNeedingDescription(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	if needs > 0 {
		fmt.Fprintf(r.Out, "%s\n", r.Color.Yellow(fmt.Sprintf("%d jobs were not scored because they need a full description.", needs)))
	}
	return errors.Join(errs...)
}

// errLocal marks problems with one job's files, which must not stop the run.
var errLocal = errors.New("could not save the resume")

func fatal(ctx context.Context, err error) bool {
	return ctx.Err() != nil || !errors.Is(err, llm.ErrJob) && !errors.Is(err, errLocal)
}

func (r *Runner) request(j *job.Job) (llm.Request, error) {
	if n := utf8.RuneCountInString(j.Description); n > maxDescription {
		return llm.Request{}, fmt.Errorf("%w: the description is too long (%d characters)", llm.ErrJob, n)
	}
	remote := ""
	if j.IsRemote {
		remote = " (remote)"
	}
	req := llm.Request{
		Resume: r.Master.ForLLM(),
		Job: r.Master.Redact(fmt.Sprintf("Title: %s\nCompany: %s\nLocation: %s%s\n\n%s",
			j.Title, j.Company, j.Location, remote, j.Description)),
		Preference: r.Preference,
	}
	return req, r.Master.CheckSafe(req.Resume + "\n" + req.Job)
}

func (r *Runner) score(ctx context.Context, j *job.Job) (*Match, error) {
	req, err := r.request(j)
	if err != nil {
		return nil, err
	}
	s, err := r.LLM.Score(ctx, req)
	if err != nil {
		return nil, err
	}
	// A requirement only counts as met if it points at a real resume line.
	for i := range s.Requirements {
		q := &s.Requirements[i]
		var evidence []string
		for _, id := range q.Evidence {
			if id = strings.Trim(id, "[] "); r.Master.HasID(id) {
				evidence = append(evidence, id)
			}
		}
		q.Evidence = evidence
		if len(evidence) == 0 {
			q.Status = llm.Missing
		}
	}
	m := &Match{
		ID: uuid.New(), JobID: j.ID, JobHash: j.ContentHash, ResumeHash: r.Master.Hash,
		Model: r.LLM.Model(), Score: s.Score, Reasons: s.Reasons, Requirements: s.Requirements,
	}
	return m, r.Repo.SaveMatch(ctx, m)
}

// Prepare creates the tailored resume files (.md, .changes.md, .pdf) for an
// already-scored match without re-scoring it.
func (r *Runner) Prepare(ctx context.Context, j *job.Job, m *Match) error {
	return r.prepare(ctx, j, m)
}

// prepare creates whatever a match still lacks. Each step is saved, so a
// failure later on does not cost another API call.
func (r *Runner) prepare(ctx context.Context, j *job.Job, m *Match) error {
	dir := filepath.Join(r.OutputDir, jobDirName(j))
	base := filepath.Join(dir, resumeFileName(r.Master.Contact().FullName, j.Title))
	if m.ResumeMDPath == "" {
		req, err := r.request(j)
		if err != nil {
			return err
		}
		edits, err := r.LLM.Tailor(ctx, req, &llm.Score{Score: m.Score, Reasons: m.Reasons, Requirements: m.Requirements})
		if err != nil {
			return err
		}
		var unmet []string
		for _, q := range m.Requirements {
			if q.Status != llm.Met {
				unmet = append(unmet, q.Terms...)
			}
		}
		t, err := r.Master.Apply(edits, unmet)
		if err != nil {
			return fmt.Errorf("%w: %w", llm.ErrJob, err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := writeFile(base+".md", []byte(t.Markdown)); err != nil {
			return err
		}
		if err := writeFile(base+".changes.md", []byte(changeReport(j, t.Changes))); err != nil {
			return err
		}
		m.ResumeMDPath, m.ResumePDFPath, m.Changes = base+".md", "", t.Changes
		if err := r.Repo.SaveMatch(ctx, m); err != nil {
			return err
		}
	}
	if m.ResumePDFPath == "" {
		if err := MakePDF(ctx, r.Repo, r.RenderPDF, m); err != nil {
			return err
		}
	}
	return nil
}

// MakePDF creates the PDF from the Markdown file as it is now, so edits made by
// hand are kept. If that fails, the match is left without a PDF rather than
// with an outdated one, and the next match run tries again.
func MakePDF(ctx context.Context, repo Saver, render func(context.Context, string) ([]byte, error), m *Match) error {
	if m.ResumePDFPath != "" {
		m.ResumePDFPath = ""
		if err := repo.SaveMatch(ctx, m); err != nil {
			return err
		}
	}
	md, err := os.ReadFile(m.ResumeMDPath)
	if errors.Is(err, os.ErrNotExist) {
		m.ResumeMDPath = ""
		if err := repo.SaveMatch(ctx, m); err != nil {
			return err
		}
		return fmt.Errorf("%w: the Markdown file is gone; the next match run will create it again", errLocal)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errLocal, err)
	}
	pdf, err := render(ctx, string(md))
	if err != nil {
		return fmt.Errorf("%w: %w", errLocal, err)
	}
	path := strings.TrimSuffix(m.ResumeMDPath, ".md") + ".pdf"
	if err := writeFile(path, pdf); err != nil {
		return err
	}
	m.ResumePDFPath = path
	return repo.SaveMatch(ctx, m)
}

func writeFile(path string, b []byte) error {
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("%w: %w", errLocal, err)
	}
	return nil
}

func label(j *job.Job) string {
	s := j.ID.String()[:8] + "  " + job.Printable(j.Title)
	if j.Company != "" {
		s += " | " + job.Printable(j.Company)
	}
	return s
}

var (
	notFileSafe = regexp.MustCompile(`[^a-z0-9]+`)
	wordTokens  = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

// jobDirName isolates each tailored resume run in its own sanitized subfolder
// so the PDF filename itself stays clean and never collides or overwrites.
func jobDirName(j *job.Job) string {
	company := strings.Trim(notFileSafe.ReplaceAllString(strings.ToLower(j.Company), "-"), "-")
	if len(company) > 40 {
		company = strings.Trim(company[:40], "-")
	}
	if company == "" {
		company = "job"
	}
	return fmt.Sprintf("%s-%s-%s", company, j.ID.String()[:8], time.Now().Format("20060102-150405"))
}

// resumeFileName formats the base name as <Full_Name>_<Clean_Title>_Resume.
func resumeFileName(fullName, title string) string {
	cleanTitle := title
	for _, sep := range []string{" — ", " - ", " | ", ", ", " ("} {
		if before, _, ok := strings.Cut(cleanTitle, sep); ok && len(wordTokens.FindAllString(before, -1)) >= 2 {
			cleanTitle = before
		}
	}
	nameWords := formatFileWords(wordTokens.FindAllString(fullName, -1))
	titleWords := formatFileWords(wordTokens.FindAllString(cleanTitle, -1))
	if len(titleWords) > 6 {
		titleWords = titleWords[:6]
	}
	parts := append(append([]string{}, nameWords...), titleWords...)
	parts = append(parts, "Resume")
	return strings.Join(parts, "_")
}

func formatFileWords(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		hasUpper := false
		for _, r := range w {
			if unicode.IsUpper(r) {
				hasUpper = true
				break
			}
		}
		if hasUpper {
			out = append(out, w)
			continue
		}
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		out = append(out, string(r))
	}
	return out
}

func changeReport(j *job.Job, changes []resume.Change) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Changes for %s at %s\n\nCompared with your master resume.\n", job.Printable(j.Title), job.Printable(j.Company))
	titles := map[string]string{
		"reworded": "Reworded", "reordered": "Reordered", "removed": "Left out",
		"kept_original": "Suggested but blocked (your original line was used)",
	}
	last := ""
	for _, c := range changes {
		if c.Type != last {
			fmt.Fprintf(&b, "\n## %s\n", titles[c.Type])
			last = c.Type
		}
		switch c.Type {
		case "reworded", "kept_original":
			fmt.Fprintf(&b, "\nBefore: %s\n\nAfter: %s\n", oneLine(c.Before), oneLine(c.After))
		case "reordered":
			fmt.Fprintf(&b, "\n%s: %s\n", oneLine(c.Before), oneLine(c.After))
		default:
			fmt.Fprintf(&b, "\n%s\n", oneLine(c.Before))
		}
		if c.Note != "" {
			fmt.Fprintf(&b, "\nNote: %s\n", oneLine(c.Note))
		}
	}
	if len(changes) == 0 {
		b.WriteString("\nNo changes.\n")
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(job.Printable(s)), " ") }

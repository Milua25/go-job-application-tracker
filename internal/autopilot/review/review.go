// Package review walks the user through scored jobs and helps them apply. It
// never submits an application.
package review

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/browser"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
	"github.com/google/uuid"
)

type Decision string

const (
	Undecided Decision = ""
	Approved  Decision = "approved" // wanted, but not confirmed as submitted
	Skipped   Decision = "skipped"
	Applied   Decision = "applied"
)

var ErrNoUser = errors.New("no active account has that email")

// Item is the newest match of a job, with the job itself.
type Item struct {
	Match    *match.Match
	Job      *job.Job
	Decision Decision
}

type Repository interface {
	match.Saver
	// ListForReview returns jobs that are undecided or approved but not yet
	// applied to, best score first.
	ListForReview(ctx context.Context, minScore int, includeSkipped bool) ([]*Item, error)
	SaveDecision(ctx context.Context, jobID uuid.UUID, d Decision) error
	// RecordApplied creates the application and its first history entry. Doing
	// it twice for one job has no effect.
	RecordApplied(ctx context.Context, j *job.Job, userID uuid.UUID, at time.Time) error
	FindUser(ctx context.Context, email string) (uuid.UUID, error)
}

// Page is an application page that is open in the user's browser.
type Page interface {
	// Fill enters contact details if the form is supported.
	Fill(ctx context.Context, c resume.Contact) (browser.Result, error)
	// FillCurrent fills whichever form is currently open on demand.
	FillCurrent(ctx context.Context, c resume.Contact) (browser.Result, error)
	AttachResume(ctx context.Context, path string) error
	Close()
}

type Runner struct {
	Repo       Repository
	UserID     uuid.UUID
	Contact    resume.Contact
	ResumeHash string
	RenderPDF  func(ctx context.Context, markdown string) ([]byte, error)
	Tailor     func(ctx context.Context, j *job.Job, m *match.Match) error
	Open       func(ctx context.Context, url string) (Page, error)
	EditFile   func(ctx context.Context, path string) error
	Ask        func(label string) (string, error)
	Out        io.Writer
	Color      style.Palette
	Threshold  int // scores from here up are shown as strong
}

var errQuit = errors.New("quit")

func (r *Runner) Run(ctx context.Context, minScore int, includeSkipped bool) error {
	items, err := r.Repo.ListForReview(ctx, minScore, includeSkipped)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		r.say("Nothing to review. Run \"autopilot match\" to score new jobs.")
		return nil
	}
	for i, it := range items {
		r.say("\n%s", r.Color.Dim(fmt.Sprintf("--- Match %d of %d ---", i+1, len(items))))
		err := r.one(ctx, it)
		if errors.Is(err, errQuit) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	r.say("\nThat was the last one.")
	return nil
}

func (r *Runner) say(format string, args ...any) { fmt.Fprintf(r.Out, format+"\n", args...) }

func (r *Runner) warn(format string, args ...any) {
	r.say("%s", r.Color.Yellow(fmt.Sprintf(format, args...)))
}

func (r *Runner) fail(format string, args ...any) {
	r.say("%s", r.Color.Red(fmt.Sprintf(format, args...)))
}

// choose repeats the question until the answer is one of the options, so a
// typing mistake never counts as a decision.
func (r *Runner) choose(label string, options ...string) (string, error) {
	for {
		s, err := r.Ask(label)
		if err != nil {
			return "", err
		}
		s = strings.ToLower(s)
		for _, o := range options {
			if s == o || s == o[:1] {
				return o, nil
			}
		}
		r.say("Please type one of: %s", strings.Join(options, ", "))
	}
}

func (r *Runner) one(ctx context.Context, it *Item) error {
	r.refreshPDF(ctx, it.Match)
	r.show(it)
	for {
		prompt := "[a]pprove, [s]kip, [e]dit resume, [n]ext (decide later) or [q]uit"
		options := []string{"approve", "skip", "edit", "next", "quit"}
		if it.Match.ResumeMDPath == "" && r.Tailor != nil {
			prompt = "[a]pprove, [s]kip, [t]ailor resume, [n]ext (decide later) or [q]uit"
			options = []string{"approve", "skip", "tailor", "next", "quit"}
		}
		answer, err := r.choose(prompt, options...)
		if err != nil {
			return err
		}
		switch answer {
		case "approve":
			if err := r.Repo.SaveDecision(ctx, it.Job.ID, Approved); err != nil {
				return err
			}
			return r.apply(ctx, it)
		case "skip":
			return r.Repo.SaveDecision(ctx, it.Job.ID, Skipped)
		case "tailor":
			if err := r.tailor(ctx, it); err != nil {
				return err
			}
		case "edit":
			if err := r.edit(ctx, it.Match); err != nil {
				return err
			}
		case "next":
			return nil
		case "quit":
			return errQuit
		}
	}
}

func (r *Runner) show(it *Item) {
	j, m := it.Job, it.Match
	title := job.Printable(j.Title)
	for _, s := range []string{j.Company, j.Location} {
		if s != "" {
			title += " | " + job.Printable(s)
		}
	}
	if j.IsRemote {
		title += " (remote)"
	}
	r.say("%s\nScore: %s", r.Color.Bold(title), r.Color.Score(fmt.Sprintf("%d of 100", m.Score), m.Score, r.Threshold))
	switch it.Decision {
	case Approved:
		r.warn("You approved this earlier but have not confirmed that you applied.")
	case Skipped:
		r.warn("You skipped this earlier.")
	}
	if m.JobHash != j.ContentHash {
		r.warn("Note: the posting has changed since it was scored.")
	}
	if m.ResumeHash != r.ResumeHash {
		r.warn("Note: your master resume has changed since this was scored.")
	}
	if j.PossibleDuplicateOf != nil {
		r.warn("Note: this looks like the same job as %s.", j.PossibleDuplicateOf.String()[:8])
	}

	plain := func(s string) string { return s }
	r.list("Reasons", m.Reasons, plain)
	var missing, partial []string
	for _, q := range m.Requirements {
		s := q.Text
		if !q.Required {
			s += " (nice to have)"
		}
		switch q.Status {
		case llm.Missing:
			missing = append(missing, s)
		case llm.Partial:
			partial = append(partial, s)
		}
	}
	r.list("Missing requirements", missing, r.Color.Yellow)
	r.list("Partly met", partial, plain)
	r.say("\nResume: %s", r.Color.Dim(resumePath(m)))
	if m.ResumeMDPath != "" {
		r.say("Changes: %s", r.Color.Dim(strings.TrimSuffix(m.ResumeMDPath, ".md")+".changes.md"))
	}
	r.say("Job: %s\n", r.Color.Dim(job.Printable(j.URL)))
}

func (r *Runner) list(title string, items []string, color func(string) string) {
	r.say("\n%s", r.Color.Bold(title+":"))
	if len(items) == 0 {
		r.say("  %s", r.Color.Dim("none"))
	}
	for _, s := range items {
		r.say("  - %s", color(job.Printable(s)))
	}
}

func resumePath(m *match.Match) string {
	switch {
	case m.ResumePDFPath != "":
		return m.ResumePDFPath
	case m.ResumeMDPath != "":
		return m.ResumeMDPath + " (no PDF yet)"
	default:
		return "none (tailored resumes are only made at or above the score threshold)"
	}
}

// refreshPDF recreates the PDF when the Markdown was changed outside review.
func (r *Runner) refreshPDF(ctx context.Context, m *match.Match) {
	if m.ResumeMDPath == "" {
		return
	}
	if m.ResumePDFPath != "" {
		md, mdErr := os.Stat(m.ResumeMDPath)
		pdf, pdfErr := os.Stat(m.ResumePDFPath)
		if mdErr == nil && pdfErr == nil && !md.ModTime().After(pdf.ModTime()) {
			return
		}
	}
	r.makePDF(ctx, m)
}

func (r *Runner) makePDF(ctx context.Context, m *match.Match) {
	if err := match.MakePDF(ctx, r.Repo, r.RenderPDF, m); err != nil {
		r.fail("Could not update the PDF: %s", job.Printable(err.Error()))
	}
}

func (r *Runner) edit(ctx context.Context, m *match.Match) error {
	if m.ResumeMDPath == "" {
		r.say("There is no tailored resume to edit for this job.")
		return nil
	}
	if err := r.EditFile(ctx, m.ResumeMDPath); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("The editor reported a problem: %s", job.Printable(err.Error()))
	}
	// Editors with their own window can return before the user is done.
	if _, err := r.choose("Type done when you have saved your changes", "done"); err != nil {
		return err
	}
	r.makePDF(ctx, m)
	r.say("Resume: %s", r.Color.Dim(resumePath(m)))
	return nil
}

func (r *Runner) tailor(ctx context.Context, it *Item) error {
	if r.Tailor == nil {
		return nil
	}
	r.say("Generating tailored resume...")
	if err := r.Tailor(ctx, it.Job, it.Match); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not tailor the resume: %s", job.Printable(err.Error()))
		return nil
	}
	r.say("Resume: %s", r.Color.Dim(resumePath(it.Match)))
	if it.Match.ResumeMDPath != "" {
		r.say("Changes: %s", r.Color.Dim(strings.TrimSuffix(it.Match.ResumeMDPath, ".md")+".changes.md"))
	}
	return nil
}

func (r *Runner) apply(ctx context.Context, it *Item) error {
	m := it.Match
	if m.ResumeMDPath == "" && r.Tailor != nil {
		answer, err := r.choose("No tailored resume yet (scored below threshold). Generate one now? [y]es or [n]o", "yes", "no")
		if err != nil {
			return err
		}
		if answer == "yes" {
			if err := r.tailor(ctx, it); err != nil {
				return err
			}
		}
	}
	url := it.Job.ApplyURL
	if url == "" {
		url = it.Job.URL
	}
	page, err := r.Open(ctx, url)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not open the page: %s\nOpen it yourself: %s", job.Printable(err.Error()), job.Printable(url))
	} else {
		defer page.Close()
		if err := r.fill(ctx, page, m, false); err != nil {
			return err
		}
	}
	r.say("Resume: %s", r.Color.Dim(resumePath(m)))
	r.say("\nCheck every field, answer the remaining questions and submit the form yourself.")

	prompt := "Did you submit it? [y]es, [n]o (keep it for later) or [s]kip this job. Answering closes the window"
	options := []string{"yes", "no", "skip"}
	if page != nil {
		prompt = "Did you submit it? [y]es, [n]o (keep it for later), [f]ill current page or [s]kip this job. Answering yes/no/skip closes the window"
		options = []string{"yes", "no", "fill", "skip"}
	}
	for {
		answer, err := r.choose(prompt, options...)
		if err != nil {
			return err
		}
		switch answer {
		case "fill":
			if err := r.fill(ctx, page, m, true); err != nil {
				return err
			}
			continue
		case "yes":
			if err := r.Repo.RecordApplied(ctx, it.Job, r.UserID, time.Now()); err != nil {
				return fmt.Errorf("record the application: %w", err)
			}
			r.say("%s", r.Color.Green("Recorded as applied."))
		case "skip":
			return r.Repo.SaveDecision(ctx, it.Job.ID, Skipped)
		}
		return nil
	}
}

func (r *Runner) fill(ctx context.Context, page Page, m *match.Match, onDemand bool) error {
	var (
		res browser.Result
		err error
	)
	if onDemand {
		res, err = page.FillCurrent(ctx, r.Contact)
	} else {
		res, err = page.Fill(ctx, r.Contact)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		r.fail("Could not fill in the form: %s", job.Printable(err.Error()))
	}
	if !res.Supported {
		r.say("The page is open, but this form is not supported, so nothing was filled in.")
		return nil
	}
	if len(res.Filled) == 0 {
		r.say("The page is open. No fields were filled in.")
	} else {
		slices.Sort(res.Filled)
		r.say("The page is open. Filled in: %s.", strings.Join(res.Filled, ", "))
	}
	if m.ResumePDFPath == "" || !res.CanAttach {
		return nil
	}
	if err := page.AttachResume(ctx, m.ResumePDFPath); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not attach it: %s", job.Printable(err.Error()))
		return nil
	}
	r.say("Resume attached. Some sites change other fields after reading it, so check them again.")
	return nil
}

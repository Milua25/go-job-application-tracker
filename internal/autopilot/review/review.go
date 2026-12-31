// Package review walks the user through scored jobs and helps them apply. It
// never submits an application.
package review

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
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
	UpdateApplyURL(ctx context.Context, jobID uuid.UUID, applyURL string) error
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
	// ExtractQuestions scans the active form for unanswered custom text questions.
	ExtractQuestions(ctx context.Context) ([]browser.Question, error)
	// FillAnswers fills drafted answers into fields tagged by ExtractQuestions.
	FillAnswers(ctx context.Context, answers map[string]string) ([]string, error)
	AttachResume(ctx context.Context, path string) error
	Close()
}

// SystemBridge communicates with the local Chrome extension so [f]ill and
// [d]raft work inside the user's regular browser after pressing [b]rowser.
type SystemBridge interface {
	Connected() bool
	Fill(ctx context.Context, c resume.Contact) (browser.Result, error)
	ExtractQuestions(ctx context.Context) ([]browser.Question, error)
	FillAnswers(ctx context.Context, answers map[string]string) ([]string, error)
}

type Runner struct {
	Repo             Repository
	UserID           uuid.UUID
	Contact          resume.Contact
	ResumeHash       string
	RenderPDF        func(ctx context.Context, markdown string) ([]byte, error)
	Tailor           func(ctx context.Context, j *job.Job, m *match.Match) error
	Draft            func(ctx context.Context, j *job.Job, questions []browser.Question) (map[string]string, error)
	Open             func(ctx context.Context, url string) (Page, error)
	OpenSystem       func(ctx context.Context, url string) error
	Bridge           SystemBridge
	AutoDraft        bool
	IsDirectATS      func(url string) bool
	CopyClipboard    func(ctx context.Context, text string) error
	RevealFile       func(ctx context.Context, path string) error
	UseSystemBrowser bool
	EditFile         func(ctx context.Context, path string) error
	Ask              func(label string) (string, error)
	AskOptional      func(label string) (string, error)
	Out              io.Writer
	Color      style.Palette
	Threshold  int // scores from here up are shown as strong
}

var (
	errQuit = errors.New("quit")
	errPrev = errors.New("prev")
	errBack = errors.New("back")
)

func (r *Runner) Run(ctx context.Context, minScore int, includeSkipped bool) error {
	items, err := r.Repo.ListForReview(ctx, minScore, includeSkipped)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		r.say("Nothing to review. Run \"autopilot match\" to score new jobs.")
		return nil
	}
	for i := 0; i < len(items); {
		r.say("\n%s", r.Color.Dim(fmt.Sprintf("--- Match %d of %d ---", i+1, len(items))))
		err := r.one(ctx, items[i], i > 0)
		if errors.Is(err, errQuit) {
			return nil
		}
		if errors.Is(err, errPrev) {
			if i > 0 {
				i--
			}
			continue
		}
		if err != nil {
			return err
		}
		i++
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

func (r *Runner) one(ctx context.Context, it *Item, canPrev bool) error {
	r.refreshPDF(ctx, it.Match)
	r.show(it)
	for {
		parts := []string{"[a]pprove", "[s]kip"}
		options := []string{"approve", "skip"}
		if it.Match.ResumeMDPath == "" && r.Tailor != nil {
			parts = append(parts, "[t]ailor resume")
			options = append(options, "tailor")
		} else {
			parts = append(parts, "[e]dit resume")
			options = append(options, "edit")
		}
		if canPrev {
			parts = append(parts, "[p]rev")
			options = append(options, "prev")
		}
		parts = append(parts, "[n]ext (decide later)", "[q]uit")
		options = append(options, "next", "quit")

		answer, err := r.choose(formatPromptChoices(parts), options...)
		if err != nil {
			return err
		}
		switch answer {
		case "approve":
			err := r.apply(ctx, it, r.UseSystemBrowser)
			if errors.Is(err, errBack) {
				continue
			}
			return err
		case "skip":
			if err := r.Repo.SaveDecision(ctx, it.Job.ID, Skipped); err != nil {
				return err
			}
			it.Decision = Skipped
			return nil
		case "tailor":
			if err := r.tailor(ctx, it); err != nil {
				return err
			}
		case "edit":
			if err := r.edit(ctx, it.Match); err != nil {
				return err
			}
		case "prev":
			return errPrev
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
	case Applied:
		r.say("%s", r.Color.Green("You already recorded this as applied."))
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

func (r *Runner) openInSystemBrowser(ctx context.Context, url string) error {
	if err := r.OpenSystem(ctx, url); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not open your default browser: %s\nOpen it yourself: %s", job.Printable(err.Error()), job.Printable(url))
		return nil
	}
	r.say("Opened in your default browser.")
	return nil
}

func (r *Runner) enterSystemBrowser(ctx context.Context, targetURL string, it *Item) error {
	if err := r.openInSystemBrowser(ctx, targetURL); err != nil {
		return err
	}
	if it.Match.ResumePDFPath != "" && r.CopyClipboard != nil {
		abs, err := filepath.Abs(it.Match.ResumePDFPath)
		if err != nil {
			abs = it.Match.ResumePDFPath
		}
		if err := r.CopyClipboard(ctx, abs); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.warn("Could not copy resume path to clipboard: %s", job.Printable(err.Error()))
		} else {
			r.say("%s", r.Color.Green("Resume path copied to clipboard (in file dialog: Cmd+Shift+G, Cmd+V, Enter)."))
		}
	}
	r.showContactCard()
	return nil
}

func (r *Runner) showContactCard() {
	c := r.Contact
	rows := [][2]string{
		{"Name", c.FullName},
		{"Email", c.Email},
		{"Phone", c.Phone},
		{"Location", c.Location},
		{"Company", c.CurrentCompany},
		{"Title", c.CurrentTitle},
		{"LinkedIn", c.LinkedIn},
		{"GitHub", c.GitHub},
		{"Website", c.Website},
		{"Work auth (CA)", c.WorkAuthCanada},
		{"Work auth (US)", c.WorkAuthUS},
		{"Sponsorship", c.RequiresSponsorship},
	}
	var lines []string
	for _, kv := range rows {
		if v := strings.TrimSpace(strings.Join(strings.Fields(kv[1]), " ")); v != "" {
			lines = append(lines, fmt.Sprintf("  %-15s %s", kv[0]+":", job.Printable(v)))
		}
	}
	if len(lines) == 0 {
		return
	}
	r.say("\n%s", r.Color.Bold("Quick-copy contact card:"))
	for _, line := range lines {
		r.say("%s", line)
	}
}

func (r *Runner) resolveApplyURL(ctx context.Context, it *Item) (string, bool, error) {
	saved := it.Job.ApplyURL
	if saved == "" {
		saved = it.Job.URL
	}
	if saved != "" && r.IsDirectATS != nil && r.IsDirectATS(saved) {
		return saved, false, nil
	}
	if r.AskOptional == nil {
		return saved, false, nil
	}
	if saved != "" && saved != it.Job.URL {
		r.say("Apply link: %s", r.Color.Dim(job.Printable(saved)))
	}
	label := `Application URL (Enter to use saved link, paste a direct URL, or type "back")`
	if saved == "" {
		label = `Application URL (paste a direct URL, Enter to skip opening, or type "back")`
	}
	for {
		raw, err := r.AskOptional(label)
		if err != nil {
			return "", false, err
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return saved, false, nil
		}
		if strings.EqualFold(raw, "back") {
			return "", false, errBack
		}
		u, parseErr := url.Parse(raw)
		if parseErr == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			if err := r.Repo.UpdateApplyURL(ctx, it.Job.ID, raw); err != nil {
				return "", false, fmt.Errorf("save application URL: %w", err)
			}
			it.Job.ApplyURL = raw
			return raw, true, nil
		}
		r.say(`Please paste a full http:// or https:// URL, press Enter to use the saved link, or type "back".`)
	}
}

func (r *Runner) promptNewURL(ctx context.Context, it *Item) (string, bool, error) {
	for {
		raw, err := r.AskOptional(`Direct application URL (or type "back")`)
		if err != nil {
			return "", false, err
		}
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.EqualFold(raw, "back") {
			return "", false, nil
		}
		u, parseErr := url.Parse(raw)
		if parseErr == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			if err := r.Repo.UpdateApplyURL(ctx, it.Job.ID, raw); err != nil {
				return "", false, fmt.Errorf("save application URL: %w", err)
			}
			it.Job.ApplyURL = raw
			return raw, true, nil
		}
		r.say(`Please paste a full http:// or https:// URL, or type "back".`)
	}
}

func (r *Runner) draftManual(ctx context.Context, j *job.Job) error {
	q, err := r.AskOptional(`Paste the application question (or type "back")`)
	if err != nil {
		return err
	}
	q = strings.TrimSpace(q)
	if q == "" || strings.EqualFold(q, "back") {
		return nil
	}
	r.say("Drafting answer...")
	answers, err := r.Draft(ctx, j, []browser.Question{{ID: "q1", Label: q, Multiline: true}})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not draft answer: %s", job.Printable(err.Error()))
		return nil
	}
	ans := strings.TrimSpace(answers["q1"])
	if ans == "" {
		r.say("No answer was drafted (question was skipped as sensitive or unsupported by your resume).")
		return nil
	}
	r.say("\n%s %s\n%s", r.Color.Bold("A:"), job.Printable(ans), r.Color.Dim("Review carefully before pasting."))
	if r.CopyClipboard != nil {
		if err := r.CopyClipboard(ctx, ans); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.warn("Could not copy answer to clipboard: %s", job.Printable(err.Error()))
		} else {
			r.say("%s", r.Color.Green("Drafted answer copied to clipboard (Cmd+V to paste)."))
		}
	}
	return nil
}

func (r *Runner) apply(ctx context.Context, it *Item, systemBrowser bool) error {
	m := it.Match
	if m.ResumeMDPath == "" && r.Tailor != nil {
		answer, err := r.choose("No tailored resume yet (scored below threshold). Generate one now? [y]es, [n]o or [b]ack", "yes", "no", "back")
		if err != nil {
			return err
		}
		if answer == "back" {
			return errBack
		}
		if answer == "yes" {
			if err := r.tailor(ctx, it); err != nil {
				return err
			}
		}
	}
	targetURL, overridden, err := r.resolveApplyURL(ctx, it)
	if err != nil {
		return err
	}
	if err := r.Repo.SaveDecision(ctx, it.Job.ID, Approved); err != nil {
		return err
	}
	it.Decision = Approved
	var page Page
	closePage := func() {
		if page != nil {
			page.Close()
			page = nil
		}
	}
	defer closePage()

	if targetURL != "" {
		if systemBrowser && r.OpenSystem != nil {
			if err := r.enterSystemBrowser(ctx, targetURL, it); err != nil {
				return err
			}
		} else {
			p, err := r.Open(ctx, targetURL)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				r.fail("Could not open the page: %s\nOpen it yourself: %s", job.Printable(err.Error()), job.Printable(targetURL))
			} else {
				page = p
				supported, err := r.fill(ctx, page, m, false)
				if err != nil {
					return err
				}
				if supported && r.AutoDraft && r.Draft != nil {
					if err := r.draftWith(ctx, page.ExtractQuestions, page.FillAnswers, it.Job, true); err != nil {
						return err
					}
				}
			}
		}
	}
	r.say("Resume: %s", r.Color.Dim(resumePath(m)))
	r.say("\nCheck every field, answer the remaining questions and submit the form yourself.")

	for {
		var prompt string
		var options []string
		if page != nil {
			parts := []string{"[y]es", "[n]o (keep it for later)", "[f]ill current page"}
			options = []string{"yes", "no", "fill"}
			if r.Draft != nil {
				parts = append(parts, "[d]raft answers")
				options = append(options, "draft")
			}
			if r.AskOptional != nil {
				parts = append(parts, "[u]rl")
				options = append(options, "url")
			}
			if r.OpenSystem != nil {
				parts = append(parts, "[b]rowser (open in default browser)")
				options = append(options, "browser")
			}
			parts = append(parts, "[s]kip this job")
			options = append(options, "skip")
			prompt = "Did you submit it? " + formatPromptChoices(parts) + ". Answering yes/no/skip closes the tab"
		} else {
			parts := []string{"[y]es", "[n]o (keep it for later)"}
			options = []string{"yes", "no"}
			if r.Bridge != nil {
				parts = append(parts, "[f]ill active tab")
				options = append(options, "fill")
			}
			if m.ResumePDFPath != "" && r.RevealFile != nil {
				parts = append(parts, "[r]eveal resume")
				options = append(options, "reveal")
			}
			if r.Draft != nil && (r.AskOptional != nil || (r.Bridge != nil && r.Bridge.Connected())) {
				parts = append(parts, "[d]raft answer")
				options = append(options, "draft")
			}
			if r.AskOptional != nil {
				parts = append(parts, "[u]rl")
				options = append(options, "url")
			}
			parts = append(parts, "[s]kip this job")
			options = append(options, "skip")
			prompt = "Did you submit it? " + formatPromptChoices(parts)
		}
		answer, err := r.choose(prompt, options...)
		if err != nil {
			return err
		}
		switch answer {
		case "fill":
			if page != nil {
				if _, err := r.fill(ctx, page, m, true); err != nil {
					return err
				}
			} else if r.Bridge != nil {
				if err := r.fillViaBridge(ctx, it.Job); err != nil {
					return err
				}
			}
			continue
		case "draft":
			if page != nil {
				if err := r.draftWith(ctx, page.ExtractQuestions, page.FillAnswers, it.Job, false); err != nil {
					return err
				}
			} else if r.Bridge != nil && r.Bridge.Connected() {
				if err := r.draftWith(ctx, r.Bridge.ExtractQuestions, r.Bridge.FillAnswers, it.Job, false); err != nil {
					return err
				}
			} else {
				if err := r.draftManual(ctx, it.Job); err != nil {
					return err
				}
			}
			continue
		case "reveal":
			if err := r.RevealFile(ctx, m.ResumePDFPath); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				r.fail("Could not reveal resume: %s", job.Printable(err.Error()))
			}
			continue
		case "url":
			newURL, ok, err := r.promptNewURL(ctx, it)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			pageWasOpen := page != nil
			targetURL = newURL
			overridden = true
			closePage()
			if !r.UseSystemBrowser && r.Open != nil && (pageWasOpen || (r.IsDirectATS != nil && r.IsDirectATS(newURL))) {
				p, err := r.Open(ctx, targetURL)
				if err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					r.fail("Could not open the page: %s\nOpen it yourself: %s", job.Printable(err.Error()), job.Printable(targetURL))
				} else {
					page = p
					supported, err := r.fill(ctx, page, m, false)
					if err != nil {
						return err
					}
					if supported && r.AutoDraft && r.Draft != nil {
						if err := r.draftWith(ctx, page.ExtractQuestions, page.FillAnswers, it.Job, true); err != nil {
							return err
						}
					}
				}
			} else if r.OpenSystem != nil {
				if err := r.enterSystemBrowser(ctx, targetURL, it); err != nil {
					return err
				}
			}
			r.say("Resume: %s", r.Color.Dim(resumePath(m)))
			continue
		case "browser":
			closePage()
			if err := r.enterSystemBrowser(ctx, targetURL, it); err != nil {
				return err
			}
			r.say("Resume: %s", r.Color.Dim(resumePath(m)))
			continue
		case "yes":
			appliedJob := *it.Job
			if overridden {
				appliedJob.ApplyURL = targetURL
				appliedJob.URL = targetURL
			}
			if err := r.Repo.RecordApplied(ctx, &appliedJob, r.UserID, time.Now()); err != nil {
				return fmt.Errorf("record the application: %w", err)
			}
			it.Decision = Applied
			r.say("%s", r.Color.Green("Recorded as applied."))
		case "skip":
			if err := r.Repo.SaveDecision(ctx, it.Job.ID, Skipped); err != nil {
				return err
			}
			it.Decision = Skipped
			return nil
		}
		return nil
	}
}

func formatPromptChoices(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
	}
}

func (r *Runner) fillViaBridge(ctx context.Context, j *job.Job) error {
	if !r.Bridge.Connected() {
		r.warn("Chrome extension is not connected. One-time setup: open chrome://extensions, enable Developer mode, click Load unpacked, select extensions/autopilot-chrome/, then press [f] again.")
		return nil
	}
	res, err := r.Bridge.Fill(ctx, r.Contact)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		r.fail("Could not fill active Chrome tab: %s", job.Printable(err.Error()))
		return nil
	}
	if len(res.Filled) == 0 {
		r.say("Active tab checked. No matching empty fields were filled in.")
	} else {
		slices.Sort(res.Filled)
		r.say("Filled in active Chrome tab: %s.", strings.Join(res.Filled, ", "))
	}
	if r.AutoDraft && r.Draft != nil {
		return r.draftWith(ctx, r.Bridge.ExtractQuestions, r.Bridge.FillAnswers, j, true)
	}
	return nil
}

func (r *Runner) draftWith(
	ctx context.Context,
	extract func(context.Context) ([]browser.Question, error),
	fillAnswers func(context.Context, map[string]string) ([]string, error),
	j *job.Job,
	quietWhenEmpty bool,
) error {
	qs, err := extract(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not read questions from the page: %s", job.Printable(err.Error()))
		return nil
	}
	if len(qs) == 0 {
		if !quietWhenEmpty {
			r.say("No unanswered custom text questions found on this page.")
		}
		return nil
	}
	r.say("Found %d custom question(s); drafting answers...", len(qs))
	answers, err := r.Draft(ctx, j, qs)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not draft answers: %s", job.Printable(err.Error()))
		return nil
	}
	if len(answers) == 0 {
		r.say("No answers were drafted (questions were skipped as sensitive or unsupported by your resume).")
		return nil
	}
	filledIDs, err := fillAnswers(ctx, answers)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.fail("Could not fill drafted answers: %s", job.Printable(err.Error()))
	}
	filledSet := make(map[string]bool, len(filledIDs))
	for _, id := range filledIDs {
		filledSet[id] = true
	}
	for _, q := range qs {
		ans := strings.TrimSpace(answers[q.ID])
		if ans == "" {
			continue
		}
		status := r.Color.Yellow("[not filled]")
		if filledSet[q.ID] {
			status = r.Color.Green("[filled]")
		}
		r.say("\n%s %s\n%s %s", r.Color.Bold("Q:"), job.Printable(q.Label), status, job.Printable(ans))
	}
	r.say("\nReview every drafted answer carefully before submitting.")
	return nil
}

func (r *Runner) fill(ctx context.Context, page Page, m *match.Match, onDemand bool) (bool, error) {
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
		return false, ctx.Err()
	}
	if err != nil {
		r.fail("Could not fill in the form: %s", job.Printable(err.Error()))
	}
	if !res.Supported {
		r.say("The page is open, but this form is not supported, so nothing was filled in.")
		return false, nil
	}
	if len(res.Filled) == 0 {
		r.say("The page is open. No fields were filled in.")
	} else {
		slices.Sort(res.Filled)
		r.say("The page is open. Filled in: %s.", strings.Join(res.Filled, ", "))
	}
	if m.ResumePDFPath == "" || !res.CanAttach {
		return true, nil
	}
	if err := page.AttachResume(ctx, m.ResumePDFPath); err != nil {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		r.fail("Could not attach it: %s", job.Printable(err.Error()))
		return true, nil
	}
	r.say("Resume attached. Some sites change other fields after reading it, so check them again.")
	return true, nil
}

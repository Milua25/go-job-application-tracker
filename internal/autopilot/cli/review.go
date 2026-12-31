package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/browser"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/review"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
)

func runReview(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", defaultConfigPath, "path to the settings file")
	minScore := fs.Int("min-score", 0, "only show jobs that scored at least this much")
	skipped := fs.Bool("include-skipped", false, "also show jobs you skipped before")
	systemBrowser := fs.Bool("system-browser", false, "open application links in your default browser instead of automated Chrome")
	if err := fs.Parse(args); err != nil {
		return parseError(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(errOut, "review takes no arguments")
		return errUsage
	}

	s, err := settings.Load(*configPath)
	if err != nil {
		return err
	}
	if s.UserEmail == "" {
		return errors.New("AUTOPILOT_USER_EMAIL is not set: use the email of your account in this app")
	}
	master, err := resume.Load(s.Match.Resume)
	if err != nil {
		return err
	}
	profile, err := resume.LoadProfile(s.Match.Profile)
	if err != nil {
		return err
	}
	db, closeDB, err := openDB(s)
	if err != nil {
		return err
	}
	defer closeDB()
	st := store.NewReviewStore(db)
	if !st.Ready(ctx) {
		return errMigrate
	}
	userID, err := st.FindUser(ctx, s.UserEmail)
	if errors.Is(err, review.ErrNoUser) {
		return fmt.Errorf("AUTOPILOT_USER_EMAIL: %w; docs/autopilot.md explains how to create one", err)
	}
	if err != nil {
		return err
	}

	var llmClient llm.Client
	getLLM := func() (llm.Client, error) {
		if llmClient == nil {
			c, err := buildLLM(s)
			if err != nil {
				return nil, err
			}
			llmClient = c
		}
		return llmClient, nil
	}
	tailor := func(ctx context.Context, j *job.Job, m *match.Match) error {
		c, err := getLLM()
		if err != nil {
			return err
		}
		mr := &match.Runner{
			Repo: st, LLM: c, Master: master, RenderPDF: resume.RenderPDF,
			OutputDir: s.Match.OutputDir, Preference: locationPreference(s),
			Threshold: s.Match.Threshold, Out: out, Color: style.For(out),
		}
		return mr.Prepare(ctx, j, m)
	}
	draft := func(ctx context.Context, j *job.Job, questions []browser.Question) (map[string]string, error) {
		c, err := getLLM()
		if err != nil {
			return nil, err
		}
		return draftApplicationAnswers(ctx, c, master, locationPreference(s), j, questions)
	}

	sess := browser.NewSession(ctx, s.Browser.ProfileDir)
	defer sess.Close()

	var bridge review.SystemBridge
	if s.Browser.BridgePort > 0 {
		extDir := filepath.Join(filepath.Dir(*configPath), "extensions", "autopilot-chrome")
		b, err := browser.StartBridge(ctx, s.Browser.BridgePort, extDir)
		if err != nil {
			fmt.Fprintln(errOut, style.For(errOut).Yellow("warning:"), "local Chrome extension bridge unavailable:", job.Printable(err.Error()))
		} else {
			defer b.Close()
			bridge = b
		}
	}

	p := newPrompter(ctx, in, out)
	r := &review.Runner{
		Repo: st, UserID: userID, Contact: master.Contact().MergeProfile(profile), ResumeHash: master.Hash,
		RenderPDF: resume.RenderPDF, EditFile: editFile, Tailor: tailor, Draft: draft, Ask: p.line, AskOptional: p.optionalLine, Out: out,
		Color: style.For(out), Threshold: s.Match.Threshold,
		OpenSystem:       browser.OpenSystem,
		Bridge:           bridge,
		AutoDraft:        s.Browser.AutoDraft,
		IsDirectATS:      browser.IsDirectATSURL,
		CopyClipboard:    browser.CopyToClipboard,
		RevealFile:       browser.RevealFile,
		UseSystemBrowser: *systemBrowser,
		Open: func(ctx context.Context, url string) (review.Page, error) {
			// Return a plain nil on failure, not a nil *browser.Page.
			p, err := sess.Open(ctx, url)
			if err != nil {
				return nil, err
			}
			return p, nil
		},
	}
	return r.Run(ctx, *minScore, *skipped)
}

const maxDraftDescription = 60_000

func draftApplicationAnswers(ctx context.Context, client llm.Client, master *resume.Master, pref string, j *job.Job, questions []browser.Question) (map[string]string, error) {
	if len(questions) == 0 {
		return nil, nil
	}
	desc := j.Description
	if utf8.RuneCountInString(desc) > maxDraftDescription {
		desc = string([]rune(desc)[:maxDraftDescription])
	}
	remote := ""
	if j.IsRemote {
		remote = " (remote)"
	}
	req := llm.Request{
		Resume: master.ForLLM(),
		Job: master.Redact(fmt.Sprintf("Title: %s\nCompany: %s\nLocation: %s%s\n\n%s",
			j.Title, j.Company, j.Location, remote, desc)),
		Preference: pref,
	}
	var check strings.Builder
	check.WriteString(req.Resume)
	check.WriteByte('\n')
	check.WriteString(req.Job)

	llmQuestions := make([]llm.ApplicationQuestion, 0, len(questions))
	for _, q := range questions {
		text := q.Label
		if ph := strings.TrimSpace(q.Placeholder); ph != "" && !strings.EqualFold(ph, strings.TrimSpace(text)) && utf8.RuneCountInString(ph) >= 10 {
			text += " (hint: " + ph + ")"
		}
		redacted := master.Redact(text)
		check.WriteByte('\n')
		check.WriteString(redacted)
		llmQuestions = append(llmQuestions, llm.ApplicationQuestion{
			ID:        q.ID,
			Question:  redacted,
			Multiline: q.Multiline,
			MaxLength: q.MaxLength,
			Required:  q.Required,
		})
	}
	if err := master.CheckSafe(check.String()); err != nil {
		return nil, err
	}
	raw, err := client.DraftAnswers(ctx, req, llmQuestions)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(raw))
	for _, a := range raw {
		ans := strings.TrimSpace(a.Answer)
		if ans == "" || strings.Contains(ans, "[PRIVATE_") {
			continue
		}
		out[a.ID] = ans
	}
	return out, nil
}

// editFile opens the user's editor. EDITOR may contain options, as in
// "code --wait", so the shell splits it; the path is passed separately.
func editFile(ctx context.Context, path string) error {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "nano"
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", editor+` "$1"`, "sh", path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

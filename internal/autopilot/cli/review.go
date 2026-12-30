package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"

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
	tailor := func(ctx context.Context, j *job.Job, m *match.Match) error {
		if llmClient == nil {
			c, err := buildLLM(s)
			if err != nil {
				return err
			}
			llmClient = c
		}
		mr := &match.Runner{
			Repo: st, LLM: llmClient, Master: master, RenderPDF: resume.RenderPDF,
			OutputDir: s.Match.OutputDir, Preference: locationPreference(s),
			Threshold: s.Match.Threshold, Out: out, Color: style.For(out),
		}
		return mr.Prepare(ctx, j, m)
	}

	r := &review.Runner{
		Repo: st, UserID: userID, Contact: master.Contact().MergeProfile(profile), ResumeHash: master.Hash,
		RenderPDF: resume.RenderPDF, EditFile: editFile, Tailor: tailor, Ask: newPrompter(ctx, in, out).line, Out: out,
		Color: style.For(out), Threshold: s.Match.Threshold,
		Open: func(ctx context.Context, url string) (review.Page, error) {
			// Return a plain nil on failure, not a nil *browser.Page.
			p, err := browser.Open(ctx, url)
			if err != nil {
				return nil, err
			}
			return p, nil
		},
	}
	return r.Run(ctx, *minScore, *skipped)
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

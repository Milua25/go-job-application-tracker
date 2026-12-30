package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
)

func runMatch(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("match", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", defaultConfigPath, "path to the settings file")
	limit := fs.Int("limit", 0, "score at most this many jobs instead of the configured number")
	preview := fs.Bool("preview", false, "show the resume text that would be sent, without sending anything")
	if err := fs.Parse(args); err != nil {
		return parseError(err)
	}
	if fs.NArg() > 0 || *limit < 0 {
		fmt.Fprintln(errOut, "match takes no arguments, and --limit cannot be negative")
		return errUsage
	}

	s, err := settings.Load(*configPath)
	if err != nil {
		return err
	}
	master, err := resume.Load(s.Match.Resume)
	if err != nil {
		return err
	}
	if *preview {
		fmt.Fprint(out, "This is all that is sent from your resume. Nothing was sent now.\n\n"+master.ForLLM())
		return nil
	}
	client, err := buildLLM(s)
	if err != nil {
		return err
	}
	if *limit > 0 {
		s.Match.MaxJobsPerRun = *limit
	}

	db, closeDB, err := openDB(s)
	if err != nil {
		return err
	}
	defer closeDB()
	st := store.NewMatchStore(db)
	if !st.Ready(ctx) {
		return errMigrate
	}

	r := &match.Runner{
		Repo: st, LLM: client, Master: master, RenderPDF: resume.RenderPDF,
		OutputDir: s.Match.OutputDir, Preference: locationPreference(s),
		Threshold: s.Match.Threshold, Limit: s.Match.MaxJobsPerRun, Out: out, Color: style.For(out),
	}
	err = r.Run(ctx)
	if u := client.Usage(); u.Input+u.Output > 0 {
		fmt.Fprintf(out, "Tokens used: %d in, %d cache write, %d cache read, %d out.\n", u.Input, u.CacheWrite, u.CacheRead, u.Output)
	}
	return err
}

func locationPreference(s *settings.Settings) string {
	preference := s.Search.Location
	if s.Search.IncludeRemote {
		preference += ", or remote from there"
	}
	return preference
}

func buildLLM(s *settings.Settings) (llm.Client, error) {
	switch s.Match.Provider {
	case "openai":
		if s.OpenAIAPIKey == "" {
			return nil, errors.New("OPENAI_API_KEY is not set")
		}
		return llm.NewOpenAI(s.OpenAIAPIKey, s.Match.Model, s.Match.Effort), nil
	case "anthropic":
		if s.AnthropicAPIKey == "" {
			return nil, errors.New("ANTHROPIC_API_KEY is not set")
		}
		return llm.NewClaude(s.AnthropicAPIKey, s.Match.Model, s.Match.Effort), nil
	default:
		return nil, fmt.Errorf("unknown match.provider %q", s.Match.Provider)
	}
}

// Package cli implements the autopilot commands.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
	"github.com/Milua25/go-job-application-tracker/internal/repository/sqlconnect"
	"gorm.io/gorm"
)

const usage = `Usage: autopilot <command> [options]

Commands:
  find                  Search the configured sources and save new jobs
  add <url>             Add a job from its web page
  add --file <job.txt>  Add a job description from a text file
  match                 Score saved jobs and prepare tailored resumes
  review                Go through the matches and apply, one at a time
  applications          List recorded job applications and pipeline summary
  status <id> <status>  Update an application's status or view its history
  prune                 Remove saved jobs that no longer match config.yaml's filter

Run "autopilot <command> -h" for a command's options.
`

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// errUsage marks errors caused by how the command was typed.
var errUsage = errors.New("usage")

// Run executes one command and returns the process exit code.
func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	slog.SetDefault(slog.New(slog.NewJSONHandler(errOut, &slog.HandlerOptions{Level: slog.LevelWarn})))

	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return exitUsage
	}
	var err error
	switch args[0] {
	case "find":
		err = runFind(ctx, args[1:], out, errOut)
	case "add":
		err = runAdd(ctx, args[1:], in, out, errOut)
	case "match":
		err = runMatch(ctx, args[1:], out, errOut)
	case "review":
		err = runReview(ctx, args[1:], in, out, errOut)
	case "applications", "apps":
		err = runApplications(ctx, args[1:], out, errOut)
	case "status":
		err = runStatus(ctx, args[1:], out, errOut)
	case "prune":
		err = runPrune(ctx, args[1:], out, errOut)
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return exitOK
	default:
		fmt.Fprintf(errOut, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}

	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.Is(err, errUsage):
		return exitUsage
	default:
		fmt.Fprintln(errOut, style.For(errOut).Red("error:"), job.Printable(err.Error()))
		return exitError
	}
}

var errMigrate = errors.New("the autopilot tables are missing: run \"make migrate-up\" first")

// openDB connects to the database. The caller must call the returned func.
func openDB(s *settings.Settings) (*gorm.DB, func(), error) {
	db, err := sqlconnect.ConnectToPgDB(s.DB.DSN(), slog.Default())
	if err != nil {
		return nil, nil, fmt.Errorf("connect to the database: %w", err)
	}
	return db, func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}, nil
}

func openStore(ctx context.Context, s *settings.Settings) (*store.JobStore, func(), error) {
	db, closeDB, err := openDB(s)
	if err != nil {
		return nil, nil, err
	}
	st := store.NewJobStore(db)
	if !st.Ready(ctx) {
		closeDB()
		return nil, nil, errMigrate
	}
	return st, closeDB, nil
}

func shortID(j *job.Job) string { return j.ID.String()[:8] }

func describe(j *job.Job) string {
	s := job.Printable(j.Title)
	if j.Company != "" {
		s += " | " + job.Printable(j.Company)
	}
	if j.Location != "" {
		s += " | " + job.Printable(j.Location)
	}
	if j.IsRemote {
		s += " (remote)"
	}
	return s
}

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/review"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
	"github.com/google/uuid"
)

type statusRepo interface {
	FindApplicationByIDPrefix(ctx context.Context, userID uuid.UUID, prefix string) (*store.Application, error)
	UpdateApplicationStatus(ctx context.Context, userID, appID uuid.UUID, statusLabel, note string, at time.Time) (string, error)
	ListApplicationHistory(ctx context.Context, userID, appID uuid.UUID) ([]store.StatusHistoryEntry, error)
}

type statusOptions struct {
	config  string
	appID   string
	status  string
	note    string
	history bool
}

var statusAliases = map[string]string{
	"bookmarked":          "Bookmarked",
	"bookmark":            "Bookmarked",
	"applied":             "Applied",
	"apply":               "Applied",
	"phone screen":        "Phone Screen",
	"screen":              "Phone Screen",
	"phone":               "Phone Screen",
	"recruiter":           "Phone Screen",
	"interview":           "Phone Screen",
	"interviewing":        "Phone Screen",
	"technical interview": "Technical Interview",
	"technical":           "Technical Interview",
	"tech":                "Technical Interview",
	"final interview":     "Final Interview",
	"final":               "Final Interview",
	"onsite":              "Final Interview",
	"offer":               "Offer",
	"rejected":            "Rejected",
	"reject":              "Rejected",
	"withdrawn":           "Withdrawn",
	"withdraw":            "Withdrawn",
}

func normalizeStatus(raw string) (string, bool) {
	key := strings.ToLower(strings.Join(strings.Fields(raw), " "))
	canonical, ok := statusAliases[key]
	return canonical, ok
}

func parseStatus(args []string, errOut io.Writer) (statusOptions, error) {
	var o statusOptions
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprint(errOut, "Usage:\n  autopilot status <id> <status> [--note \"...\"]\n  autopilot status <id> --history\n\n"+
			"Statuses (with aliases):\n"+
			"  Bookmarked (bookmark)\n"+
			"  Applied (apply)\n"+
			"  Phone Screen (screen, phone, recruiter, interview, interviewing)\n"+
			"  Technical Interview (technical, tech)\n"+
			"  Final Interview (final, onsite)\n"+
			"  Offer\n"+
			"  Rejected (reject)\n"+
			"  Withdrawn (withdraw)\n\nOptions:\n")
		fs.PrintDefaults()
	}
	fs.StringVar(&o.config, "config", defaultConfigPath, "path to the settings file")
	fs.StringVar(&o.note, "note", "", "optional note to record in the status history")
	fs.BoolVar(&o.history, "history", false, "show the status history for the application")

	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return o, parseError(err)
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}

	if len(positional) == 0 {
		fs.Usage()
		return o, errUsage
	}
	o.appID = positional[0]
	rest := strings.TrimSpace(strings.Join(positional[1:], " "))

	if o.history {
		if rest != "" || o.note != "" {
			fmt.Fprintln(errOut, "--history cannot be combined with a new status or --note")
			return o, errUsage
		}
		return o, nil
	}
	if rest == "" {
		fs.Usage()
		return o, errUsage
	}
	canonical, ok := normalizeStatus(rest)
	if !ok {
		fmt.Fprintf(errOut, "unknown status %q\n\n", rest)
		fs.Usage()
		return o, errUsage
	}
	o.status = canonical
	return o, nil
}

func runStatus(ctx context.Context, args []string, out, errOut io.Writer) error {
	o, err := parseStatus(args, errOut)
	if err != nil {
		return err
	}
	s, err := settings.Load(o.config)
	if err != nil {
		return err
	}
	if s.UserEmail == "" {
		return errors.New("AUTOPILOT_USER_EMAIL is not set: use the email of your account in this app")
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

	if o.history {
		return showStatusHistory(ctx, st, userID, o.appID, out)
	}
	return updateStatus(ctx, st, userID, o.appID, o.status, strings.TrimSpace(o.note), out)
}

func formatAppLabel(app *store.Application) string {
	title := job.Printable(app.JobTitle)
	if app.Company != "" {
		return job.Printable(app.Company) + " | " + title
	}
	return title
}

func updateStatus(ctx context.Context, repo statusRepo, userID uuid.UUID, prefix, statusLabel, note string, out io.Writer) error {
	app, err := repo.FindApplicationByIDPrefix(ctx, userID, prefix)
	if err != nil {
		return err
	}
	updated, err := repo.UpdateApplicationStatus(ctx, userID, app.ID, statusLabel, note, time.Now())
	if err != nil {
		return err
	}
	color := style.For(out)
	fmt.Fprintf(out, "Updated %s (%s): %s -> %s\n",
		app.ID.String()[:8],
		formatAppLabel(app),
		colorStatus(color, job.Printable(app.Status)),
		colorStatus(color, job.Printable(updated)),
	)
	if note != "" {
		fmt.Fprintf(out, "Note: %s\n", job.Printable(note))
	}
	return nil
}

func showStatusHistory(ctx context.Context, repo statusRepo, userID uuid.UUID, prefix string, out io.Writer) error {
	app, err := repo.FindApplicationByIDPrefix(ctx, userID, prefix)
	if err != nil {
		return err
	}
	entries, err := repo.ListApplicationHistory(ctx, userID, app.ID)
	if err != nil {
		return err
	}
	color := style.For(out)
	fmt.Fprintf(out, "%s  %s  (current: %s)\n\n",
		app.ID.String()[:8],
		color.Bold(formatAppLabel(app)),
		colorStatus(color, job.Printable(app.Status)),
	)
	if len(entries) == 0 {
		fmt.Fprintln(out, "No status history recorded.")
		return nil
	}
	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, []string{
			e.ChangedAt.Local().Format("2006-01-02 15:04"),
			colorStatus(color, job.Printable(e.Status)),
			job.Printable(e.Notes),
		})
	}
	style.NewTable([]style.Column{
		{Header: "DATE"},
		{Header: "STATUS"},
		{Header: "NOTES"},
	}, color).Render(out, rows)
	return nil
}

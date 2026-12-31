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

type applicationRepo interface {
	ListApplications(ctx context.Context, userID uuid.UUID, status string, onDate *time.Time, limit int) ([]store.Application, error)
	PipelineCounts(ctx context.Context) (map[string]int64, error)
	StatusCounts(ctx context.Context, userID uuid.UUID) ([]store.StatusCount, error)
	DailyCounts(ctx context.Context, userID uuid.UUID, limit int) ([]store.DailyCount, error)
	AppliedCounts(ctx context.Context, userID uuid.UUID, today, weekStart time.Time) (int64, int64, error)
}

func runApplications(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("applications", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", defaultConfigPath, "path to the settings file")
	status := fs.String("status", "", "filter by status (e.g. Applied, Phone Screen, Offer)")
	today := fs.Bool("today", false, "only show applications recorded today")
	daily := fs.Bool("daily", false, "show a per-day count of recorded applications")
	limit := fs.Int("limit", 0, "show at most this many applications or days (0 = all)")
	if err := fs.Parse(args); err != nil {
		return parseError(err)
	}
	if fs.NArg() > 0 || *limit < 0 {
		fmt.Fprintln(errOut, "applications takes no arguments, and --limit cannot be negative")
		return errUsage
	}
	if *today && *daily {
		fmt.Fprintln(errOut, "--today and --daily cannot be used together")
		return errUsage
	}
	if *daily && strings.TrimSpace(*status) != "" {
		fmt.Fprintln(errOut, "--daily cannot be combined with --status")
		return errUsage
	}

	s, err := settings.Load(*configPath)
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

	now := time.Now()
	todayDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if *daily {
		return showDailyCounts(ctx, st, userID, *limit, todayDate, out)
	}

	var onDate *time.Time
	if *today {
		onDate = &todayDate
	}
	filterStatus := strings.TrimSpace(*status)
	if canonical, ok := normalizeStatus(filterStatus); ok {
		filterStatus = canonical
	}
	return listApplications(ctx, st, userID, filterStatus, onDate, *limit, s.Match.Threshold, todayDate, out)
}

func showDailyCounts(ctx context.Context, repo applicationRepo, userID uuid.UUID, limit int, todayDate time.Time, out io.Writer) error {
	color := style.For(out)
	days, err := repo.DailyCounts(ctx, userID, limit)
	if err != nil {
		return err
	}
	todayCount, weekCount, err := repo.AppliedCounts(ctx, userID, todayDate, todayDate.AddDate(0, 0, -6))
	if err != nil {
		return err
	}
	if len(days) == 0 {
		fmt.Fprintln(out, "No dated applications recorded yet.")
		return nil
	}
	rows := make([][]string, 0, len(days))
	for _, d := range days {
		label := d.Day.Format("2006-01-02 (Mon)")
		if d.Day.Format("2006-01-02") == todayDate.Format("2006-01-02") {
			label += " " + color.Green("(today)")
		}
		rows = append(rows, []string{label, fmt.Sprintf("%d", d.Count)})
	}
	style.NewTable([]style.Column{
		{Header: "DATE"},
		{Header: "APPLIED", Right: true},
	}, color).Render(out, rows)
	fmt.Fprintf(out, "\nActivity: %d today, %d in last 7 days\n", todayCount, weekCount)
	return nil
}

func listApplications(ctx context.Context, repo applicationRepo, userID uuid.UUID, status string, onDate *time.Time, limit, threshold int, todayDate time.Time, out io.Writer) error {
	color := style.For(out)
	apps, err := repo.ListApplications(ctx, userID, status, onDate, limit)
	if err != nil {
		return err
	}
	counts, err := repo.PipelineCounts(ctx)
	if err != nil {
		return err
	}
	statusCounts, err := repo.StatusCounts(ctx, userID)
	if err != nil {
		return err
	}
	todayCount, weekCount, err := repo.AppliedCounts(ctx, userID, todayDate, todayDate.AddDate(0, 0, -6))
	if err != nil {
		return err
	}

	if len(apps) == 0 {
		switch {
		case status != "" && onDate != nil:
			fmt.Fprintf(out, "No applications with status %q recorded today.\n", status)
		case status != "":
			fmt.Fprintf(out, "No applications with status %q.\n", status)
		case onDate != nil:
			fmt.Fprintln(out, "No applications recorded today.")
		default:
			fmt.Fprintln(out, "No applications recorded yet.")
		}
	} else {
		rows := make([][]string, 0, len(apps))
		for _, a := range apps {
			date := "-"
			if a.AppliedAt != nil {
				date = a.AppliedAt.Format("2006-01-02")
			}
			score := color.Dim("-")
			if a.Score >= 0 {
				score = color.Score(fmt.Sprintf("%d", a.Score), a.Score, threshold)
			}
			rows = append(rows, []string{
				a.ID.String()[:8],
				date,
				colorStatus(color, job.Printable(a.Status)),
				score,
				style.Truncate(job.Printable(a.Company), 24),
				style.Truncate(job.Printable(a.JobTitle), 42),
				color.Dim(job.Printable(a.JobURL)),
			})
		}
		style.NewTable([]style.Column{
			{Header: "ID"},
			{Header: "DATE"},
			{Header: "STATUS"},
			{Header: "SCORE", Right: true},
			{Header: "COMPANY", MaxWidth: 24},
			{Header: "TITLE", MaxWidth: 42},
			{Header: "URL"},
		}, color).Render(out, rows)

		noun := "applications"
		if len(apps) == 1 {
			noun = "application"
		}
		fmt.Fprintf(out, "\n%s\n", color.Bold(fmt.Sprintf("%d %s.", len(apps), noun)))
	}

	if todayCount > 0 || weekCount > 0 || len(apps) > 0 {
		fmt.Fprintf(out, "Activity: %d today, %d in last 7 days\n", todayCount, weekCount)
	}
	if len(statusCounts) > 0 {
		parts := make([]string, 0, len(statusCounts))
		for _, sc := range statusCounts {
			parts = append(parts, fmt.Sprintf("%d %s", sc.Count, colorStatus(color, job.Printable(sc.Status))))
		}
		fmt.Fprintf(out, "Statuses: %s\n", strings.Join(parts, ", "))
	}
	totalJobs := counts["applied"] + counts["approved"] + counts["undecided"] + counts["skipped"]
	if totalJobs > 0 {
		fmt.Fprintf(out, "Pipeline: %d applied, %d approved, %d undecided, %d skipped\n",
			counts["applied"], counts["approved"], counts["undecided"], counts["skipped"])
	}
	return nil
}

func colorStatus(color style.Palette, status string) string {
	switch strings.ToLower(status) {
	case "offer", "applied":
		return color.Green(status)
	case "phone screen", "technical interview", "final interview":
		return color.Yellow(status)
	case "rejected":
		return color.Red(status)
	case "withdrawn", "bookmarked":
		return color.Dim(status)
	default:
		return status
	}
}

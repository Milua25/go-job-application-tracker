package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
	"github.com/google/uuid"
)

type pruneRepo interface {
	ListAll(ctx context.Context) ([]*job.Job, error)
	ListPrunable(ctx context.Context, includeManual bool) ([]*job.Job, error)
	DeleteJobs(ctx context.Context, ids []uuid.UUID) (int64, error)
}

func runPrune(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", defaultConfigPath, "path to the settings file")
	dryRun := fs.Bool("dry-run", false, "show jobs that would be removed without deleting them")
	includeManual := fs.Bool("include-manual", false, "also check jobs added manually with add")
	includeDuplicates := fs.Bool("duplicates", false, "also remove duplicate jobs whose original is already saved")
	if err := fs.Parse(args); err != nil {
		return parseError(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "prune takes no arguments, got %q\n", fs.Arg(0))
		return errUsage
	}

	s, err := settings.Load(*configPath)
	if err != nil {
		return err
	}
	st, closeDB, err := openStore(ctx, s)
	if err != nil {
		return err
	}
	defer closeDB()

	f := s.Filter
	filter := job.NewFilter(f.TitleAny, f.SeniorityAny, f.LocationAny, f.RemoteLocationAny)
	return prune(ctx, filter, st, *dryRun, *includeManual, *includeDuplicates, out)
}

func prune(ctx context.Context, filter job.Filter, repo pruneRepo, dryRun, includeManual, includeDuplicates bool, out io.Writer) error {
	color := style.For(out)
	jobs, err := repo.ListPrunable(ctx, includeManual)
	if err != nil {
		return err
	}

	var dups map[uuid.UUID]uuid.UUID
	if includeDuplicates {
		all, err := repo.ListAll(ctx)
		if err != nil {
			return err
		}
		prunable := make(map[uuid.UUID]bool, len(jobs))
		for _, j := range jobs {
			prunable[j.ID] = true
		}
		dups = findDuplicatesToPrune(all, prunable)
	}

	type entry struct {
		j      *job.Job
		reason string
	}
	var drop []entry
	for _, j := range jobs {
		switch {
		case !filter.Match(j):
			drop = append(drop, entry{j: j, reason: "filter"})
		case includeDuplicates:
			if origID, ok := dups[j.ID]; ok {
				drop = append(drop, entry{j: j, reason: color.Yellow("duplicate of " + origID.String()[:8])})
			}
		}
	}
	if len(drop) == 0 {
		fmt.Fprintln(out, "No jobs to prune.")
		return nil
	}

	rows := make([][]string, 0, len(drop))
	ids := make([]uuid.UUID, 0, len(drop))
	for _, d := range drop {
		j := d.j
		ids = append(ids, j.ID)
		rows = append(rows, []string{
			shortID(j),
			job.Printable(j.Source),
			style.Truncate(job.Printable(j.Title), 45),
			style.Truncate(job.Printable(j.Company), 24),
			style.Truncate(formatLocation(j), 28),
			d.reason,
		})
	}
	style.NewTable([]style.Column{
		{Header: "ID"},
		{Header: "SOURCE"},
		{Header: "TITLE", MaxWidth: 45},
		{Header: "COMPANY", MaxWidth: 24},
		{Header: "LOCATION", MaxWidth: 28},
		{Header: "REASON"},
	}, color).Render(out, rows)

	if dryRun {
		fmt.Fprintf(out, "\n%s\n", color.Yellow(fmt.Sprintf("%d of %d checked jobs would be removed (dry run; nothing deleted).", len(drop), len(jobs))))
		return nil
	}
	deleted, err := repo.DeleteJobs(ctx, ids)
	if err != nil {
		return fmt.Errorf("delete jobs: %w", err)
	}
	fmt.Fprintf(out, "\n%s\n", color.Bold(fmt.Sprintf("Removed %d of %d checked jobs.", deleted, len(jobs))))
	return nil
}

// findDuplicatesToPrune returns duplicate job IDs mapped to the kept original.
// Protected (non-prunable) jobs and full descriptions are always preferred as
// the canonical copy so a snippet never displaces a full posting.
func findDuplicatesToPrune(all []*job.Job, prunable map[uuid.UUID]bool) map[uuid.UUID]uuid.UUID {
	ordered := slices.Clone(all)
	slices.SortStableFunc(ordered, func(a, b *job.Job) int {
		aProt, bProt := !prunable[a.ID], !prunable[b.ID]
		if aProt != bProt {
			if aProt {
				return -1
			}
			return 1
		}
		aFull, bFull := a.DescriptionStatus == job.DescriptionFull, b.DescriptionStatus == job.DescriptionFull
		if aFull != bFull {
			if aFull {
				return -1
			}
			return 1
		}
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return slices.Compare(a.ID[:], b.ID[:])
	})

	dups := map[uuid.UUID]uuid.UUID{}
	var kept []*job.Job
	for _, j := range ordered {
		found := false
		for _, k := range kept {
			if k.DescriptionStatus != job.DescriptionFull && j.DescriptionStatus == job.DescriptionFull {
				continue
			}
			linked := j.PossibleDuplicateOf != nil && *j.PossibleDuplicateOf == k.ID
			if linked || job.IsDuplicateOf(j, k) {
				if prunable[j.ID] {
					dups[j.ID] = k.ID
				}
				found = true
				break
			}
		}
		if !found {
			kept = append(kept, j)
		}
	}
	return dups
}

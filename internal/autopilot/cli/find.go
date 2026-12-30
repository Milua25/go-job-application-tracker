package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/source"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
)

const maxNeedsListed = 20

func runFind(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("find", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", "config.yaml", "path to the settings file")
	role := fs.String("role", "", "search for this role instead of the configured ones")
	keywords := fs.String("keywords", "", "comma-separated words to add to the search")
	location := fs.String("location", "", "search in this location instead of the configured one")
	if err := fs.Parse(args); err != nil {
		return parseError(err)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "find takes no arguments, got %q\n", fs.Arg(0))
		return errUsage
	}

	s, err := settings.Load(*configPath)
	if err != nil {
		return err
	}
	applyOverrides(s, *role, *keywords, *location)
	if len(s.Search.Roles) == 0 || s.Search.Location == "" {
		return errors.New("config needs at least one search role and a location")
	}
	f := s.Filter
	filter := job.NewFilter(f.TitleAny, f.SeniorityAny, f.LocationAny, f.RemoteLocationAny)
	sources := buildSources(s, filter)
	if len(sources) == 0 {
		return errors.New("no job sources are enabled in the config")
	}

	st, closeDB, err := openStore(ctx, s)
	if err != nil {
		return err
	}
	defer closeDB()

	q := source.Query{
		Roles: s.Search.Roles, Keywords: s.Search.Keywords,
		Location: s.Search.Location, IncludeRemote: s.Search.IncludeRemote,
	}
	return find(ctx, sources, q, filter, st, out)
}

// applyOverrides makes command-line values replace the configured search and
// the filter that goes with it; otherwise the filter would discard the results.
func applyOverrides(s *settings.Settings, role, keywords, location string) {
	if role != "" {
		s.Search.Roles = []string{role}
		s.Filter.TitleAny, s.Filter.SeniorityAny = nil, nil
		for _, w := range strings.Fields(role) {
			switch strings.ToLower(w) {
			case "senior", "sr", "staff", "lead", "principal", "engineer", "developer":
			default:
				s.Filter.TitleAny = append(s.Filter.TitleAny, w)
			}
		}
	}
	if keywords != "" {
		s.Search.Keywords = nil
		for _, k := range strings.Split(keywords, ",") {
			if k = strings.TrimSpace(k); k != "" {
				s.Search.Keywords = append(s.Search.Keywords, k)
			}
		}
	}
	if location != "" {
		s.Search.Location = location
		city, _, _ := strings.Cut(location, ",")
		s.Filter.LocationAny = []string{city}
	}
}

func buildSources(s *settings.Settings, filter job.Filter) []source.JobSource {
	c := source.NewHTTPClient()
	var out []source.JobSource
	if j := s.Sources.JSearch; j.Enabled {
		out = append(out, source.NewJSearch(c, s.JSearchAPIKey, source.JSearchOptions{
			Country: j.Country, DatePosted: j.DatePosted,
			PagesPerSearch: j.PagesPerSearch, ExcludePublishers: j.ExcludePublishers,
		}))
	}
	if a := s.Sources.Adzuna; a.Enabled {
		out = append(out, source.NewAdzuna(c, s.AdzunaAppID, s.AdzunaAppKey, source.AdzunaOptions{
			Country: a.Country, MaxDaysOld: a.MaxDaysOld,
			PagesPerSearch: a.PagesPerSearch, ResultsPerPage: a.ResultsPerPage,
		}))
	}
	if s.Sources.Remotive {
		out = append(out, source.NewRemotive(c))
	}
	if s.Sources.Himalayas {
		country := s.Sources.JSearch.Country
		if country == "" {
			country = "CA"
		}
		out = append(out, source.NewHimalayas(c, country))
	}
	if len(s.Sources.Greenhouse) > 0 {
		out = append(out, source.NewGreenhouse(c, s.Sources.Greenhouse))
	}
	if len(s.Sources.Lever) > 0 {
		out = append(out, source.NewLever(c, s.Sources.Lever, false))
	}
	if len(s.Sources.LeverEU) > 0 {
		out = append(out, source.NewLever(c, s.Sources.LeverEU, true))
	}
	if len(s.Sources.Ashby) > 0 {
		out = append(out, source.NewAshby(c, s.Sources.Ashby))
	}
	if len(s.Sources.Workday) > 0 {
		out = append(out, source.NewWorkday(c, s.Sources.Workday, filter.Match))
	}
	if len(s.Sources.SmartRecruiters) > 0 {
		out = append(out, source.NewSmartRecruiters(c, s.Sources.SmartRecruiters, filter.Match))
	}
	return out
}

// find keeps going when a source fails, so one outage does not cost the day's
// results, and reports the failure at the end.
func find(ctx context.Context, sources []source.JobSource, q source.Query, filter job.Filter, repo job.Repository, out io.Writer) error {
	color := style.For(out)
	var errs []error
	created := 0
	for _, src := range sources {
		found, err := src.Find(ctx, q)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
		}
		var fresh []*job.Job
		updated, filtered, duplicates := 0, 0, 0
		for _, j := range found {
			if !filter.Match(j) {
				filtered++
				continue
			}
			res, err := repo.Save(ctx, j)
			if err != nil {
				return errors.Join(append(errs, fmt.Errorf("save job: %w", err))...)
			}
			switch res {
			case job.Created:
				if j.PossibleDuplicateOf != nil {
					duplicates++
				} else {
					fresh = append(fresh, j)
				}
			case job.Updated:
				updated++
			}
		}
		created += len(fresh)
		if duplicates > 0 {
			fmt.Fprintf(out, "%s %d found, %d not relevant, %d duplicate, %d new, %d changed\n",
				color.Bold(src.Name()+":"), len(found), filtered, duplicates, len(fresh), updated)
		} else {
			fmt.Fprintf(out, "%s %d found, %d not relevant, %d new, %d changed\n",
				color.Bold(src.Name()+":"), len(found), filtered, len(fresh), updated)
		}
		if len(fresh) > 0 {
			cols := []style.Column{
				{Header: "ID"},
				{Header: "TITLE", MaxWidth: 50},
				{Header: "COMPANY", MaxWidth: 28},
				{Header: "LOCATION", MaxWidth: 34},
			}
			rows := make([][]string, 0, len(fresh))
			for _, j := range fresh {
				rows = append(rows, []string{
					shortID(j),
					style.Truncate(job.Printable(j.Title), 50),
					style.Truncate(job.Printable(j.Company), 28),
					style.Truncate(formatLocation(j), 34),
				})
			}
			style.NewTable(cols, color).Render(out, rows)
		}
	}
	fmt.Fprintf(out, "\n%s\n", color.Bold(fmt.Sprintf("%d new jobs saved.", created)))

	needs, err := repo.ListNeedingDescription(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	if len(needs) > 0 {
		fmt.Fprintf(out, "\n%s Copy it from the page, then run:\n  autopilot add --job <id>\n",
			color.Yellow(fmt.Sprintf("%d jobs need a full description.", len(needs))))
		shown := min(len(needs), maxNeedsListed)
		rows := make([][]string, 0, shown)
		for _, j := range needs[:shown] {
			rows = append(rows, []string{
				shortID(j),
				style.Truncate(job.Printable(j.Title), 45),
				style.Truncate(job.Printable(j.Company), 24),
				style.Truncate(formatLocation(j), 28),
				color.Dim(job.Printable(j.URL)),
			})
		}
		style.NewTable([]style.Column{
			{Header: "ID"},
			{Header: "TITLE", MaxWidth: 45},
			{Header: "COMPANY", MaxWidth: 24},
			{Header: "LOCATION", MaxWidth: 28},
			{Header: "URL"},
		}, color).Render(out, rows)
		if len(needs) > maxNeedsListed {
			fmt.Fprintf(out, "  ...and %d more\n", len(needs)-maxNeedsListed)
		}
	}
	return errors.Join(errs...)
}

func formatLocation(j *job.Job) string {
	loc := job.Printable(j.Location)
	if !j.IsRemote {
		return loc
	}
	if loc == "" {
		return "Remote"
	}
	return loc + " (remote)"
}

func parseError(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return errUsage // The flag package has already printed the details.
}

package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

const adzunaBaseURL = "https://api.adzuna.com/v1/api/jobs"

// Adzuna searches jobs via the Adzuna REST API (https://developer.adzuna.com/).
type Adzuna struct {
	client  *http.Client
	baseURL string
	appID   string
	appKey  string
	opts    AdzunaOptions
}

type AdzunaOptions struct {
	Country        string
	MaxDaysOld     int
	PagesPerSearch int
	ResultsPerPage int
}

func NewAdzuna(c *http.Client, appID, appKey string, opts AdzunaOptions) *Adzuna {
	if opts.Country == "" {
		opts.Country = "ca"
	}
	if opts.PagesPerSearch < 1 {
		opts.PagesPerSearch = 1
	}
	if opts.ResultsPerPage < 1 {
		opts.ResultsPerPage = 25
	}
	return &Adzuna{client: c, baseURL: adzunaBaseURL, appID: appID, appKey: appKey, opts: opts}
}

func (a *Adzuna) Name() string { return "adzuna" }

type adzunaResponse struct {
	Results []adzunaJob `json:"results"`
}

type adzunaJob struct {
	ID          json.RawMessage `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	RedirectURL string          `json:"redirect_url"`
	Created     string          `json:"created"`
	Company     struct {
		DisplayName string `json:"display_name"`
	} `json:"company"`
	Location struct {
		DisplayName string   `json:"display_name"`
		Area        []string `json:"area"`
	} `json:"location"`
}

func (a *Adzuna) Find(ctx context.Context, q Query) ([]*job.Job, error) {
	if a.appID == "" || a.appKey == "" {
		return nil, errors.New("ADZUNA_APP_ID and ADZUNA_APP_KEY must be set")
	}

	var jobs []*job.Job
	var errs []error
	seen := map[string]bool{}
	country := strings.ToLower(a.opts.Country)

	for _, role := range q.Roles {
		baseWhat := strings.Join(append([]string{role}, q.Keywords...), " ")
		type searchSpec struct {
			what  string
			where string
		}
		searches := []searchSpec{{what: baseWhat, where: q.Location}}
		if q.IncludeRemote {
			searches = append(searches, searchSpec{what: baseWhat + " remote"})
		}
		for _, spec := range searches {
			for page := 1; page <= a.opts.PagesPerSearch; page++ {
				p := url.Values{
					"app_id":           {a.appID},
					"app_key":          {a.appKey},
					"what":             {spec.what},
					"results_per_page": {strconv.Itoa(a.opts.ResultsPerPage)},
				}
				if spec.where != "" {
					p.Set("where", spec.where)
				}
				if a.opts.MaxDaysOld > 0 {
					p.Set("max_days_old", strconv.Itoa(a.opts.MaxDaysOld))
				}
				target := fmt.Sprintf("%s/%s/search/%d?%s", a.baseURL, url.PathEscape(country), page, p.Encode())
				var res adzunaResponse
				if err := getJSON(ctx, a.client, target, nil, &res); err != nil {
					errs = append(errs, fmt.Errorf("search %q page %d: %w", spec.what, page, err))
					if ctx.Err() != nil || hasStatus(err, 401) || hasStatus(err, 403) || hasStatus(err, 429) {
						return jobs, errors.Join(errs...)
					}
					break
				}
				for _, r := range res.Results {
					id := rawIDString(r.ID)
					if id == "" || seen[id] {
						continue
					}
					seen[id] = true
					jobs = append(jobs, a.toJob(id, r))
				}
				if len(res.Results) < a.opts.ResultsPerPage {
					break
				}
			}
		}
	}
	return jobs, errors.Join(errs...)
}

func (a *Adzuna) toJob(id string, r adzunaJob) *job.Job {
	loc := strings.TrimSpace(r.Location.DisplayName)
	if loc == "" && len(r.Location.Area) > 0 {
		loc = strings.Join(r.Location.Area, ", ")
	}
	isRemote := strings.Contains(strings.ToLower(r.Title+" "+loc), "remote")
	return &job.Job{
		Source:      a.Name(),
		ExternalID:  id,
		Title:       r.Title,
		Company:     r.Company.DisplayName,
		Location:    loc,
		IsRemote:    isRemote,
		URL:         r.RedirectURL,
		ApplyURL:    r.RedirectURL,
		Publisher:   "Adzuna",
		Description: r.Description,
		PostedAt:    parseTime(r.Created),
	}
}

func rawIDString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return strings.TrimSpace(str)
	}
	return s
}

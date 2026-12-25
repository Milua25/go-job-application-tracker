package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

const jsearchBaseURL = "https://api.openwebninja.com/jsearch"

// JSearch searches Google for Jobs through OpenWeb Ninja.
// Docs: https://www.openwebninja.com/api/jsearch/llms.txt
type JSearch struct {
	client  *http.Client
	baseURL string
	apiKey  string
	opts    JSearchOptions
}

type JSearchOptions struct {
	Country           string
	DatePosted        string
	PagesPerSearch    int
	ExcludePublishers []string
}

func NewJSearch(c *http.Client, apiKey string, opts JSearchOptions) *JSearch {
	return &JSearch{client: c, baseURL: jsearchBaseURL, apiKey: apiKey, opts: opts}
}

func (s *JSearch) Name() string { return "jsearch" }

type jsearchResponse struct {
	Data struct {
		Jobs []jsearchJob `json:"jobs"`
	} `json:"data"`
}

type jsearchJob struct {
	ID           string `json:"job_id"`
	Title        string `json:"job_title"`
	Employer     string `json:"employer_name"`
	Publisher    string `json:"job_publisher"`
	ApplyLink    string `json:"job_apply_link"`
	GoogleLink   string `json:"job_google_link"`
	Description  string `json:"job_description"`
	Location     string `json:"job_location"`
	City         string `json:"job_city"`
	State        string `json:"job_state"`
	Country      string `json:"job_country"`
	IsRemote     bool   `json:"job_is_remote"`
	PostedAt     int64  `json:"job_posted_at_timestamp"`
	ApplyOptions []struct {
		Link      string `json:"apply_link"`
		Publisher string `json:"publisher"`
		IsDirect  bool   `json:"is_direct"`
	} `json:"apply_options"`
}

func (s *JSearch) Find(ctx context.Context, q Query) ([]*job.Job, error) {
	if s.apiKey == "" {
		return nil, errors.New("JSEARCH_API_KEY is not set")
	}

	var jobs []*job.Job
	var errs []error
	seen := map[string]bool{}
	for _, role := range q.Roles {
		text := strings.Join(append([]string{role}, q.Keywords...), " ")
		searches := []url.Values{s.params(text+" in "+q.Location, false)}
		if q.IncludeRemote {
			searches = append(searches, s.params(text, true))
		}
		for _, p := range searches {
			var res jsearchResponse
			err := getJSON(ctx, s.client, s.baseURL+"/search-v2?"+p.Encode(), http.Header{"X-Api-Key": {s.apiKey}}, &res)
			if err != nil {
				errs = append(errs, fmt.Errorf("search %q: %w", p.Get("query"), err))
				// These will not improve on the next search, so stop spending requests.
				if ctx.Err() != nil || hasStatus(err, 401) || hasStatus(err, 403) || hasStatus(err, 429) {
					return jobs, errors.Join(errs...)
				}
				continue
			}
			for _, r := range res.Data.Jobs {
				if r.ID == "" || seen[r.ID] || s.excluded(r.Publisher) {
					continue
				}
				seen[r.ID] = true
				jobs = append(jobs, s.toJob(r))
			}
		}
	}
	return jobs, errors.Join(errs...)
}

func (s *JSearch) params(query string, remote bool) url.Values {
	p := url.Values{
		"query":       {query},
		"country":     {strings.ToLower(s.opts.Country)},
		"date_posted": {s.opts.DatePosted},
		"num_pages":   {strconv.Itoa(s.opts.PagesPerSearch)},
	}
	if remote {
		p.Set("work_from_home", "true")
	}
	if len(s.opts.ExcludePublishers) > 0 {
		p.Set("exclude_job_publishers", strings.Join(s.opts.ExcludePublishers, ","))
	}
	return p
}

// excluded repeats the publisher check locally in case the API lets one through.
func (s *JSearch) excluded(publisher string) bool {
	for _, x := range s.opts.ExcludePublishers {
		if strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(publisher)) {
			return true
		}
	}
	return false
}

func (s *JSearch) toJob(r jsearchJob) *job.Job {
	loc := r.Location
	if loc == "" {
		loc = r.City
	}
	for _, part := range []string{r.State, countryName(r.Country)} {
		if part != "" && !strings.Contains(strings.ToLower(loc), strings.ToLower(part)) {
			loc = strings.TrimPrefix(loc+", "+part, ", ")
		}
	}

	apply := r.ApplyLink
	for _, o := range r.ApplyOptions {
		if o.IsDirect && o.Link != "" && !s.excluded(o.Publisher) {
			apply = o.Link
			break
		}
	}
	link := r.ApplyLink
	if link == "" {
		link = r.GoogleLink
	}

	j := &job.Job{
		Source: s.Name(), ExternalID: r.ID, Title: r.Title, Company: r.Employer,
		Location: loc, IsRemote: r.IsRemote, URL: link, ApplyURL: apply,
		Publisher: r.Publisher, Description: r.Description,
	}
	if r.PostedAt > 0 {
		t := time.Unix(r.PostedAt, 0).UTC()
		j.PostedAt = &t
	}
	return j
}

// countryName expands CA, which would otherwise read as California.
func countryName(code string) string {
	if strings.EqualFold(code, "CA") {
		return "Canada"
	}
	return code
}

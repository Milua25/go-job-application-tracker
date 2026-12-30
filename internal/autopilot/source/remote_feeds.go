package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

// Remotive reads remote tech postings from https://remotive.com/api/remote-jobs.
type Remotive struct {
	client  *http.Client
	baseURL string
}

func NewRemotive(c *http.Client) *Remotive {
	return &Remotive{client: c, baseURL: "https://remotive.com/api/remote-jobs"}
}

func (r *Remotive) Name() string { return "remotive" }

type remotiveResponse struct {
	Jobs []struct {
		ID              json.RawMessage `json:"id"`
		URL             string          `json:"url"`
		Title           string          `json:"title"`
		CompanyName     string          `json:"company_name"`
		PublicationDate string          `json:"publication_date"`
		Location        string          `json:"candidate_required_location"`
		Description     string          `json:"description"`
	} `json:"jobs"`
}

func (r *Remotive) Find(ctx context.Context, _ Query) ([]*job.Job, error) {
	var res remotiveResponse
	if err := getJSON(ctx, r.client, r.baseURL, nil, &res); err != nil {
		return nil, err
	}
	jobs := make([]*job.Job, 0, len(res.Jobs))
	for _, item := range res.Jobs {
		id := rawIDString(item.ID)
		if id == "" {
			continue
		}
		posted := parseTime(item.PublicationDate)
		if posted == nil {
			if t, err := time.Parse("2006-01-02T15:04:05", strings.TrimSpace(item.PublicationDate)); err == nil {
				utc := t.UTC()
				posted = &utc
			}
		}
		loc := strings.TrimSpace(item.Location)
		if loc == "" {
			loc = "Worldwide"
		}
		jobs = append(jobs, &job.Job{
			Source:      r.Name(),
			ExternalID:  id,
			Title:       item.Title,
			Company:     item.CompanyName,
			Location:    loc,
			IsRemote:    true,
			URL:         item.URL,
			ApplyURL:    item.URL,
			Publisher:   "Remotive",
			Description: htmlToText(item.Description),
			PostedAt:    posted,
		})
	}
	return jobs, nil
}

// Himalayas searches remote jobs via https://himalayas.app/jobs/api/search.
type Himalayas struct {
	client  *http.Client
	baseURL string
	country string
}

func NewHimalayas(c *http.Client, country string) *Himalayas {
	return &Himalayas{
		client:  c,
		baseURL: "https://himalayas.app/jobs/api/search",
		country: strings.ToUpper(strings.TrimSpace(country)),
	}
}

func (h *Himalayas) Name() string { return "himalayas" }

type himalayasResponse struct {
	Jobs []struct {
		GUID                 string   `json:"guid"`
		Title                string   `json:"title"`
		Description          string   `json:"description"`
		CompanyName          string   `json:"companyName"`
		LocationRestrictions []string `json:"locationRestrictions"`
		PubDate              int64    `json:"pubDate"`
		ApplicationLink      string   `json:"applicationLink"`
	} `json:"jobs"`
}

func (h *Himalayas) Find(ctx context.Context, q Query) ([]*job.Job, error) {
	terms := q.Roles
	if len(terms) == 0 {
		terms = []string{"devops"}
	}
	var jobs []*job.Job
	var errs []error
	seen := map[string]bool{}
	for _, role := range terms {
		p := url.Values{
			"q":    {role},
			"page": {"1"},
		}
		if h.country != "" {
			p.Set("country", h.country)
		}
		var res himalayasResponse
		if err := getJSON(ctx, h.client, h.baseURL+"?"+p.Encode(), nil, &res); err != nil {
			errs = append(errs, fmt.Errorf("search %q: %w", role, err))
			if ctx.Err() != nil || hasStatus(err, 429) {
				return jobs, errors.Join(errs...)
			}
			continue
		}
		for _, item := range res.Jobs {
			id := strings.TrimSpace(item.GUID)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			loc := strings.Join(item.LocationRestrictions, " / ")
			if loc == "" {
				loc = "Worldwide"
			}
			var posted *time.Time
			if item.PubDate > 0 {
				t := time.Unix(item.PubDate, 0).UTC()
				posted = &t
			}
			jobs = append(jobs, &job.Job{
				Source:      h.Name(),
				ExternalID:  id,
				Title:       item.Title,
				Company:     item.CompanyName,
				Location:    loc,
				IsRemote:    true,
				URL:         item.ApplicationLink,
				ApplyURL:    item.ApplicationLink,
				Publisher:   "Himalayas",
				Description: htmlToText(item.Description),
				PostedAt:    posted,
			})
		}
	}
	return jobs, errors.Join(errs...)
}

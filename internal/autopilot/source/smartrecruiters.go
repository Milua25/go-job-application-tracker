package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

const smartRecruitersPageSize = 100

type smartRecruiters struct {
	client  *http.Client
	baseURL string
}

func newSmartRecruiters(c *http.Client) *smartRecruiters {
	return &smartRecruiters{client: c, baseURL: "https://api.smartrecruiters.com/v1/companies"}
}

// SmartRecruiters reads public company job boards on SmartRecruiters.
type SmartRecruiters struct {
	api       *smartRecruiters
	companies []string
	match     func(*job.Job) bool
}

func NewSmartRecruiters(c *http.Client, companies []string, match func(*job.Job) bool) *SmartRecruiters {
	return &SmartRecruiters{api: newSmartRecruiters(c), companies: companies, match: match}
}

func (s *SmartRecruiters) Name() string { return "smartrecruiters" }

type srListResponse struct {
	TotalFound int `json:"totalFound"`
	Content    []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		ReleasedDate string `json:"releasedDate"`
		Location     struct {
			City    string `json:"city"`
			Region  string `json:"region"`
			Country string `json:"country"`
			Remote  bool   `json:"remote"`
		} `json:"location"`
		Company struct {
			Name string `json:"name"`
		} `json:"company"`
	} `json:"content"`
}

type srDetailResponse struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ReleasedDate string `json:"releasedDate"`
	PostingURL   string `json:"postingUrl"`
	ApplyURL     string `json:"applyUrl"`
	Company      struct {
		Name string `json:"name"`
	} `json:"company"`
	Location struct {
		City    string `json:"city"`
		Region  string `json:"region"`
		Country string `json:"country"`
		Remote  bool   `json:"remote"`
	} `json:"location"`
	JobAd struct {
		Sections map[string]struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"sections"`
	} `json:"jobAd"`
}

func (s *SmartRecruiters) Find(ctx context.Context, _ Query) ([]*job.Job, error) {
	var jobs []*job.Job
	var errs []error
	for _, company := range s.companies {
		found, err := s.findCompany(ctx, company)
		jobs = append(jobs, found...)
		if err != nil {
			errs = append(errs, fmt.Errorf("board %q: %w", company, err))
			if ctx.Err() != nil {
				break
			}
		}
	}
	return jobs, errors.Join(errs...)
}

func (s *SmartRecruiters) findCompany(ctx context.Context, company string) ([]*job.Job, error) {
	var jobs []*job.Job
	for offset := 0; ; offset += smartRecruitersPageSize {
		u := fmt.Sprintf("%s/%s/postings?limit=%d&offset=%d",
			s.api.baseURL, url.PathEscape(company), smartRecruitersPageSize, offset)
		var res srListResponse
		if err := getJSON(ctx, s.api.client, u, nil, &res); err != nil {
			return jobs, err
		}
		for _, item := range res.Content {
			loc := joinLocation(item.Location.City, item.Location.Region, countryName(item.Location.Country))
			comp := strings.TrimSpace(item.Company.Name)
			if comp == "" {
				comp = company
			}
			summary := &job.Job{
				Source:   s.Name(),
				Title:    item.Name,
				Company:  comp,
				Location: loc,
				IsRemote: item.Location.Remote,
			}
			if s.match != nil && !s.match(summary) {
				continue
			}
			j, err := s.api.get(ctx, company, item.ID)
			if err != nil {
				if ctx.Err() != nil || hasStatus(err, 429) {
					return jobs, err
				}
				continue
			}
			jobs = append(jobs, j)
		}
		if len(res.Content) < smartRecruitersPageSize || offset+len(res.Content) >= res.TotalFound {
			return jobs, nil
		}
	}
}

func (sr *smartRecruiters) list(ctx context.Context, name string) ([]*job.Job, error) {
	return (&SmartRecruiters{api: sr, companies: []string{name}}).Find(ctx, Query{})
}

func (sr *smartRecruiters) get(ctx context.Context, name, id string) (*job.Job, error) {
	u := fmt.Sprintf("%s/%s/postings/%s", sr.baseURL, url.PathEscape(name), url.PathEscape(id))
	var r srDetailResponse
	if err := getJSON(ctx, sr.client, u, nil, &r); err != nil {
		return nil, err
	}
	comp := strings.TrimSpace(r.Company.Name)
	if comp == "" {
		comp = name
	}
	loc := joinLocation(r.Location.City, r.Location.Region, countryName(r.Location.Country))
	var parts []string
	for _, key := range []string{"jobDescription", "qualifications", "additionalInformation", "companyDescription"} {
		if sec, ok := r.JobAd.Sections[key]; ok && strings.TrimSpace(sec.Text) != "" {
			text := htmlToText(sec.Text)
			if sec.Title != "" {
				parts = append(parts, sec.Title+"\n"+text)
			} else {
				parts = append(parts, text)
			}
		}
	}
	pageURL := strings.TrimSpace(r.PostingURL)
	applyURL := strings.TrimSpace(r.ApplyURL)
	if pageURL == "" {
		pageURL = fmt.Sprintf("https://jobs.smartrecruiters.com/%s/%s", url.PathEscape(name), url.PathEscape(id))
	}
	if applyURL == "" {
		applyURL = pageURL
	}
	return &job.Job{
		Source:      "smartrecruiters",
		ExternalID:  strings.ToLower(name) + "/" + r.ID,
		Title:       r.Name,
		Company:     comp,
		Location:    loc,
		IsRemote:    r.Location.Remote,
		URL:         pageURL,
		ApplyURL:    applyURL,
		Publisher:   "SmartRecruiters",
		Description: strings.Join(parts, "\n\n"),
		PostedAt:    parseTime(r.ReleasedDate),
	}, nil
}

func joinLocation(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

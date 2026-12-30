package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

const (
	workdayPageSize = 20
	workdayMaxPages = 1
	workdayDelay    = 500 * time.Millisecond
)

var localeSegment = regexp.MustCompile(`^[a-z]{2}(?:-[A-Za-z]{2})?$`)

// Workday fetches jobs from public Workday CXS career portals (*.myworkdayjobs.com).
type Workday struct {
	client *http.Client
	boards []string
	match  func(*job.Job) bool
	scheme string
	delay  time.Duration
}

// NewWorkday creates a Workday source. When match is non-nil, summary postings
// are pre-filtered before fetching full job descriptions.
func NewWorkday(c *http.Client, boards []string, match func(*job.Job) bool) *Workday {
	return &Workday{client: c, boards: boards, match: match, scheme: "https", delay: workdayDelay}
}

func (w *Workday) Name() string { return "workday" }

// ParseWorkdayBoard validates and splits "<host>/<site>" (optionally prefixed
// by https:// and/or a locale segment like en-US) into host, tenant, and site.
func ParseWorkdayBoard(raw string) (host, tenant, site string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", errors.New("empty workday board")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", "", "", fmt.Errorf("invalid workday board %q: expected <host>/<site>", raw)
	}
	host = strings.ToLower(u.Host)
	if !strings.HasSuffix(host, ".myworkdayjobs.com") && !strings.HasSuffix(host, ".myworkdaysite.com") {
		return "", "", "", fmt.Errorf("invalid workday host %q: must end with .myworkdayjobs.com or .myworkdaysite.com", host)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) > 0 && localeSegment.MatchString(parts[0]) {
		parts = parts[1:]
	}
	if len(parts) == 0 || parts[0] == "" {
		return "", "", "", fmt.Errorf("invalid workday board %q: missing career site name", raw)
	}
	site = parts[0]
	tenant, _, _ = strings.Cut(host, ".")
	if tenant == "" {
		return "", "", "", fmt.Errorf("invalid workday host %q: missing tenant", host)
	}
	return host, tenant, site, nil
}

type workdayListResponse struct {
	Total       int `json:"total"`
	JobPostings []struct {
		Title         string   `json:"title"`
		ExternalPath  string   `json:"externalPath"`
		LocationsText string   `json:"locationsText"`
		RemoteType    string   `json:"remoteType"`
		BulletFields  []string `json:"bulletFields"`
	} `json:"jobPostings"`
}

type workdayDetailResponse struct {
	JobPostingInfo struct {
		Title               string   `json:"title"`
		JobDescription      string   `json:"jobDescription"`
		Location            string   `json:"location"`
		AdditionalLocations []string `json:"additionalLocations"`
		RemoteType          string   `json:"remoteType"`
		StartDate           string   `json:"startDate"`
		JobReqID            string   `json:"jobReqId"`
		ExternalURL         string   `json:"externalUrl"`
	} `json:"jobPostingInfo"`
}

func (w *Workday) Find(ctx context.Context, q Query) ([]*job.Job, error) {
	var jobs []*job.Job
	var errs []error
	searchTerms := q.Roles
	if len(searchTerms) == 0 {
		searchTerms = []string{""}
	}

	for _, raw := range w.boards {
		host, tenant, site, err := ParseWorkdayBoard(raw)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		found, err := w.findBoard(ctx, host, tenant, site, searchTerms)
		jobs = append(jobs, found...)
		if err != nil {
			errs = append(errs, fmt.Errorf("board %q: %w", raw, err))
			if ctx.Err() != nil {
				break
			}
		}
	}
	return jobs, errors.Join(errs...)
}

func (w *Workday) findBoard(ctx context.Context, host, tenant, site string, searchTerms []string) ([]*job.Job, error) {
	apiBase := fmt.Sprintf("%s://%s/wday/cxs/%s/%s", w.scheme, host, url.PathEscape(tenant), url.PathEscape(site))
	headers := http.Header{
		"Origin":  {fmt.Sprintf("%s://%s", w.scheme, host)},
		"Referer": {fmt.Sprintf("%s://%s/%s", w.scheme, host, site)},
	}
	seen := map[string]bool{}
	var jobs []*job.Job

	for _, term := range searchTerms {
		for page := 0; page < workdayMaxPages; page++ {
			if err := sleepCtx(ctx, w.delay); err != nil {
				return jobs, err
			}
			var res workdayListResponse
			body := map[string]any{
				"appliedFacets": map[string]any{},
				"limit":         workdayPageSize,
				"offset":        page * workdayPageSize,
				"searchText":    term,
			}
			if err := w.retryOn429(ctx, func() error {
				return postJSON(ctx, w.client, apiBase+"/jobs", headers, body, &res)
			}); err != nil {
				return jobs, err
			}
			for _, item := range res.JobPostings {
				if item.ExternalPath == "" || seen[item.ExternalPath] {
					continue
				}
				seen[item.ExternalPath] = true

				isRemote := strings.Contains(strings.ToLower(item.RemoteType+" "+item.LocationsText), "remote")
				summary := &job.Job{
					Source:   w.Name(),
					Title:    item.Title,
					Company:  tenant,
					Location: item.LocationsText,
					IsRemote: isRemote,
				}
				if w.match != nil && !w.match(summary) {
					continue
				}

				if err := sleepCtx(ctx, w.delay); err != nil {
					return jobs, err
				}
				detailURL := apiBase + item.ExternalPath
				if !strings.HasPrefix(item.ExternalPath, "/") {
					detailURL = apiBase + "/" + item.ExternalPath
				}
				var detail workdayDetailResponse
				if err := w.retryOn429(ctx, func() error {
					return getJSON(ctx, w.client, detailURL, headers, &detail)
				}); err != nil {
					if ctx.Err() != nil || hasStatus(err, 429) {
						return jobs, err
					}
					continue
				}
				jobs = append(jobs, w.toJob(host, tenant, site, item.ExternalPath, item.BulletFields, detail))
			}
			if len(res.JobPostings) < workdayPageSize || (page+1)*workdayPageSize >= res.Total {
				break
			}
		}
	}
	return jobs, nil
}

func (w *Workday) retryOn429(ctx context.Context, fn func() error) error {
	err := fn()
	if !hasStatus(err, http.StatusTooManyRequests) || ctx.Err() != nil {
		return err
	}
	if sleepErr := sleepCtx(ctx, 4*w.delay); sleepErr != nil {
		return sleepErr
	}
	return fn()
}

func (w *Workday) toJob(host, tenant, site, extPath string, bullets []string, detail workdayDetailResponse) *job.Job {
	info := detail.JobPostingInfo
	loc := strings.TrimSpace(info.Location)
	if len(info.AdditionalLocations) > 0 {
		parts := append([]string{}, loc)
		parts = append(parts, info.AdditionalLocations...)
		var nonEmpty []string
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				nonEmpty = append(nonEmpty, p)
			}
		}
		loc = strings.Join(nonEmpty, " / ")
	}
	fallbackURL := fmt.Sprintf("%s://%s/%s%s", w.scheme, host, site, extPath)
	link := strings.TrimSpace(info.ExternalURL)
	if link == "" {
		link = fallbackURL
	}
	reqID := strings.TrimSpace(info.JobReqID)
	if reqID == "" && len(bullets) > 0 {
		reqID = strings.TrimSpace(bullets[0])
	}
	if reqID == "" {
		reqID = extPath
	}
	isRemote := strings.Contains(strings.ToLower(info.RemoteType+" "+loc), "remote")
	var posted *time.Time
	if t, err := time.Parse("2006-01-02", strings.TrimSpace(info.StartDate)); err == nil {
		utc := t.UTC()
		posted = &utc
	} else {
		posted = parseTime(info.StartDate)
	}
	return &job.Job{
		Source:      w.Name(),
		ExternalID:  tenant + "/" + reqID,
		Title:       info.Title,
		Company:     tenant,
		Location:    loc,
		IsRemote:    isRemote,
		URL:         link,
		ApplyURL:    link,
		Publisher:   "Workday",
		Description: htmlToText(info.JobDescription),
		PostedAt:    posted,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

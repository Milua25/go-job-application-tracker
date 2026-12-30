package source

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
)

// board reads one company's public job board.
type board interface {
	list(ctx context.Context, name string) ([]*job.Job, error)
	get(ctx context.Context, name, id string) (*job.Job, error)
}

// Boards is a JobSource for a set of companies on one job board provider.
// Boards cannot be searched, so Find returns every posting.
type Boards struct {
	name      string
	companies []string
	board     board
}

func (b *Boards) Name() string { return b.name }

func (b *Boards) Find(ctx context.Context, _ Query) ([]*job.Job, error) {
	var jobs []*job.Job
	var errs []error
	for _, c := range b.companies {
		found, err := b.board.list(ctx, c)
		if err != nil {
			errs = append(errs, fmt.Errorf("board %q: %w", c, err))
			continue
		}
		jobs = append(jobs, found...)
	}
	return jobs, errors.Join(errs...)
}

func parseTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

// --- Greenhouse: https://docs.greenhouse.io/job-board.html ---

type greenhouse struct {
	client  *http.Client
	baseURL string
}

func newGreenhouse(c *http.Client) *greenhouse {
	return &greenhouse{client: c, baseURL: "https://boards-api.greenhouse.io/v1/boards"}
}

func NewGreenhouse(c *http.Client, companies []string) *Boards {
	return &Boards{name: "greenhouse", companies: companies, board: newGreenhouse(c)}
}

type greenhouseJob struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	Company        string `json:"company_name"`
	URL            string `json:"absolute_url"`
	Content        string `json:"content"`
	FirstPublished string `json:"first_published"`
	Location       struct {
		Name string `json:"name"`
	} `json:"location"`
}

func (g *greenhouse) toJob(name string, r greenhouseJob) *job.Job {
	company := r.Company
	if company == "" {
		company = name
	}
	return &job.Job{
		Source: "greenhouse", ExternalID: strings.ToLower(name) + "/" + strconv.FormatInt(r.ID, 10),
		Title: r.Title, Company: company, Location: r.Location.Name,
		// Greenhouse has no remote field; companies put it in the location.
		IsRemote: strings.Contains(strings.ToLower(r.Location.Name), "remote"),
		URL:      r.URL, ApplyURL: r.URL,
		// The content is HTML that has been escaped once more.
		Description: htmlToText(html.UnescapeString(r.Content)),
		PostedAt:    parseTime(r.FirstPublished),
	}
}

func (g *greenhouse) list(ctx context.Context, name string) ([]*job.Job, error) {
	var res struct {
		Jobs []greenhouseJob `json:"jobs"`
	}
	if err := getJSON(ctx, g.client, g.baseURL+"/"+url.PathEscape(name)+"/jobs?content=true", nil, &res); err != nil {
		return nil, err
	}
	jobs := make([]*job.Job, 0, len(res.Jobs))
	for _, r := range res.Jobs {
		jobs = append(jobs, g.toJob(name, r))
	}
	return jobs, nil
}

func (g *greenhouse) get(ctx context.Context, name, id string) (*job.Job, error) {
	var r greenhouseJob
	if err := getJSON(ctx, g.client, g.baseURL+"/"+url.PathEscape(name)+"/jobs/"+url.PathEscape(id), nil, &r); err != nil {
		return nil, err
	}
	return g.toJob(name, r), nil
}

// --- Lever: https://github.com/lever/postings-api ---

const leverPageSize = 100

type lever struct {
	client  *http.Client
	baseURL string
	source  string
}

func newLever(c *http.Client, eu bool) *lever {
	if eu {
		return &lever{client: c, baseURL: "https://api.eu.lever.co/v0/postings", source: "lever_eu"}
	}
	return &lever{client: c, baseURL: "https://api.lever.co/v0/postings", source: "lever"}
}

func NewLever(c *http.Client, companies []string, eu bool) *Boards {
	l := newLever(c, eu)
	return &Boards{name: l.source, companies: companies, board: l}
}

type leverJob struct {
	ID         string `json:"id"`
	Title      string `json:"text"`
	Categories struct {
		Location     string   `json:"location"`
		AllLocations []string `json:"allLocations"`
	} `json:"categories"`
	Description string `json:"descriptionPlain"`
	Lists       []struct {
		Text    string `json:"text"`
		Content string `json:"content"`
	} `json:"lists"`
	Additional    string `json:"additionalPlain"`
	HostedURL     string `json:"hostedUrl"`
	ApplyURL      string `json:"applyUrl"`
	WorkplaceType string `json:"workplaceType"`
	CreatedAt     int64  `json:"createdAt"`
}

func (l *lever) toJob(name string, r leverJob) *job.Job {
	loc := strings.Join(r.Categories.AllLocations, " / ")
	if loc == "" {
		loc = r.Categories.Location
	}
	// Requirements usually sit in the lists, outside the main description.
	parts := []string{r.Description}
	for _, x := range r.Lists {
		parts = append(parts, x.Text+"\n"+htmlToText(x.Content))
	}
	parts = append(parts, r.Additional)

	j := &job.Job{
		Source: l.source, ExternalID: strings.ToLower(name) + "/" + r.ID,
		Title: r.Title, Company: name, Location: loc,
		IsRemote: r.WorkplaceType == "remote", URL: r.HostedURL, ApplyURL: r.ApplyURL,
		Description: strings.Join(parts, "\n\n"),
	}
	if r.CreatedAt > 0 {
		t := time.UnixMilli(r.CreatedAt).UTC()
		j.PostedAt = &t
	}
	return j
}

func (l *lever) list(ctx context.Context, name string) ([]*job.Job, error) {
	var jobs []*job.Job
	for skip := 0; ; skip += leverPageSize {
		var page []leverJob
		u := fmt.Sprintf("%s/%s?mode=json&skip=%d&limit=%d", l.baseURL, url.PathEscape(name), skip, leverPageSize)
		if err := getJSON(ctx, l.client, u, nil, &page); err != nil {
			return nil, err
		}
		for _, r := range page {
			jobs = append(jobs, l.toJob(name, r))
		}
		if len(page) < leverPageSize {
			return jobs, nil
		}
	}
}

func (l *lever) get(ctx context.Context, name, id string) (*job.Job, error) {
	var r leverJob
	if err := getJSON(ctx, l.client, l.baseURL+"/"+url.PathEscape(name)+"/"+url.PathEscape(id)+"?mode=json", nil, &r); err != nil {
		return nil, err
	}
	return l.toJob(name, r), nil
}

// --- Ashby: https://developers.ashbyhq.com/docs/public-job-posting-api ---

type ashby struct {
	client  *http.Client
	baseURL string
}

func newAshby(c *http.Client) *ashby {
	return &ashby{client: c, baseURL: "https://api.ashbyhq.com/posting-api/job-board"}
}

func NewAshby(c *http.Client, companies []string) *Boards {
	return &Boards{name: "ashby", companies: companies, board: newAshby(c)}
}

type ashbyJob struct {
	Title     string `json:"title"`
	Location  string `json:"location"`
	Secondary []struct {
		Location string `json:"location"`
	} `json:"secondaryLocations"`
	Address struct {
		Postal struct {
			Region  string `json:"addressRegion"`
			Country string `json:"addressCountry"`
		} `json:"postalAddress"`
	} `json:"address"`
	IsListed      *bool  `json:"isListed"`
	WorkplaceType string `json:"workplaceType"`
	Description   string `json:"descriptionPlain"`
	PublishedAt   string `json:"publishedAt"`
	JobURL        string `json:"jobUrl"`
	ApplyURL      string `json:"applyUrl"`
}

func (a *ashby) list(ctx context.Context, name string) ([]*job.Job, error) {
	var res struct {
		Jobs []ashbyJob `json:"jobs"`
	}
	if err := getJSON(ctx, a.client, a.baseURL+"/"+url.PathEscape(name), nil, &res); err != nil {
		return nil, err
	}
	var jobs []*job.Job
	for _, r := range res.Jobs {
		// The docs do not list an ID field, so take it from the job URL.
		id := lastSegment(r.JobURL)
		if id == "" || (r.IsListed != nil && !*r.IsListed) {
			continue
		}
		loc := r.Location
		for _, part := range []string{r.Address.Postal.Region, r.Address.Postal.Country} {
			if part != "" && !strings.Contains(strings.ToLower(loc), strings.ToLower(part)) {
				loc += ", " + part
			}
		}
		for _, x := range r.Secondary {
			loc += " / " + x.Location
		}
		jobs = append(jobs, &job.Job{
			Source: "ashby", ExternalID: strings.ToLower(name) + "/" + id,
			Title: r.Title, Company: name, Location: loc,
			// isRemote is also true for hybrid jobs, so use workplaceType.
			IsRemote: r.WorkplaceType == "Remote", URL: r.JobURL, ApplyURL: r.ApplyURL,
			Description: r.Description, PostedAt: parseTime(r.PublishedAt),
		})
	}
	return jobs, nil
}

// get lists the whole board because Ashby documents no single-job endpoint.
func (a *ashby) get(ctx context.Context, name, id string) (*job.Job, error) {
	jobs, err := a.list(ctx, name)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if strings.EqualFold(lastSegment(j.URL), id) {
			return j, nil
		}
	}
	return nil, &statusError{code: http.StatusNotFound}
}

func lastSegment(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	return p[len(p)-1]
}

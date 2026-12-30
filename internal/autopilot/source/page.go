package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"golang.org/x/net/html"
)

const (
	robotsAgent = "autopilot-job-fetcher"
	maxPageSize = 10 << 20
	maxHops     = 5
)

// ErrManual means the page cannot or must not be read automatically, so the
// user has to supply the description.
var ErrManual = errors.New("cannot read this page automatically")

func manual(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrManual, fmt.Sprintf(format, args...))
}

// noAutomation lists sites that are never fetched.
var noAutomation = []string{"linkedin.com", "indeed.com", "indeed.ca", "glassdoor.com", "glassdoor.ca"}

func automationBanned(host string) bool {
	host = strings.ToLower(host)
	for _, d := range noAutomation {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// PageFetcher reads a single job posting from a URL the user supplies.
type PageFetcher struct {
	client                    *http.Client
	greenhouse, lever, leverE board
	ashby, smartrecruiters    board
}

func NewPageFetcher(c *http.Client) *PageFetcher {
	noRedirect := *c
	// Redirects are followed by hand so that every hop passes the same checks.
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &PageFetcher{
		client: &noRedirect, greenhouse: newGreenhouse(c),
		lever: newLever(c, false), leverE: newLever(c, true),
		ashby: newAshby(c), smartrecruiters: newSmartRecruiters(c),
	}
}

// NormalizeURL validates a job URL and strips fragments and tracking parameters.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("expected a web address starting with http:// or https://")
	}
	u.Host, u.Fragment = strings.ToLower(u.Host), ""
	q := u.Query()
	for k := range q {
		l := strings.ToLower(k)
		if strings.HasPrefix(l, "utm_") || l == "gclid" || l == "fbclid" || l == "gh_src" || l == "lever-source" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Fetch returns the job at a URL from NormalizeURL. It returns ErrManual when
// the site does not permit automated access or the page has no job data.
func (f *PageFetcher) Fetch(ctx context.Context, raw string) (*job.Job, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if automationBanned(u.Hostname()) {
		return nil, manual("%s does not permit automated access", u.Hostname())
	}
	if b, name, id := f.boardFor(u); b != nil {
		j, err := b.get(ctx, name, id)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, manual("the job board API said: %v", err)
		}
		return j, nil
	}

	body, final, err := f.page(ctx, u)
	if err != nil {
		return nil, err
	}
	j := parseJobPosting(body)
	if j == nil {
		return nil, manual("the page has no structured job data")
	}
	j.Source, j.ExternalID = "url", raw
	j.URL, j.ApplyURL, j.Publisher = raw, raw, final.Hostname()
	return j, nil
}

func (f *PageFetcher) boardFor(u *url.URL) (b board, name, id string) {
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch strings.ToLower(u.Hostname()) {
	case "boards.greenhouse.io", "job-boards.greenhouse.io":
		if len(p) >= 3 && p[1] == "jobs" {
			return f.greenhouse, p[0], p[2]
		}
	case "jobs.lever.co":
		if len(p) >= 2 {
			return f.lever, p[0], p[1]
		}
	case "jobs.eu.lever.co":
		if len(p) >= 2 {
			return f.leverE, p[0], p[1]
		}
	case "jobs.ashbyhq.com":
		if len(p) >= 2 {
			return f.ashby, p[0], p[1]
		}
	case "jobs.smartrecruiters.com":
		if len(p) >= 2 {
			return f.smartrecruiters, p[0], p[1]
		}
	}
	return nil, "", ""
}

func (f *PageFetcher) page(ctx context.Context, u *url.URL) ([]byte, *url.URL, error) {
	for range maxHops {
		if automationBanned(u.Hostname()) {
			return nil, nil, manual("the link leads to %s, which does not permit automated access", u.Hostname())
		}
		if err := f.checkRobots(ctx, u); err != nil {
			return nil, nil, err
		}
		resp, err := f.get(ctx, u.String())
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, manual("the page could not be loaded")
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPageSize))
		resp.Body.Close()

		switch {
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			next, err := u.Parse(resp.Header.Get("Location"))
			if err != nil || (next.Scheme != "http" && next.Scheme != "https") {
				return nil, nil, manual("the page redirects somewhere unreadable")
			}
			u = next
		case resp.StatusCode != http.StatusOK:
			return nil, nil, manual("the site answered HTTP %d", resp.StatusCode)
		case readErr != nil:
			return nil, nil, manual("the page could not be read")
		default:
			return body, u, nil
		}
	}
	return nil, nil, manual("the page redirects too many times")
}

func (f *PageFetcher) checkRobots(ctx context.Context, u *url.URL) error {
	robots := url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/robots.txt"}
	target := robots.String()
	for range maxHops {
		resp, err := f.get(ctx, target)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return manual("the site's robots.txt could not be checked")
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		resp.Body.Close()
		switch {
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			next, err := url.Parse(target)
			if err == nil {
				next, err = next.Parse(resp.Header.Get("Location"))
			}
			if err != nil {
				return manual("the site's robots.txt could not be checked")
			}
			target = next.String()
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			return nil // No robots.txt means no restrictions.
		case resp.StatusCode != http.StatusOK || readErr != nil:
			return manual("the site's robots.txt could not be checked")
		default:
			path := u.EscapedPath()
			if path == "" {
				path = "/"
			}
			if u.RawQuery != "" {
				path += "?" + u.RawQuery
			}
			if !robotsAllowed(string(body), robotsAgent, path) {
				return manual("%s does not permit automated access to this page", u.Hostname())
			}
			return nil
		}
	}
	return manual("the site's robots.txt could not be checked")
}

func (f *PageFetcher) get(ctx context.Context, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	return f.client.Do(req)
}

// parseJobPosting reads the schema.org JobPosting that most career sites embed
// for search engines. It returns nil if there is none.
func parseJobPosting(page []byte) *job.Job {
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil
	}
	for n := range root.Descendants() {
		if n.Type != html.ElementNode || n.Data != "script" || n.FirstChild == nil {
			continue
		}
		for _, a := range n.Attr {
			if a.Key == "type" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.Val)), "application/ld+json") {
				var v any
				if json.Unmarshal([]byte(n.FirstChild.Data), &v) == nil {
					if p := findPosting(v); p != nil {
						return postingToJob(p)
					}
				}
			}
		}
	}
	return nil
}

func findPosting(v any) map[string]any {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			if p := findPosting(x); p != nil {
				return p
			}
		}
	case map[string]any:
		for _, t := range list(v["@type"]) {
			if t == "JobPosting" {
				return v
			}
		}
		return findPosting(v["@graph"])
	}
	return nil
}

func postingToJob(p map[string]any) *job.Job {
	title := str(p["title"])
	if title == "" {
		return nil
	}
	company := str(p["hiringOrganization"])
	if org, ok := p["hiringOrganization"].(map[string]any); ok {
		company = str(org["name"])
	}
	var locs []string
	for _, l := range list(p["jobLocation"]) {
		m, _ := l.(map[string]any)
		addr, ok := m["address"].(map[string]any)
		if !ok {
			if s := str(m["address"]); s != "" {
				locs = append(locs, s)
			}
			continue
		}
		var parts []string
		for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
			s := str(addr[k])
			if c, ok := addr[k].(map[string]any); ok {
				s = str(c["name"])
			}
			if k == "addressCountry" {
				s = countryName(s)
			}
			if s != "" {
				parts = append(parts, s)
			}
		}
		locs = append(locs, strings.Join(parts, ", "))
	}
	return &job.Job{
		Title: html.UnescapeString(title), Company: html.UnescapeString(company),
		Location: strings.Join(locs, " / "), IsRemote: str(p["jobLocationType"]) == "TELECOMMUTE",
		Description: htmlToText(unescapeMarkup(str(p["description"]))),
		PostedAt:    parseTime(str(p["datePosted"])),
	}
}

// unescapeMarkup handles sites that escape the description's HTML.
func unescapeMarkup(s string) string {
	if !strings.Contains(s, "<") && strings.Contains(s, "&lt;") {
		return html.UnescapeString(s)
	}
	return s
}

func str(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func list(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	default:
		return []any{v}
	}
}

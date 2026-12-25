// Package browser opens application pages in a visible Chrome window and fills
// in contact details. It has no code that clicks, presses keys or submits.
package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/chromedp/chromedp"
)

const (
	loadTimeout = 45 * time.Second
	formTimeout = 12 * time.Second
	// settle gives the page time to finish its own start-up, which can clear
	// fields that were filled too early.
	settle = time.Second
)

//go:embed fill.js
var fillJS string

// form describes the contact fields of one applicant tracking system. Fields
// not listed here are never touched.
type form struct {
	ready  string            // selector that shows the form has loaded
	fields map[string]string // field name to selector
	resume string            // selector of the resume upload
}

var (
	greenhouse = form{
		ready: "#email",
		fields: map[string]string{
			"first name": "#first_name", "last name": "#last_name", "email": "#email", "phone": "#phone",
		},
		resume: "#resume",
	}
	lever = form{
		ready: `input[name="email"]`,
		fields: map[string]string{
			"full name": `input[name="name"]`, "email": `input[name="email"]`, "phone": `input[name="phone"]`,
			"LinkedIn": `input[name="urls[LinkedIn]"]`,
			"GitHub":   `input[name="urls[GitHub]"], input[name="urls[Github]"]`,
			"website":  `input[name="urls[Portfolio]"], input[name="urls[Other Website]"], input[name="urls[Other]"]`,
		},
		resume: "#resume-upload-input",
	}
	ashby = form{
		ready:  "#_systemfield_email",
		fields: map[string]string{"full name": "#_systemfield_name", "email": "#_systemfield_email"},
		resume: "#_systemfield_resume",
	}
	forms = map[string]form{
		"boards.greenhouse.io": greenhouse, "job-boards.greenhouse.io": greenhouse,
		"boards.eu.greenhouse.io": greenhouse, "job-boards.eu.greenhouse.io": greenhouse,
		"jobs.lever.co": lever, "jobs.eu.lever.co": lever,
		"jobs.ashbyhq.com": ashby,
	}
)

// Result says what Fill did.
type Result struct {
	Supported bool
	CanAttach bool
	Filled    []string
}

// Page is one Chrome window with its own temporary profile, which is deleted
// when the window closes.
type Page struct {
	ctx     context.Context
	cancel  context.CancelFunc
	formFor func(host string) (form, bool)
}

// Open shows the application page for a job link.
func Open(ctx context.Context, link string) (*Page, error) {
	target, err := applicationURL(link)
	if err != nil {
		return nil, err
	}
	return open(ctx, target, chromedp.WithVisibleWindow())
}

func open(ctx context.Context, target string, opts ...chromedp.ContextOption) (*Page, error) {
	tab, cancel := chromedp.NewContext(ctx, opts...)
	p := &Page{ctx: tab, cancel: cancel, formFor: func(host string) (form, bool) {
		f, ok := forms[host]
		return f, ok
	}}
	// Start the browser without a timeout: it must outlive this function.
	if err := chromedp.Do(tab); err != nil {
		cancel()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("Google Chrome is not installed")
		}
		return nil, fmt.Errorf("start Chrome: %w", err)
	}
	load, done := context.WithTimeout(tab, loadTimeout)
	defer done()
	// A slow page is still open and usable, so only other errors count.
	if err := chromedp.Do(load, chromedp.Navigate(target)); err != nil && load.Err() == nil {
		cancel()
		return nil, fmt.Errorf("open the page: %w", err)
	}
	return p, nil
}

// Close closes the window and deletes its profile.
func (p *Page) Close() { p.cancel() }

// applicationURL checks a link from a job posting and, for Lever and Ashby,
// points it at the form instead of the description.
func applicationURL(link string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("the job has no usable web link")
	}
	suffix := map[string]string{
		"jobs.lever.co": "apply", "jobs.eu.lever.co": "apply", "jobs.ashbyhq.com": "application",
	}[strings.ToLower(u.Host)]
	if suffix != "" && len(strings.Split(strings.Trim(u.Path, "/"), "/")) == 2 {
		u = u.JoinPath(suffix)
	}
	return u.String(), nil
}

// currentForm looks at where the browser is now, not at the original link, so
// details never go to a site that a link redirected to.
func (p *Page) currentForm(ctx context.Context) (form, bool, error) {
	loc, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.location.href`))
	if err != nil {
		return form{}, false, err
	}
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "https" {
		return form{}, false, nil
	}
	f, ok := p.formFor(u.Host)
	return f, ok, nil
}

func (p *Page) Fill(_ context.Context, c resume.Contact) (Result, error) {
	ctx, cancel := context.WithTimeout(p.ctx, 2*formTimeout)
	defer cancel()
	f, ok, err := p.currentForm(ctx)
	if err != nil || !ok {
		return Result{}, err
	}
	if found, err := waitFor(ctx, f.ready); err != nil || !found {
		return Result{}, err
	}

	values := map[string]string{
		"full name": c.FullName, "first name": c.FirstName, "last name": c.LastName, "email": c.Email,
		"phone": c.Phone, "LinkedIn": c.LinkedIn, "GitHub": c.GitHub, "website": c.Website,
	}
	for k, v := range values {
		values[k] = strings.Join(strings.Fields(v), " ")
	}
	args, err := json.Marshal(map[string]any{"values": values, "selectors": f.fields})
	if err != nil {
		return Result{}, err
	}
	script := fmt.Sprintf("(%s)(%s)", strings.TrimSpace(fillJS), args)
	res := Result{Supported: true}
	// The second pass refills what the page cleared and reports what stayed.
	for range 2 {
		if res.Filled, err = chromedp.Run(ctx, chromedp.Evaluate[[]string](script)); err != nil {
			return res, err
		}
		if err := chromedp.Do(ctx, chromedp.Sleep(settle)); err != nil {
			return res, err
		}
	}
	res.CanAttach, err = exists(ctx, f.resume)
	return res, err
}

// AttachResume puts the file into the form's resume field.
func (p *Page) AttachResume(_ context.Context, path string) error {
	ctx, cancel := context.WithTimeout(p.ctx, formTimeout)
	defer cancel()
	f, ok, err := p.currentForm(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the browser is no longer on the application page")
	}
	return chromedp.Do(ctx, chromedp.SetUploadFiles(chromedp.CSS(f.resume), []string{path}))
}

func exists(ctx context.Context, selector string) (bool, error) {
	q, err := json.Marshal(selector)
	if err != nil {
		return false, err
	}
	return chromedp.Run(ctx, chromedp.Evaluate[bool](fmt.Sprintf("document.querySelector(%s) !== null", q)))
}

func waitFor(ctx context.Context, selector string) (bool, error) {
	for deadline := time.Now().Add(formTimeout); time.Now().Before(deadline); {
		if ok, err := exists(ctx, selector); ok || err != nil {
			return ok, err
		}
		if err := chromedp.Do(ctx, chromedp.Sleep(300*time.Millisecond)); err != nil {
			return false, err
		}
	}
	return false, nil
}

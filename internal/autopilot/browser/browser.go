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
	"runtime"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/chromedp/cdproto/target"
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

//go:embed questions.js
var questionsJS string

//go:embed fill_answers.js
var fillAnswersJS string

// Question describes one unanswered custom text field on an application form.
type Question struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Multiline   bool   `json:"multiline"`
	MaxLength   int    `json:"max_length,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// form describes the contact fields of one applicant tracking system. Fields
// not listed here are never touched.
type form struct {
	ready  string            // selector that shows the form has loaded
	fields map[string]string // field name to selector
	resume []string          // priority-ordered selectors for the resume upload
}

var (
	greenhouse = form{
		ready: "#email",
		fields: map[string]string{
			"first name": "#first_name",
			"last name":  "#last_name",
			"email":      "#email",
			"phone":      "#phone",
			"location":   "#candidate-location, #job_application_location",
		},
		resume: []string{`input[type="file"]#resume`, `#resume input[type="file"]`},
	}
	lever = form{
		ready: `input[name="email"]`,
		fields: map[string]string{
			"full name":       `input[name="name"]`,
			"email":           `input[name="email"]`,
			"phone":           `input[name="phone"]`,
			"location":        `input[name="location"]`,
			"current company": `input[name="org"]`,
			"LinkedIn":        `input[name="urls[LinkedIn]"]`,
			"GitHub":          `input[name="urls[GitHub]"], input[name="urls[Github]"]`,
			"website":         `input[name="urls[Portfolio]"], input[name="urls[Other Website]"], input[name="urls[Other]"]`,
		},
		resume: []string{`#resume-upload-input`},
	}
	ashby = form{
		ready: "#_systemfield_email",
		fields: map[string]string{
			"full name": "#_systemfield_name",
			"email":     "#_systemfield_email",
			"phone":     "#_systemfield_phone",
			"location":  "#_systemfield_location",
		},
		resume: []string{`#_systemfield_resume`, `input[type="file"][name="_systemfield_resume"]`},
	}
	recruitee = form{
		ready: `input[name="candidate[email]"], input[data-testid="candidate-email"], input[name="email"], input[type="email"], input[name="candidate[cv]"], input[type="file"]`,
		fields: map[string]string{
			"first name":      `input[name="candidate[first_name]"], input[name="first_name"], input[name="firstName"], input[autocomplete="given-name"]`,
			"last name":       `input[name="candidate[last_name]"], input[name="last_name"], input[name="lastName"], input[autocomplete="family-name"]`,
			"full name":       `input[name="candidate[name]"], input[data-testid="candidate-name"], input[name="name"], input[autocomplete="name"]`,
			"email":           `input[name="candidate[email]"], input[data-testid="candidate-email"], input[name="email"], input[type="email"], input[autocomplete="email"]`,
			"phone":           `input[name="candidate[phone]"], input[data-testid="candidate-phone"], input[name="phone"], input[type="tel"], input[autocomplete="tel"]`,
			"location":        `input[name="candidate[location]"], input[name="location"], input[name="city"], input[autocomplete="address-level2"]`,
			"current company": `input[name="candidate[company]"], input[name="company"], input[autocomplete="organization"]`,
			"LinkedIn":        `input[name="candidate[links][linkedin]"], input[name*="linkedin" i]`,
			"GitHub":          `input[name="candidate[links][github]"], input[name*="github" i]`,
			"website":         `input[name="candidate[links][website]"], input[name="candidate[links][portfolio]"]`,
		},
		resume: []string{
			`input[type="file"][name="candidate[cv]"]`,
			`input[type="file"][name*="cv" i]`,
			`input[type="file"][name*="resume" i]`,
			`input[type="file"][accept*="pdf" i]`,
			`input[type="file"]:not([accept*="image" i]):not([name*="photo" i]):not([name*="avatar" i])`,
			`input[type="file"]`,
		},
	}
	genericATS = form{
		ready: `input[type="email"], input[autocomplete="email"], input[name*="email" i], input[type="file"]`,
		fields: map[string]string{
			"first name":      `input[name="candidate[first_name]"], input[id="candidate_first_name"], input[name="first-name"], input[autocomplete="given-name"], input[name="firstName"], input[name="first_name"], input[data-automation-id*="legalNameSection_firstName"]`,
			"last name":       `input[name="candidate[last_name]"], input[id="candidate_last_name"], input[name="last-name"], input[autocomplete="family-name"], input[name="lastName"], input[name="last_name"], input[data-automation-id*="legalNameSection_lastName"]`,
			"full name":       `input[name="candidate[name]"], input[id="candidate_name"], input[name="full-name"], input[autocomplete="name"], input[name="fullName"], input[name="full_name"], input[name="name"]`,
			"email":           `input[name="candidate[email]"], input[id="candidate_email"], input[type="email"], input[autocomplete="email"], input[name="email"]`,
			"phone":           `input[name="candidate[phone]"], input[id="candidate_phone"], input[type="tel"], input[autocomplete="tel"], input[name="phone"], input[name="phoneNumber"]`,
			"location":        `input[name="candidate[location]"], input[autocomplete="address-level2"], input[name="location"], input[name="city"], input[id*="location" i], input[name*="location" i]`,
			"current company": `input[name="candidate[company]"], input[autocomplete="organization"], input[name="company"], input[name="org"]`,
			"LinkedIn":        `input[name*="linkedin" i], input[id*="linkedin" i]`,
			"GitHub":          `input[name*="github" i], input[id*="github" i]`,
			"website":         `input[name*="website" i], input[name*="portfolio" i]`,
		},
		resume: []string{
			`input[type="file"][name="candidate[cv]"]`,
			`input[type="file"][name*="resume" i]`,
			`input[type="file"][id*="resume" i]`,
			`input[type="file"][name*="cv" i]`,
			`input[type="file"][data-automation-id="file-upload-input-ref"]`,
			`input[type="file"][accept*="pdf" i]`,
			`input[type="file"]:not([accept*="image" i]):not([name*="photo" i]):not([name*="avatar" i])`,
			`input[type="file"]`,
		},
	}
	forms = map[string]form{
		"boards.greenhouse.io":        greenhouse,
		"job-boards.greenhouse.io":    greenhouse,
		"boards.eu.greenhouse.io":     greenhouse,
		"job-boards.eu.greenhouse.io": greenhouse,
		"jobs.lever.co":               lever,
		"jobs.eu.lever.co":            lever,
		"jobs.ashbyhq.com":            ashby,
		"apply.workable.com":          genericATS,
		"jobs.smartrecruiters.com":    genericATS,
		"ats.rippling.com":            genericATS,
	}
	formSuffixes = []string{
		".myworkdayjobs.com",
		".myworkdaysite.com",
		".bamboohr.com",
		".applytojob.com",
		".breezy.hr",
		".icims.com",
		".pinpointhq.com",
		".teamtailor.com",
		".jazz.co",
		".jobvite.com",
		".dayforcehcm.com",
		".successfactors.com",
		".successfactors.eu",
		".taleo.net",
	}
)

func defaultFormFor(host string) (form, bool) {
	host = strings.ToLower(host)
	if f, ok := forms[host]; ok {
		return f, true
	}
	if strings.HasSuffix(host, ".recruitee.com") {
		return recruitee, true
	}
	for _, sfx := range formSuffixes {
		if strings.HasSuffix(host, sfx) {
			return genericATS, true
		}
	}
	return form{}, false
}

// Result says what Fill did.
type Result struct {
	Supported bool
	CanAttach bool
	Filled    []string
}

// Page is one application tab (or standalone Chrome window when opened via Open).
type Page struct {
	ctx              context.Context
	cancel           context.CancelFunc
	formFor          func(host string) (form, bool)
	allowGenericHost string

	browserCtx  context.Context
	tabID       target.ID
	keeperID    target.ID
	preExisting map[target.ID]bool
}

// Open shows the application page for a job link.
func Open(ctx context.Context, link string) (*Page, error) {
	target, err := applicationURL(link)
	if err != nil {
		return nil, err
	}
	return open(ctx, target, chromedp.WithVisibleWindow())
}

// OpenSystem opens the application page in the user's default browser without
// DevTools automation or a temporary profile.
func OpenSystem(ctx context.Context, link string) error {
	target, err := applicationURL(link)
	if err != nil {
		return err
	}
	name, args, err := systemOpenCommand(runtime.GOOS, target)
	if err != nil {
		return err
	}
	return exec.CommandContext(ctx, name, args...).Run()
}

func systemOpenCommand(goos, target string) (string, []string, error) {
	switch goos {
	case "darwin":
		return "open", []string{target}, nil
	case "linux":
		return "xdg-open", []string{target}, nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", target}, nil
	default:
		return "", nil, fmt.Errorf("opening the default browser is not supported on %s", goos)
	}
}

func open(ctx context.Context, target string, opts ...chromedp.ContextOption) (*Page, error) {
	tab, cancel := chromedp.NewContext(ctx, opts...)
	p := &Page{ctx: tab, cancel: cancel, formFor: defaultFormFor}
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

// Close closes this job's tab and any child tabs it spawned (or the whole
// window when opened standalone via Open).
func (p *Page) Close() {
	if p.browserCtx != nil {
		closeCtx, done := context.WithTimeout(p.browserCtx, 3*time.Second)
		if infos, err := chromedp.Targets(closeCtx); err == nil {
			for _, info := range infos {
				if info.Type != "page" || info.TargetID == p.keeperID || info.TargetID == p.tabID || p.preExisting[info.TargetID] {
					continue
				}
				_, _ = chromedp.Call(closeCtx, target.CloseTarget, target.CloseTargetParams{TargetID: info.TargetID})
			}
		}
		done()
	}
	p.cancel()
}

// latestTabContext returns a context attached to the most recently opened
// non-blank tab spawned for this job, falling back to the original job tab.
func (p *Page) latestTabContext() (context.Context, func(), error) {
	if p.browserCtx == nil {
		return p.ctx, noop, nil
	}
	lookupCtx, cancel := context.WithTimeout(p.browserCtx, formTimeout)
	defer cancel()
	infos, err := chromedp.Targets(lookupCtx)
	if err != nil {
		return p.ctx, noop, nil
	}
	var (
		hasMain     bool
		newestChild target.ID
		anyChild    target.ID
	)
	for _, info := range infos {
		if info.Type != "page" || info.TargetID == p.keeperID || p.preExisting[info.TargetID] {
			continue
		}
		if info.TargetID == p.tabID {
			hasMain = true
			continue
		}
		anyChild = info.TargetID
		if u, err := url.Parse(info.URL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			newestChild = info.TargetID
		}
	}
	chosen := newestChild
	if chosen == "" && !hasMain {
		chosen = anyChild
	}
	if chosen == "" || chosen == p.tabID {
		return p.ctx, noop, nil
	}
	childCtx, detach := chromedp.NewContext(p.browserCtx, chromedp.WithTargetID(chosen), chromedp.WithDetachOnCancel())
	if err := chromedp.Do(childCtx); err != nil {
		detach()
		return p.ctx, noop, nil
	}
	return childCtx, detach, nil
}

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
	if strings.HasSuffix(strings.ToLower(u.Host), ".recruitee.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "o" && parts[1] != "" {
			u = u.JoinPath("c", "new")
		}
	}
	if strings.HasSuffix(strings.ToLower(u.Host), ".teamtailor.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "jobs" && parts[1] != "" {
			u = u.JoinPath("applications", "new")
		}
	}
	return u.String(), nil
}

// embedHintSelector matches DOM markers left by official Greenhouse, Lever and
// Ashby embeds so async iframes are waited for while unsupported sites fail fast.
const embedHintSelector = `iframe[src*="greenhouse.io"], iframe[src*="lever.co"], iframe[src*="ashbyhq.com"], #grnhse_app, #grnhse_iframe, script[src*="greenhouse.io"], script[src*="ashbyhq.com"]`

const (
	recruiteeDOMSelector = `script[src*="recruitee"], link[href*="recruitee"], meta[content*="recruitee" i], input[name="candidate[email]"], input[name="candidate[name]"], input[name="candidate[cv]"], [data-testid="candidate-name"], [data-testid="candidate-email"]`
	customATSDOMSelector = `script[src*="teamtailor"], link[href*="teamtailor"], meta[content*="teamtailor" i], script[src*="pinpointhq"], link[href*="pinpointhq"], script[src*="workable.com"], link[href*="workable.com"], script[src*="applytojob.com"], script[src*="resumatorapi.com"], script[src*="breezy.hr"], script[src*="bamboohr.com"], script[src*="smartrecruiters.com"], script[src*="rippling.com"]`
)

func isRecruiteeURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	if strings.HasSuffix(strings.ToLower(u.Host), ".recruitee.com") {
		return true
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 4 && parts[0] == "o" && parts[1] != "" && parts[2] == "c" && parts[3] == "new" {
		return true
	}
	if len(parts) == 6 && parts[0] == "l" && parts[1] != "" && parts[2] == "o" && parts[3] != "" && parts[4] == "c" && parts[5] == "new" {
		return true
	}
	return false
}

func isTeamtailorApplicationURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 4 && parts[0] == "jobs" && parts[1] != "" && parts[2] == "applications" && parts[3] == "new" {
		return true
	}
	if len(parts) == 5 && parts[0] != "" && parts[1] == "jobs" && parts[2] != "" && parts[3] == "applications" && parts[4] == "new" {
		return true
	}
	return false
}

func (p *Page) detectCustomDomainATS(ctx context.Context, u *url.URL) (form, bool, error) {
	if isRecruiteeURL(u) {
		return recruitee, true, nil
	}
	if isTeamtailorApplicationURL(u) {
		return genericATS, true, nil
	}
	if ok, err := exists(ctx, recruiteeDOMSelector); err != nil {
		return form{}, false, err
	} else if ok {
		return recruitee, true, nil
	}
	if ok, err := exists(ctx, customATSDOMSelector); err != nil {
		return form{}, false, err
	} else if ok {
		return genericATS, true, nil
	}
	return form{}, false, nil
}

func noop() {}

func urlHasEmbedHint(u *url.URL) bool {
	if u == nil {
		return false
	}
	q := u.Query()
	return q.Has("gh_jid") || q.Has("ashby_jid")
}

func (p *Page) hasEmbedHint(ctx context.Context, u *url.URL) bool {
	if urlHasEmbedHint(u) {
		return true
	}
	ok, err := exists(ctx, embedHintSelector)
	return err == nil && ok
}

// resolveForm looks at where the browser is now, not at the original link, so
// details never go to a site that a link redirected to. It also detects
// cross-origin Greenhouse, Lever and Ashby iframes embedded on company pages
// while keeping Chrome site isolation enabled.
//
// baseCtx must be a long-lived tab context; resolveForm derives its own short
// lookup timeouts internally and parents any iframe contexts to baseCtx.
func (p *Page) resolveForm(baseCtx context.Context) (context.Context, func(), form, bool, error) {
	lookupCtx, cancel := context.WithTimeout(baseCtx, formTimeout)
	defer cancel()
	loc, err := chromedp.Run(lookupCtx, chromedp.Evaluate[string](`window.location.href`))
	if err != nil {
		return nil, noop, form{}, false, err
	}
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "https" {
		return nil, noop, form{}, false, nil
	}
	if f, ok := p.formFor(strings.ToLower(u.Host)); ok {
		return baseCtx, noop, f, true, nil
	}
	if targetCtx, detach, f, ok, err := p.findIframeForm(lookupCtx, baseCtx); ok || err != nil {
		return targetCtx, detach, f, ok, err
	}
	if f, ok, err := p.detectCustomDomainATS(lookupCtx, u); ok || err != nil {
		return baseCtx, noop, f, ok, err
	}
	if !p.hasEmbedHint(lookupCtx, u) {
		return nil, noop, form{}, false, nil
	}
	for deadline := time.Now().Add(formTimeout); time.Now().Before(deadline); {
		if err := chromedp.Do(lookupCtx, chromedp.Sleep(300*time.Millisecond)); err != nil {
			return nil, noop, form{}, false, err
		}
		if targetCtx, detach, f, ok, err := p.findIframeForm(lookupCtx, baseCtx); ok || err != nil {
			return targetCtx, detach, f, ok, err
		}
	}
	return nil, noop, form{}, false, nil
}

func (p *Page) findIframeForm(lookupCtx, baseCtx context.Context) (context.Context, func(), form, bool, error) {
	infos, err := chromedp.Targets(lookupCtx)
	if err != nil {
		return nil, noop, form{}, false, err
	}
	for _, info := range infos {
		if info.Type != "iframe" {
			continue
		}
		iu, err := url.Parse(info.URL)
		if err != nil || iu.Scheme != "https" {
			continue
		}
		f, ok := p.formFor(strings.ToLower(iu.Host))
		if !ok {
			continue
		}
		frameCtx, detach := chromedp.NewContext(baseCtx, chromedp.WithTargetID(info.TargetID), chromedp.WithDetachOnCancel())
		if err := chromedp.Do(frameCtx); err != nil {
			detach()
			return nil, noop, form{}, false, err
		}
		return frameCtx, detach, f, true, nil
	}
	return nil, noop, form{}, false, nil
}

func (p *Page) Fill(_ context.Context, c resume.Contact) (Result, error) {
	baseCtx, detachTab, err := p.latestTabContext()
	if err != nil {
		return Result{}, err
	}
	defer detachTab()
	targetCtx, detach, f, ok, err := p.resolveForm(baseCtx)
	defer detach()
	if err != nil || !ok {
		return Result{}, err
	}
	return p.fillForm(targetCtx, f, c)
}

// FillCurrent fills whichever form is currently visible in the active tab
// (including the newest tab spawned by clicking "Apply"), allowing the user to
// navigate past "Apply Now" / login steps on multi-step portals and trigger
// filling on demand.
func (p *Page) FillCurrent(_ context.Context, c resume.Contact) (Result, error) {
	baseCtx, detachTab, err := p.latestTabContext()
	if err != nil {
		return Result{}, err
	}
	defer detachTab()
	targetCtx, detach, f, ok, err := p.resolveForm(baseCtx)
	defer detach()
	if err != nil {
		return Result{}, err
	}
	if ok {
		return p.fillForm(targetCtx, f, c)
	}
	locCtx, cancelLoc := context.WithTimeout(baseCtx, formTimeout)
	defer cancelLoc()
	loc, err := chromedp.Run(locCtx, chromedp.Evaluate[string](`window.location.href`))
	if err != nil {
		return Result{}, err
	}
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return Result{}, nil
	}
	p.allowGenericHost = strings.ToLower(u.Host)
	return p.fillForm(baseCtx, genericATS, c)
}

func (p *Page) resolveActiveTarget() (context.Context, func(), bool, error) {
	baseCtx, detachTab, err := p.latestTabContext()
	if err != nil {
		return nil, noop, false, err
	}
	targetCtx, detach, _, ok, err := p.resolveForm(baseCtx)
	if err != nil {
		detach()
		detachTab()
		return nil, noop, false, err
	}
	if ok {
		return targetCtx, func() { detach(); detachTab() }, true, nil
	}
	detach()
	locCtx, cancelLoc := context.WithTimeout(baseCtx, formTimeout)
	loc, err := chromedp.Run(locCtx, chromedp.Evaluate[string](`window.location.href`))
	cancelLoc()
	if err != nil {
		detachTab()
		return nil, noop, false, err
	}
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		detachTab()
		return nil, noop, false, nil
	}
	return baseCtx, detachTab, true, nil
}

// ExtractQuestions scans the active application form (including supported
// cross-origin iframes) for visible, empty custom text questions.
func (p *Page) ExtractQuestions(_ context.Context) ([]Question, error) {
	targetCtx, detach, ok, err := p.resolveActiveTarget()
	defer detach()
	if err != nil || !ok {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(targetCtx, formTimeout)
	defer cancel()
	script := fmt.Sprintf("(%s)()", strings.TrimSpace(questionsJS))
	return chromedp.Run(ctx, chromedp.Evaluate[[]Question](script))
}

// FillAnswers enters drafted answers into elements previously tagged by
// ExtractQuestions. It never overwrites non-empty fields or submits the form.
func (p *Page) FillAnswers(_ context.Context, answers map[string]string) ([]string, error) {
	if len(answers) == 0 {
		return nil, nil
	}
	targetCtx, detach, ok, err := p.resolveActiveTarget()
	defer detach()
	if err != nil || !ok {
		return nil, err
	}
	args, err := json.Marshal(map[string]any{"answers": answers})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(targetCtx, formTimeout)
	defer cancel()
	script := fmt.Sprintf("(%s)(%s)", strings.TrimSpace(fillAnswersJS), args)
	return chromedp.Run(ctx, chromedp.Evaluate[[]string](script))
}

func buildFillPayload(selectors map[string]string, c resume.Contact) map[string]any {
	values := map[string]string{
		"full name":           c.FullName,
		"first name":          c.FirstName,
		"last name":           c.LastName,
		"email":               c.Email,
		"phone":               c.Phone,
		"location":            c.Location,
		"current company":     c.CurrentCompany,
		"current title":       c.CurrentTitle,
		"years of experience": c.YearsExperience,
		"notice period":       c.NoticePeriod,
		"referral source":     c.ReferralSource,
		"salary expectation":  c.SalaryExpectation,
		"LinkedIn":            c.LinkedIn,
		"GitHub":              c.GitHub,
		"website":             c.Website,
	}
	for k, v := range values {
		values[k] = strings.Join(strings.Fields(v), " ")
	}
	yesNo := map[string]string{}
	if v := strings.ToLower(strings.TrimSpace(c.WorkAuthCanada)); v != "" {
		yesNo["workAuthCanada"] = v
	}
	if v := strings.ToLower(strings.TrimSpace(c.WorkAuthUS)); v != "" {
		yesNo["workAuthUS"] = v
	}
	if v := strings.ToLower(strings.TrimSpace(c.RequiresSponsorship)); v != "" {
		yesNo["requiresSponsorship"] = v
	}
	if v := strings.ToLower(strings.TrimSpace(c.WillingToRelocate)); v != "" {
		yesNo["willingToRelocate"] = v
	}
	switch strings.ToLower(strings.TrimSpace(c.Country)) {
	case "canada":
		if v := yesNo["workAuthCanada"]; v != "" {
			yesNo["workAuthResidence"] = v
		}
	case "united states", "us", "usa":
		if v := yesNo["workAuthUS"]; v != "" {
			yesNo["workAuthResidence"] = v
		}
	}
	return map[string]any{
		"values":    values,
		"selectors": selectors,
		"yesNo":     yesNo,
		"country":   strings.Join(strings.Fields(c.Country), " "),
		"eeoOptOut": c.EEOOptOut,
	}
}

func (p *Page) fillForm(targetCtx context.Context, f form, c resume.Contact) (Result, error) {
	ctx, cancel := context.WithTimeout(targetCtx, 2*formTimeout)
	defer cancel()
	if found, err := waitFor(ctx, f.ready); err != nil || !found {
		return Result{}, err
	}

	args, err := json.Marshal(buildFillPayload(f.fields, c))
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
	sel, err := findResumeSelector(ctx, f.resume)
	if err != nil {
		return res, err
	}
	res.CanAttach = sel != ""
	return res, nil
}

// AttachResume puts the file into the form's resume field.
func (p *Page) AttachResume(_ context.Context, path string) error {
	baseCtx, detachTab, err := p.latestTabContext()
	if err != nil {
		return err
	}
	defer detachTab()
	targetCtx, detach, f, ok, err := p.resolveForm(baseCtx)
	defer detach()
	if err != nil {
		return err
	}
	if !ok && p.allowGenericHost != "" {
		locCtx, cancelLoc := context.WithTimeout(baseCtx, formTimeout)
		loc, err := chromedp.Run(locCtx, chromedp.Evaluate[string](`window.location.href`))
		cancelLoc()
		if err == nil {
			if u, err := url.Parse(loc); err == nil && u.Scheme == "https" && strings.ToLower(u.Host) == p.allowGenericHost {
				targetCtx, f, ok = baseCtx, genericATS, true
			}
		}
	}
	if !ok {
		return errors.New("the browser is no longer on the application page")
	}
	ctx, cancel := context.WithTimeout(targetCtx, formTimeout)
	defer cancel()
	sel, err := findResumeSelector(ctx, f.resume)
	if err != nil {
		return err
	}
	if sel == "" {
		return errors.New("no resume upload field was found on the page")
	}
	return chromedp.Do(ctx, chromedp.SetUploadFiles(chromedp.CSS(sel), []string{path}))
}

func findResumeSelector(ctx context.Context, selectors []string) (string, error) {
	for _, sel := range selectors {
		ok, err := exists(ctx, sel)
		if err != nil {
			return "", err
		}
		if ok {
			return sel, nil
		}
	}
	return "", nil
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

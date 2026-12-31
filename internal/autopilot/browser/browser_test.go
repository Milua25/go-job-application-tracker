package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var contact = resume.Contact{
	FullName: "Jordan Avery Example", FirstName: "Jordan Avery", LastName: "Example",
	Email: "jordan@example.com", Phone: "(416) 555-0142\n", LinkedIn: "https://linkedin.com/in/jordan-example",
	GitHub: "https://github.com/jordan-example",
}

// The page clears a field shortly after loading, as frameworks do, and counts
// every way of submitting.
const greenhousePage = `<form id="f" action="/submitted" method="post">
<label for="first_name">First Name*</label><input id="first_name">
<label for="last_name">Last Name*</label><input id="last_name" value="Already typed">
<label for="email">Email*</label><input id="email" type="email">
<label for="phone">Phone*</label><input id="phone" type="tel">
<input type="file" id="resume">
<label for="q1">LinkedIn Profile</label><input id="q1">
<label for="q2">Would you like to include your LinkedIn profile, portfolio or website?</label><input id="q2" class="trap">
<label for="q3">What are your salary expectations?</label><input id="q3" class="trap">
<label for="q4">Are you legally authorized to work in Canada?</label><input id="q4" class="trap" role="combobox">
<label for="gender">Gender</label><input id="gender" class="trap">
<label for="hidden">GitHub</label><input id="hidden" class="trap" style="display:none">
<select id="s" class="trap"><option value="">Select</option><option>Yes</option></select>
<input type="checkbox" id="c"><button>Submit</button></form>
<script>
window.submits = 0;
document.getElementById("f").addEventListener("submit", () => window.submits++);
setTimeout(() => { document.getElementById("email").value = "" }, 400);
</script>`

func openTest(t *testing.T, html string, host form, ok bool) (*Page, *atomic.Int32) {
	t.Helper()
	posts := &atomic.Int32{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		fmt.Fprint(w, "<!DOCTYPE html><meta charset=utf-8>"+html)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	t.Cleanup(cancel)
	p, err := open(ctx, srv.URL, chromedp.WithAllocatorOptions(chromedp.Flag("ignore-certificate-errors", true)))
	if err != nil && err.Error() == "Google Chrome is not installed" {
		t.Skip(err)
	}
	require.NoError(t, err)
	t.Cleanup(p.Close)
	want, _ := url.Parse(srv.URL)
	p.formFor = func(h string) (form, bool) { return host, ok && h == want.Host }
	return p, posts
}

func eval[T any](t *testing.T, p *Page, js string) T {
	t.Helper()
	v, err := chromedp.Run(p.ctx, chromedp.Evaluate[T](js))
	require.NoError(t, err)
	return v
}

func TestFill_OnlyContactFieldsAndNeverSubmits(t *testing.T) {
	t.Parallel()
	p, posts := openTest(t, greenhousePage, greenhouse, true)
	res, err := p.Fill(context.Background(), contact)
	require.NoError(t, err)
	assert.True(t, res.Supported)
	assert.True(t, res.CanAttach)
	assert.ElementsMatch(t, []string{"first name", "last name", "email", "phone", "LinkedIn"}, res.Filled)

	value := func(id string) string {
		return eval[string](t, p, `document.getElementById("`+id+`").value`)
	}
	assert.Equal(t, "Jordan Avery", value("first_name"))
	assert.Equal(t, "Already typed", value("last_name"), "existing text is kept")
	assert.Equal(t, "jordan@example.com", value("email"), "refilled after the page cleared it")
	assert.Equal(t, "(416) 555-0142", value("phone"))
	assert.Equal(t, "https://linkedin.com/in/jordan-example", value("q1"))
	assert.Empty(t, eval[string](t, p, `[...document.querySelectorAll(".trap")].map(e => e.value).join("")`))
	assert.False(t, eval[bool](t, p, `document.getElementById("c").checked`))

	pdf := filepath.Join(t.TempDir(), "resume.pdf")
	require.NoError(t, os.WriteFile(pdf, []byte("%PDF"), 0o600))
	require.NoError(t, p.AttachResume(context.Background(), pdf))
	assert.Equal(t, "resume.pdf", eval[string](t, p, `document.getElementById("resume").files[0].name`))

	assert.Zero(t, eval[int](t, p, `window.submits`))
	assert.Zero(t, posts.Load())
}

func TestFill_LeverAndAshbyFields(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		html string
		form form
		want []string
	}{
		"lever": {`<input name="name"><input type="email" name="email"><input name="phone"><input name="org">
			<input name="urls[LinkedIn]"><input name="urls[Github]"><input name="urls[Other Website]">
			<input type="file" id="resume-upload-input">`, lever,
			[]string{"full name", "email", "phone", "LinkedIn", "GitHub"}},
		"ashby": {`<input id="_systemfield_name"><input type="email" id="_systemfield_email">
			<input type="file" id="_systemfield_resume"><label for="u">LinkedIn Profile</label><input id="u">`, ashby,
			[]string{"full name", "email", "LinkedIn"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _ := openTest(t, tc.html, tc.form, true)
			res, err := p.Fill(context.Background(), contact)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.want, res.Filled)
			assert.True(t, res.CanAttach)
		})
	}
}

func TestUnsupportedSiteGetsNothing(t *testing.T) {
	t.Parallel()
	p, _ := openTest(t, greenhousePage, greenhouse, false)
	res, err := p.Fill(context.Background(), contact)
	require.NoError(t, err)
	assert.False(t, res.Supported)
	assert.Empty(t, eval[string](t, p, `document.getElementById("first_name").value`))
	assert.Error(t, p.AttachResume(context.Background(), "/tmp/none.pdf"))
}

func TestApplicationURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://jobs.lever.co/acme/123":               "https://jobs.lever.co/acme/123/apply",
		"https://jobs.lever.co/acme/123/apply":         "https://jobs.lever.co/acme/123/apply",
		"https://jobs.ashbyhq.com/acme/123?utm=x":                           "https://jobs.ashbyhq.com/acme/123/application?utm=x",
		"https://job-boards.greenhouse.io/acme/jobs/1":                      "https://job-boards.greenhouse.io/acme/jobs/1",
		"https://acme.recruitee.com/o/sre":                                                   "https://acme.recruitee.com/o/sre/c/new",
		"https://jobs.hightechgenesis.com/o/senior-azure-devops-engineer/c/new":              "https://jobs.hightechgenesis.com/o/senior-azure-devops-engineer/c/new",
		"https://virtasant.teamtailor.com/jobs/8494496-senior-staff-platform-engineer":       "https://virtasant.teamtailor.com/jobs/8494496-senior-staff-platform-engineer/applications/new",
		"https://virtasant.teamtailor.com/jobs/8494496-senior-staff-platform-engineer/applications/new": "https://virtasant.teamtailor.com/jobs/8494496-senior-staff-platform-engineer/applications/new",
		"javascript:alert(1)":                                                                "",
		"file:///etc/passwd":                           "",
		"":                                             "",
	} {
		got, err := applicationURL(in)
		assert.Equal(t, want, got)
		assert.Equal(t, want == "", err != nil, in)
	}
	_, ok := forms["jobs.lever.co.evil.example"]
	assert.False(t, ok)
}

func TestURLHasEmbedHint(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://www.okta.com/company/careers/job-listing/?gh_jid=8071442": true,
		"https://careers.example.com/jobs?ashby_jid=abc-123":               true,
		"https://careers.example.com/jobs/12345":                           false,
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		assert.Equal(t, want, urlHasEmbedHint(u), raw)
	}
}

func TestFill_EmbeddedATSIframe(t *testing.T) {
	t.Parallel()
	posts := &atomic.Int32{}
	atsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		fmt.Fprint(w, "<!DOCTYPE html><meta charset=utf-8>"+greenhousePage)
	}))
	t.Cleanup(atsSrv.Close)

	parentSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<!DOCTYPE html><meta charset=utf-8><h1>Careers</h1><iframe id="grnhse_iframe" src="%s"></iframe>`, atsSrv.URL)
	}))
	t.Cleanup(parentSrv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	t.Cleanup(cancel)
	p, err := open(ctx, parentSrv.URL+"/?gh_jid=8071442", chromedp.WithAllocatorOptions(chromedp.Flag("ignore-certificate-errors", true)))
	if err != nil && err.Error() == "Google Chrome is not installed" {
		t.Skip(err)
	}
	require.NoError(t, err)
	t.Cleanup(p.Close)

	atsURL, _ := url.Parse(atsSrv.URL)
	p.formFor = func(h string) (form, bool) { return greenhouse, h == atsURL.Host }

	res, err := p.Fill(context.Background(), contact)
	require.NoError(t, err)
	assert.True(t, res.Supported)
	assert.True(t, res.CanAttach)
	assert.ElementsMatch(t, []string{"first name", "last name", "email", "phone", "LinkedIn"}, res.Filled)

	pdf := filepath.Join(t.TempDir(), "resume.pdf")
	require.NoError(t, os.WriteFile(pdf, []byte("%PDF"), 0o600))
	require.NoError(t, p.AttachResume(context.Background(), pdf))

	targetCtx, detach, _, ok, err := p.resolveForm(p.ctx)
	require.NoError(t, err)
	require.True(t, ok)
	defer detach()
	name, err := chromedp.Run(targetCtx, chromedp.Evaluate[string](`document.getElementById("resume").files[0].name`))
	require.NoError(t, err)
	assert.Equal(t, "resume.pdf", name)
	assert.Zero(t, posts.Load())
}

func TestDefaultFormFor(t *testing.T) {
	for _, host := range []string{
		"boards.greenhouse.io",
		"job-boards.greenhouse.io",
		"jobs.lever.co",
		"jobs.ashbyhq.com",
		"apply.workable.com",
		"jobs.smartrecruiters.com",
		"ats.rippling.com",
		"manulife.wd3.myworkdayjobs.com",
		"acme.bamboohr.com",
		"acme.recruitee.com",
		"acme.breezy.hr",
		"careers-acme.icims.com",
		"acme.pinpointhq.com",
		"acme.teamtailor.com",
		"acme.jazz.co",
		"jobs.jobvite.com",
	} {
		f, ok := defaultFormFor(host)
		assert.True(t, ok, host)
		if host == "acme.recruitee.com" {
			assert.Equal(t, recruitee.fields, f.fields)
		}
	}
	for _, host := range []string{"evil.example", "jobs.lever.co.evil.example", "www.okta.com"} {
		_, ok := defaultFormFor(host)
		assert.False(t, ok, host)
	}
}

func TestIsRecruiteeURL(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		"https://jobs.hightechgenesis.com/o/senior-azure-devops-engineer/c/new":      true,
		"https://jobs.hightechgenesis.com/l/en/o/senior-azure-devops-engineer/c/new": true,
		"https://acme.recruitee.com/o/sre":                                           true,
		"https://careers.example.com/jobs/123":                                       false,
		"https://evil.example/":                                                      false,
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		assert.Equal(t, want, isRecruiteeURL(u), raw)
	}
}

func TestIsTeamtailorApplicationURL(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		"https://careers.example.com/jobs/8494496-senior-staff-platform-engineer/applications/new":    true,
		"https://careers.example.com/en/jobs/8494496-senior-staff-platform-engineer/applications/new": true,
		"https://careers.example.com/jobs/8494496-senior-staff-platform-engineer":                     false,
		"https://evil.example/":                                                                       false,
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		assert.Equal(t, want, isTeamtailorApplicationURL(u), raw)
	}
}

func TestFillCurrent_ProfileAndYesNoControls(t *testing.T) {
	t.Parallel()
	pageHTML := `<form>
		<label for="fn">First Name*</label><input id="fn" autocomplete="given-name">
		<label for="ln">Last Name*</label><input id="ln" autocomplete="family-name">
		<label for="em">Email*</label><input id="em" type="email">
		<label for="co">Current Company</label><input id="co">
		<label for="candidate-location">Location (City)</label><input id="candidate-location" role="combobox">
		<label for="cty">Country</label>
		<select id="cty"><option value="">Select</option><option value="CA">Canada</option><option value="US">United States</option></select>
		<fieldset><legend>Are you authorized to work in the country you currently reside in?</legend>
			<label><input type="radio" name="wa_res" value="Yes"> Yes</label>
			<label><input type="radio" name="wa_res" value="No"> No</label>
		</fieldset>
		<div class="application-question">
			<label>Do you, now or in the future, require sponorship to work in the country you currently reside in?</label>
			<button type="button" id="sp_yes">Yes</button>
			<button type="button" id="sp_no">No</button>
		</div>
		<input type="file" id="cv">
	</form>`
	c := contact
	c.CurrentCompany = "OpenText"
	c.Location = "Cambridge, ON, Canada"
	c.Country = "Canada"
	c.WorkAuthCanada = "yes"
	c.RequiresSponsorship = "no"

	p, _ := openTest(t, pageHTML, genericATS, false)
	res, err := p.FillCurrent(context.Background(), c)
	require.NoError(t, err)
	assert.True(t, res.Supported)
	assert.True(t, res.CanAttach)
	assert.ElementsMatch(t, []string{"first name", "last name", "email", "current company", "location", "country", "work authorization (residence)", "sponsorship"}, res.Filled)
	assert.Equal(t, "OpenText", eval[string](t, p, `document.getElementById("co").value`))
	assert.Equal(t, "Cambridge, ON, Canada", eval[string](t, p, `document.getElementById("candidate-location").value`))
	assert.Equal(t, "CA", eval[string](t, p, `document.getElementById("cty").value`))
	assert.True(t, eval[bool](t, p, `document.querySelector('input[name="wa_res"][value="Yes"]').checked`))
}

func TestSystemOpenCommand(t *testing.T) {
	t.Parallel()
	target := "https://example.com/jobs/123"
	name, args, err := systemOpenCommand("darwin", target)
	require.NoError(t, err)
	assert.Equal(t, "open", name)
	assert.Equal(t, []string{target}, args)

	name, args, err = systemOpenCommand("linux", target)
	require.NoError(t, err)
	assert.Equal(t, "xdg-open", name)
	assert.Equal(t, []string{target}, args)

	name, args, err = systemOpenCommand("windows", target)
	require.NoError(t, err)
	assert.Equal(t, "rundll32", name)
	assert.Equal(t, []string{"url.dll,FileProtocolHandler", target}, args)

	_, _, err = systemOpenCommand("plan9", target)
	assert.ErrorContains(t, err, "not supported on plan9")
}

func TestOpenSystem_RejectsNonHTTP(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "", "https://"} {
		err := OpenSystem(context.Background(), bad)
		assert.ErrorContains(t, err, "no usable web link", "input: %q", bad)
	}
}

func TestIsDirectATSURL(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		"https://job-boards.greenhouse.io/acme/jobs/123":                        true,
		"https://jobs.lever.co/acme/123":                                        true,
		"https://jobs.ashbyhq.com/acme/123":                                     true,
		"https://manulife.wd3.myworkdayjobs.com/MFCJH_Jobs/job/123":             true,
		"https://jobs.hightechgenesis.com/o/senior-azure-devops-engineer/c/new": true,
		"https://virtasant.teamtailor.com/jobs/8494496-senior-staff":            true,
		"https://www.okta.com/company/careers/job-listing/?gh_jid=8071442":      true,
		"https://www.recruit.net/job/ai-platform-engineer/123":                  false,
		"https://www.linkedin.com/jobs/view/123":                                false,
		"https://acme.example.com/careers/123":                                  false,
		"javascript:alert(1)":                                                   false,
	} {
		assert.Equal(t, want, IsDirectATSURL(raw), raw)
	}
}

func TestExpandProfileDir(t *testing.T) {
	t.Parallel()
	got, err := ExpandProfileDir("")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	got, err = ExpandProfileDir("   ")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	home, err := os.UserHomeDir()
	require.NoError(t, err)
	got, err = ExpandProfileDir("~/.autopilot-chrome")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".autopilot-chrome"), got)

	got, err = ExpandProfileDir("/tmp/custom-profile")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/custom-profile", got)
}

func TestClipboardCommand(t *testing.T) {
	t.Parallel()
	name, args, err := clipboardCommand("darwin")
	require.NoError(t, err)
	assert.Equal(t, "pbcopy", name)
	assert.Empty(t, args)

	name, args, err = clipboardCommand("windows")
	require.NoError(t, err)
	assert.Equal(t, "clip", name)
	assert.Empty(t, args)

	_, _, err = clipboardCommand("plan9")
	assert.ErrorContains(t, err, "not supported on plan9")
}

func TestRevealCommand(t *testing.T) {
	t.Parallel()
	name, args, err := revealCommand("darwin", "/tmp/resume.pdf")
	require.NoError(t, err)
	assert.Equal(t, "open", name)
	assert.Equal(t, []string{"-R", "/tmp/resume.pdf"}, args)

	name, args, err = revealCommand("linux", "/tmp/resume.pdf")
	require.NoError(t, err)
	assert.Equal(t, "xdg-open", name)
	assert.Equal(t, []string{"/tmp"}, args)

	name, args, err = revealCommand("windows", `C:\tmp\resume.pdf`)
	require.NoError(t, err)
	assert.Equal(t, "explorer", name)
	assert.Equal(t, []string{`/select,C:\tmp\resume.pdf`}, args)

	_, _, err = revealCommand("plan9", "/tmp/resume.pdf")
	assert.ErrorContains(t, err, "not supported on plan9")
}

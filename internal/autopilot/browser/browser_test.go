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
		"https://jobs.ashbyhq.com/acme/123?utm=x":      "https://jobs.ashbyhq.com/acme/123/application?utm=x",
		"https://job-boards.greenhouse.io/acme/jobs/1": "https://job-boards.greenhouse.io/acme/jobs/1",
		"javascript:alert(1)":                          "",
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

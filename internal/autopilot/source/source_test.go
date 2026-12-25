package source

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func newTestJSearch(url, key string) *JSearch {
	s := NewJSearch(http.DefaultClient, key, JSearchOptions{
		Country: "ca", DatePosted: "3days", PagesPerSearch: 1, ExcludePublishers: []string{"LinkedIn", "Indeed"},
	})
	s.baseURL = url
	return s
}

func TestJSearch_Find(t *testing.T) {
	var queries []url.Values
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/search-v2", r.URL.Path)
		assert.Equal(t, "secret", r.Header.Get("x-api-key"))
		queries = append(queries, r.URL.Query())
		fmt.Fprint(w, `{"status":"OK","data":{"cursor":null,"jobs":[
			{"job_id":"a","job_title":"Senior DevOps Engineer","employer_name":"Acme","job_publisher":"Acme Careers",
			 "job_apply_link":"https://agg.example/a","job_description":"text","job_city":"Toronto","job_state":"Ontario",
			 "job_country":"CA","job_is_remote":null,"job_posted_at_timestamp":1766620800,
			 "apply_options":[{"apply_link":"https://acme.example/a","publisher":"Acme","is_direct":true}]},
			{"job_id":"b","job_title":"x","employer_name":"y","job_publisher":"LinkedIn","job_apply_link":"z","job_description":null}]}}`)
	})
	jobs, err := newTestJSearch(srv.URL, "secret").Find(context.Background(),
		Query{Roles: []string{"senior devops engineer"}, Keywords: []string{"aws"}, Location: "Ontario, Canada", IncludeRemote: true})
	require.NoError(t, err)

	require.Len(t, queries, 2)
	assert.Equal(t, "senior devops engineer aws in Ontario, Canada", queries[0].Get("query"))
	assert.Equal(t, "ca", queries[0].Get("country"))
	assert.Equal(t, "LinkedIn,Indeed", queries[0].Get("exclude_job_publishers"))
	assert.Empty(t, queries[0].Get("work_from_home"))
	assert.Equal(t, "true", queries[1].Get("work_from_home"))

	require.Len(t, jobs, 1, "repeats and excluded publishers are dropped")
	assert.Equal(t, "Toronto, Ontario, Canada", jobs[0].Location)
	assert.Equal(t, "https://acme.example/a", jobs[0].ApplyURL)
	assert.NotNil(t, jobs[0].PostedAt)
}

func TestJSearch_StopsWhenQuotaIsReached(t *testing.T) {
	calls := 0
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(429) })
	_, err := newTestJSearch(srv.URL, "secret").Find(context.Background(), Query{Roles: []string{"a", "b"}, IncludeRemote: true})
	require.ErrorContains(t, err, "quota")
	assert.NotContains(t, err.Error(), "secret")
	assert.Equal(t, 1, calls)
}

func TestJSearch_NeedsAKey(t *testing.T) {
	_, err := newTestJSearch("http://unused.invalid", "").Find(context.Background(), Query{Roles: []string{"a"}})
	assert.ErrorContains(t, err, "JSEARCH_API_KEY")
}

func TestGreenhouse_List(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/acme/jobs", r.URL.Path)
		assert.Equal(t, "true", r.URL.Query().Get("content"))
		fmt.Fprint(w, `{"jobs":[{"id":7,"title":"SRE","company_name":"Acme","absolute_url":"https://x/7",
			"first_published":"2026-12-23T15:49:57-05:00","location":{"name":"Remote - Canada"},
			"content":"&lt;p&gt;Run &amp;amp; fix&lt;/p&gt;&lt;ul&gt;&lt;li&gt;Go&lt;/li&gt;&lt;li&gt;K8s&lt;/li&gt;&lt;/ul&gt;"}]}`)
	})
	g := newGreenhouse(http.DefaultClient)
	g.baseURL = srv.URL
	jobs, err := g.list(context.Background(), "acme")
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, "acme/7", jobs[0].ExternalID)
	assert.True(t, jobs[0].IsRemote)
	assert.Equal(t, "Run & fix\n\n- Go\n- K8s", jobs[0].Description)
}

func TestLever_ListPagesAndKeepsRequirements(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		n := leverPageSize
		if r.URL.Query().Get("skip") != "0" {
			n = 1
		}
		one := `{"id":"x","text":"SRE","descriptionPlain":"Intro","additionalPlain":"Outro","workplaceType":"hybrid",
			"lists":[{"text":"Requirements","content":"<li>Go</li>"}],"categories":{"location":"Toronto","allLocations":["Toronto","Ottawa"]}}`
		fmt.Fprint(w, "["+strings.TrimSuffix(strings.Repeat(one+",", n), ",")+"]")
	})
	l := newLever(http.DefaultClient, false)
	l.baseURL = srv.URL
	jobs, err := l.list(context.Background(), "acme")
	require.NoError(t, err)
	require.Len(t, jobs, leverPageSize+1)
	assert.Equal(t, "Intro\n\nRequirements\n- Go\n\nOutro", jobs[0].Description)
	assert.Equal(t, "Toronto / Ottawa", jobs[0].Location)
	assert.False(t, jobs[0].IsRemote)
}

func TestAshby_ListTreatsHybridAsNotRemote(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"jobs":[
			{"title":"A","location":"Toronto","isRemote":true,"workplaceType":"Hybrid","isListed":true,"jobUrl":"https://jobs.ashbyhq.com/acme/1",
			 "address":{"postalAddress":{"addressRegion":"Ontario","addressCountry":"Canada"}}},
			{"title":"B","isListed":false,"jobUrl":"https://jobs.ashbyhq.com/acme/2"}]}`)
	})
	a := newAshby(http.DefaultClient)
	a.baseURL = srv.URL
	jobs, err := a.list(context.Background(), "acme")
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.False(t, jobs[0].IsRemote)
	assert.Equal(t, "acme/1", jobs[0].ExternalID)
	assert.Equal(t, "Toronto, Ontario, Canada", jobs[0].Location)
}

type fakeBoard map[string]error

func (f fakeBoard) list(context.Context, string) ([]*job.Job, error) { return nil, nil }
func (f fakeBoard) get(_ context.Context, name, id string) (*job.Job, error) {
	return &job.Job{ExternalID: name + "/" + id}, f[name]
}

func TestBoards_OneBadBoardDoesNotStopTheRest(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/bad") {
			w.WriteHeader(404)
			return
		}
		fmt.Fprint(w, `{"jobs":[{"id":1,"title":"SRE"}]}`)
	})
	g := newGreenhouse(http.DefaultClient)
	g.baseURL = srv.URL
	jobs, err := (&Boards{name: "greenhouse", companies: []string{"bad", "good"}, board: g}).Find(context.Background(), Query{})
	assert.ErrorContains(t, err, `"bad"`)
	assert.Len(t, jobs, 1)
}

const postingPage = `<html><script type="application/ld+json">{"@graph":[{"@type":"JobPosting","title":"SRE &amp; Ops",
	"description":"&lt;p&gt;Run things&lt;/p&gt;","hiringOrganization":{"name":"Acme"},"datePosted":"2026-12-01T00:00:00Z",
	"jobLocation":{"address":{"addressLocality":"Toronto","addressRegion":"ON","addressCountry":"CA"}}}]}</script></html>`

func TestPageFetcher(t *testing.T) {
	pageHits := 0
	robots := "User-agent: *\nDisallow: /private\n"
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, robots)
		case "/job":
			fmt.Fprint(w, postingPage)
		case "/plain":
			fmt.Fprint(w, "<html>Apply now</html>")
		case "/blocked":
			w.WriteHeader(403)
		case "/to-linkedin":
			http.Redirect(w, r, "https://www.linkedin.com/jobs/1", http.StatusFound)
		case "/private/job":
			pageHits++
		}
	})
	f := NewPageFetcher(http.DefaultClient)
	ctx := context.Background()

	j, err := f.Fetch(ctx, srv.URL+"/job")
	require.NoError(t, err)
	assert.Equal(t, "SRE & Ops", j.Title)
	assert.Equal(t, "Acme", j.Company)
	assert.Equal(t, "Toronto, ON, Canada", j.Location)
	assert.Equal(t, "Run things", j.Description)

	for _, p := range []string{"/plain", "/blocked", "/to-linkedin", "/private/job"} {
		_, err := f.Fetch(ctx, srv.URL+p)
		assert.ErrorIs(t, err, ErrManual, p)
	}
	assert.Zero(t, pageHits, "a page that robots.txt disallows must not be requested")

	for _, u := range []string{"https://www.linkedin.com/jobs/view/1", "https://ca.indeed.com/viewjob?jk=1"} {
		_, err := f.Fetch(ctx, u)
		assert.ErrorIs(t, err, ErrManual, u)
	}
}

func TestPageFetcher_UsesBoardAPIs(t *testing.T) {
	f := NewPageFetcher(http.DefaultClient)
	f.greenhouse, f.lever, f.ashby = fakeBoard{}, fakeBoard{}, fakeBoard{}
	for u, want := range map[string]string{
		"https://job-boards.greenhouse.io/acme/jobs/7?gh_jid=7": "acme/7",
		"https://jobs.lever.co/acme/abc/apply":                  "acme/abc",
		"https://jobs.ashbyhq.com/acme/abc":                     "acme/abc",
	} {
		j, err := f.Fetch(context.Background(), u)
		require.NoError(t, err)
		assert.Equal(t, want, j.ExternalID)
	}
}

func TestNormalizeURL(t *testing.T) {
	got, err := NormalizeURL(" https://Acme.example/Job?id=1&utm_source=x#top ")
	require.NoError(t, err)
	assert.Equal(t, "https://acme.example/Job?id=1", got)
	for _, bad := range []string{"", "acme.example/job", "file:///etc/passwd", "https://user:pw@acme.example"} {
		_, err := NormalizeURL(bad)
		assert.Error(t, err, bad)
	}
}

func TestRobotsAllowed(t *testing.T) {
	const body = "User-agent: other\nDisallow: /\n\nUser-agent: *\nDisallow: /jobs\nAllow: /jobs/public # ok\nDisallow: /*.pdf$\n"
	assert.True(t, robotsAllowed(body, robotsAgent, "/about"))
	assert.False(t, robotsAllowed(body, robotsAgent, "/jobs/1"))
	assert.True(t, robotsAllowed(body, robotsAgent, "/jobs/public/1"))
	assert.False(t, robotsAllowed(body, robotsAgent, "/a.pdf"))
	assert.True(t, robotsAllowed(body, robotsAgent, "/a.pdf.html"))
	assert.False(t, robotsAllowed("User-agent: *\nAllow: /\nUser-agent: "+robotsAgent+"\nDisallow: /\n", robotsAgent, "/x"))
	assert.True(t, robotsAllowed("User-agent: *\nDisallow:\n", robotsAgent, "/x"))
}

package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestAdzuna_Find(t *testing.T) {
	var paths []string
	var queries []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		queries = append(queries, r.URL.Query().Encode())
		return jsonResp(http.StatusOK, `{"results":[
			{"id":123,"title":"Senior DevOps Engineer","company":{"display_name":"Acme"},"location":{"display_name":"Toronto, Ontario"},"redirect_url":"https://adzuna.example/123","created":"2026-12-29T10:00:00Z","description":"Full description text"},
			{"id":"123","title":"Duplicate","company":{"display_name":"Acme"},"location":{"display_name":"Toronto"},"redirect_url":"https://adzuna.example/123","description":"dup"}
		]}`), nil
	})}

	src := NewAdzuna(client, "app-id", "app-key", AdzunaOptions{
		Country: "ca", MaxDaysOld: 7, PagesPerSearch: 1, ResultsPerPage: 25,
	})
	jobs, err := src.Find(context.Background(), Query{
		Roles: []string{"senior devops engineer"}, Location: "Ontario, Canada", IncludeRemote: true,
	})
	require.NoError(t, err)
	require.Len(t, paths, 2)
	assert.Equal(t, "/v1/api/jobs/ca/search/1", paths[0])
	assert.Contains(t, queries[0], "app_id=app-id")
	assert.Contains(t, queries[0], "app_key=app-key")
	assert.Contains(t, queries[0], "where=Ontario%2C+Canada")
	assert.Contains(t, queries[1], "what=senior+devops+engineer+remote")
	require.Len(t, jobs, 1)
	assert.Equal(t, "123", jobs[0].ExternalID)
	assert.Equal(t, "Acme", jobs[0].Company)
	assert.NotNil(t, jobs[0].PostedAt)

	unauth := NewAdzuna(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResp(http.StatusUnauthorized, `{}`), nil
	})}, "id", "bad", AdzunaOptions{Country: "ca"})
	_, err = unauth.Find(context.Background(), Query{Roles: []string{"a", "b"}})
	assert.ErrorContains(t, err, "401")
}

func TestParseWorkdayBoard(t *testing.T) {
	host, tenant, site, err := ParseWorkdayBoard("https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite")
	require.NoError(t, err)
	assert.Equal(t, "nvidia.wd5.myworkdayjobs.com", host)
	assert.Equal(t, "nvidia", tenant)
	assert.Equal(t, "NVIDIAExternalCareerSite", site)

	_, _, _, err = ParseWorkdayBoard("evil.example/jobs")
	assert.Error(t, err)
	_, _, _, err = ParseWorkdayBoard("nvidia.wd5.myworkdayjobs.com")
	assert.Error(t, err)
}

func TestWorkday_FindAndPreFilter(t *testing.T) {
	detailCalls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			assert.Equal(t, "senior sre", body["searchText"])
			return jsonResp(http.StatusOK, `{"total":2,"jobPostings":[
				{"title":"Senior SRE","externalPath":"/job/Toronto/Senior-SRE_R-1","locationsText":"Toronto, ON","bulletFields":["R-1"]},
				{"title":"Sales Manager","externalPath":"/job/Toronto/Sales_R-2","locationsText":"Toronto, ON","bulletFields":["R-2"]}
			]}`), nil
		}
		detailCalls++
		assert.Equal(t, "/wday/cxs/acme/Careers/job/Toronto/Senior-SRE_R-1", r.URL.Path)
		return jsonResp(http.StatusOK, `{"jobPostingInfo":{
			"title":"Senior SRE","jobDescription":"<p>Run Kubernetes.</p>","location":"Toronto, ON",
			"remoteType":"Hybrid","startDate":"2026-12-28","jobReqId":"R-1",
			"externalUrl":"https://acme.wd5.myworkdayjobs.com/Careers/job/Toronto/Senior-SRE_R-1"
		}}`), nil
	})}

	src := NewWorkday(client, []string{"acme.wd5.myworkdayjobs.com/Careers"}, func(j *job.Job) bool {
		return strings.Contains(strings.ToLower(j.Title), "sre")
	})
	src.delay = 0
	jobs, err := src.Find(context.Background(), Query{Roles: []string{"senior sre"}})
	require.NoError(t, err)
	assert.Equal(t, 1, detailCalls, "non-matching postings must not trigger detail fetches")
	require.Len(t, jobs, 1)
	assert.Equal(t, "acme/R-1", jobs[0].ExternalID)
	assert.Equal(t, "Run Kubernetes.", jobs[0].Description)
	assert.NotNil(t, jobs[0].PostedAt)
}

func TestWorkday_RetriesOn429AndSendsOriginHeaders(t *testing.T) {
	posts := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "https://acme.wd5.myworkdayjobs.com", r.Header.Get("Origin"))
		assert.Equal(t, "https://acme.wd5.myworkdayjobs.com/Careers", r.Header.Get("Referer"))
		if r.Method == http.MethodPost {
			posts++
			if posts == 1 {
				return jsonResp(http.StatusTooManyRequests, `{}`), nil
			}
			return jsonResp(http.StatusOK, `{"total":0,"jobPostings":[]}`), nil
		}
		return jsonResp(http.StatusNotFound, `{}`), nil
	})}
	src := NewWorkday(client, []string{"acme.wd5.myworkdayjobs.com/Careers"}, nil)
	src.delay = 0
	jobs, err := src.Find(context.Background(), Query{Roles: []string{"sre"}})
	require.NoError(t, err)
	assert.Empty(t, jobs)
	assert.Equal(t, 2, posts)
}

func TestSmartRecruiters_FindAndGet(t *testing.T) {
	detailCalls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/postings") {
			return jsonResp(http.StatusOK, `{"totalFound":2,"content":[
				{"id":"10","name":"Senior DevOps Engineer","location":{"city":"Toronto","region":"ON","country":"CA","remote":true},"company":{"name":"Wise"}},
				{"id":"11","name":"Recruiter","location":{"city":"Toronto","region":"ON","country":"CA","remote":false},"company":{"name":"Wise"}}
			]}`), nil
		}
		detailCalls++
		return jsonResp(http.StatusOK, `{
			"id":"10","name":"Senior DevOps Engineer","releasedDate":"2026-12-29T00:00:00Z",
			"postingUrl":"https://jobs.smartrecruiters.com/Wise/10",
			"applyUrl":"https://jobs.smartrecruiters.com/Wise/10/apply",
			"company":{"name":"Wise"},
			"location":{"city":"Toronto","region":"ON","country":"CA","remote":true},
			"jobAd":{"sections":{
				"jobDescription":{"title":"Job Description","text":"<p>Operate EKS.</p>"},
				"qualifications":{"title":"Qualifications","text":"<ul><li>Terraform</li></ul>"}
			}}
		}`), nil
	})}

	src := NewSmartRecruiters(client, []string{"Wise"}, func(j *job.Job) bool {
		return strings.Contains(strings.ToLower(j.Title), "devops")
	})
	jobs, err := src.Find(context.Background(), Query{})
	require.NoError(t, err)
	assert.Equal(t, 1, detailCalls)
	require.Len(t, jobs, 1)
	assert.Equal(t, "wise/10", jobs[0].ExternalID)
	assert.Contains(t, jobs[0].Description, "Operate EKS.")
	assert.Contains(t, jobs[0].Description, "Terraform")
	assert.Equal(t, "Toronto, ON, Canada", jobs[0].Location)
	assert.True(t, jobs[0].IsRemote)
}

func TestRemotive_Find(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResp(http.StatusOK, `{"jobs":[
			{"id":99,"url":"https://remotive.com/jobs/99","title":"Senior SRE","company_name":"RemoteCo",
			 "publication_date":"2026-12-28T12:00:00","candidate_required_location":"Canada","description":"<p>Kubernetes role</p>"}
		]}`), nil
	})}
	jobs, err := NewRemotive(client).Find(context.Background(), Query{})
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, "99", jobs[0].ExternalID)
	assert.True(t, jobs[0].IsRemote)
	assert.Equal(t, "Kubernetes role", jobs[0].Description)
	assert.NotNil(t, jobs[0].PostedAt)
}

func TestHimalayas_Find(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "CA", r.URL.Query().Get("country"))
		return jsonResp(http.StatusOK, `{"jobs":[
			{"guid":"h1","title":"Staff Platform Engineer","companyName":"CloudCo",
			 "locationRestrictions":[],"pubDate":1766620800,"applicationLink":"https://cloud.example/h1","description":"<p>Go and K8s</p>"}
		]}`), nil
	})}
	jobs, err := NewHimalayas(client, "ca").Find(context.Background(), Query{Roles: []string{"platform", "sre"}})
	require.NoError(t, err)
	require.Len(t, jobs, 1, "duplicates across role searches are dropped")
	assert.Equal(t, "Worldwide", jobs[0].Location)
	assert.True(t, jobs[0].IsRemote)
	assert.Equal(t, "Go and K8s", jobs[0].Description)
	assert.NotNil(t, jobs[0].PostedAt)
}

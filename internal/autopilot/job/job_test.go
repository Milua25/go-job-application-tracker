package job_test

import (
	"strings"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/stretchr/testify/assert"
)

var long = strings.Repeat("Run Kubernetes clusters. ", 40)

func TestPrepare_DescriptionStatus(t *testing.T) {
	tests := []struct {
		name, description string
		manual            bool
		want              job.DescriptionStatus
	}{
		{"empty", "  ", false, job.DescriptionNeeds},
		{"short snippet", "We are hiring", false, job.DescriptionNeeds},
		{"cut off", long + "and…", false, job.DescriptionNeeds},
		{"full", long, false, job.DescriptionFull},
		{"short but supplied by the user", "We are hiring", true, job.DescriptionFull},
		{"empty from the user", "", true, job.DescriptionNeeds},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := &job.Job{Title: "x", Description: tt.description, DescriptionIsManual: tt.manual}
			j.Prepare()
			assert.Equal(t, tt.want, j.DescriptionStatus)
		})
	}
}

func TestPrepare_Fingerprint(t *testing.T) {
	fp := func(company, title string) string {
		j := &job.Job{Company: company, Title: title}
		j.Prepare()
		return j.Fingerprint
	}
	assert.Equal(t, fp("Acme Inc.", "Sr. DevOps Engineer"), fp("ACME", "Senior DevOps  Engineer"))
	assert.Equal(t, fp("Acme", "Senior DevOps Engineer - Remote"), fp("Acme", "Senior DevOps Engineer"))
	assert.Equal(t, fp("Acme", "Senior DevOps Engineer (Hybrid)"), fp("Acme", "Senior DevOps Engineer"))
	assert.Equal(t, fp("Acme", "Senior DevOps Engineer - On-Site"), fp("Acme", "Senior DevOps Engineer"))
	assert.NotEqual(t, fp("Acme", "Senior DevOps Engineer"), fp("Acme", "Staff DevOps Engineer"))
	assert.Empty(t, fp("", "Senior DevOps Engineer"), "an unknown company must not link unrelated jobs")
}

func TestNormalizeLocationKey(t *testing.T) {
	assert.Equal(t, "toronto", job.NormalizeLocationKey("Toronto, ON"))
	assert.Equal(t, "toronto", job.NormalizeLocationKey("Toronto, ON, Ontario, Canada"))
	assert.Equal(t, "waterloo", job.NormalizeLocationKey("Waterloo, ON (+2 others)"))
	assert.Equal(t, "ottawa", job.NormalizeLocationKey("Ottawa, Ontario, Canada (remote)"))
	assert.NotEqual(t, job.NormalizeLocationKey("Toronto, ON"), job.NormalizeLocationKey("Ottawa, ON"))
}

func TestNormalizeApplyURL(t *testing.T) {
	assert.Equal(t,
		"https://boards.greenhouse.io/acme/jobs/123",
		job.NormalizeApplyURL("HTTPS://Boards.Greenhouse.io/acme/jobs/123/?utm_source=jsearch&gh_src=abc#apply"),
	)
	assert.Equal(t, "", job.NormalizeApplyURL("not a url"))
}

func TestIsDuplicateOf(t *testing.T) {
	base := &job.Job{
		Source: "jsearch", ExternalID: "1", Title: "Senior DevOps Engineer", Company: "Acme Inc.",
		Location: "Toronto, ON", ApplyURL: "https://boards.greenhouse.io/acme/jobs/123?utm_source=a",
		Description: long,
	}
	base.Prepare()

	// Same source, different location formatting -> duplicate.
	locVariant := &job.Job{
		Source: "jsearch", ExternalID: "2", Title: "Senior DevOps Engineer - Remote", Company: "Acme",
		Location: "Toronto, ON, Ontario, Canada", Description: "short",
	}
	locVariant.Prepare()
	assert.True(t, job.IsDuplicateOf(locVariant, base))

	// Same source, genuinely different city -> not duplicate.
	otherCity := &job.Job{
		Source: "jsearch", ExternalID: "3", Title: "Senior DevOps Engineer", Company: "Acme",
		Location: "Ottawa, ON", Description: "different text",
	}
	otherCity.Prepare()
	assert.False(t, job.IsDuplicateOf(otherCity, base))

	// Tweaked title, same normalized apply URL -> duplicate.
	sameURL := &job.Job{
		Source: "jsearch", ExternalID: "4", Title: "Cloud Infrastructure Lead", Company: "Acme",
		Location: "Ottawa, ON", ApplyURL: "https://boards.greenhouse.io/acme/jobs/123/?ref=board",
		Description: "short",
	}
	sameURL.Prepare()
	assert.True(t, job.IsDuplicateOf(sameURL, base))

	// Tweaked title, identical full description -> duplicate.
	sameDesc := &job.Job{
		Source: "jsearch", ExternalID: "5", Title: "Principal SRE", Company: "Acme Inc.",
		Location: "Vancouver, BC", Description: long,
	}
	sameDesc.Prepare()
	assert.True(t, job.IsDuplicateOf(sameDesc, base))
}

func TestPrepare_RemovesTextPostgresRejects(t *testing.T) {
	j := &job.Job{Title: "Dev\x00Ops\xff", Description: "a\x00b"}
	j.Prepare()
	assert.Equal(t, "DevOps", j.Title)
	assert.Equal(t, "ab", j.Description)
}

func TestPrintable_RemovesTerminalEscapes(t *testing.T) {
	assert.Equal(t, "[31mred ok", job.Printable("\x1b[31mred\nok\u202e"))
}

func TestFilter_Match(t *testing.T) {
	f := job.NewFilter(
		[]string{"devops", "platform", "site reliability"}, []string{"senior", "sr"},
		[]string{"Ontario", "ON", "London Ontario"}, []string{"Canada", "Anywhere"},
	)
	tests := []struct {
		title, location string
		remote, want    bool
	}{
		{"Senior DevOps Engineer", "Toronto, ON", false, true},
		{"Sr. Platform Engineer", "Ottawa, Ontario, Canada", false, true},
		{"Senior Site Reliability Engineer", "London, Ontario", false, true},
		{"DevOps Engineer", "Toronto, ON", false, false},
		{"Senior Accountant", "Toronto, ON", false, false},
		{"Senior DevOps Engineer", "Vancouver, BC, Canada", false, false},
		{"Senior DevOps Engineer", "Based on site in Boston", false, false},
		{"Senior DevOps Engineer", "Canada", true, true},
		{"Senior DevOps Engineer", "Remote", true, true},
		{"Senior DevOps Engineer", "", true, true},
		{"Senior DevOps Engineer", "Remote - United States", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.title+"/"+tt.location, func(t *testing.T) {
			assert.Equal(t, tt.want, f.Match(&job.Job{Title: tt.title, Location: tt.location, IsRemote: tt.remote}))
		})
	}
}

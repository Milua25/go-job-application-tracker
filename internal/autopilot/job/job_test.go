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
	assert.NotEqual(t, fp("Acme", "Senior DevOps Engineer"), fp("Acme", "Staff DevOps Engineer"))
	assert.Empty(t, fp("", "Senior DevOps Engineer"), "an unknown company must not link unrelated jobs")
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

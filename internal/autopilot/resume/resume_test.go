package resume

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func master(t *testing.T) *Master {
	t.Helper()
	m, err := Load("testdata/master.md")
	require.NoError(t, err)
	return m
}

func id(t *testing.T, m *Master, contains string) string {
	t.Helper()
	for _, b := range m.blocks {
		if strings.Contains(b.text, contains) {
			return b.id
		}
	}
	t.Fatalf("no line contains %q", contains)
	return ""
}

func TestForLLM_HasNoContactDetails(t *testing.T) {
	sent := master(t).ForLLM()
	for _, private := range []string{"Jordan", "Avery", "Example", "416", "555", "0142", "@", "linkedin", "Sample Street", "M5V"} {
		assert.NotContains(t, sent, private)
	}
	assert.Contains(t, sent, "Ran 14 Kubernetes clusters")
	assert.Contains(t, sent, "Northwind Systems", "employers are needed for scoring")
}

func TestRedact_FindsDetailsInOtherText(t *testing.T) {
	m := master(t)
	for _, phone := range []string{"416-555-0142", "416 555 0142", "(416)555-0142", "4165550142", "+1 (416) 555-0142", "1-416-555-0142", "416.555.0142"} {
		assert.NotContains(t, m.Redact("Call "+phone+" now"), "0142", phone)
		assert.Error(t, m.CheckSafe("Call "+phone+" now"), phone)
	}
	assert.Contains(t, m.Redact("Call 905-555-0199"), "905-555-0199", "someone else's number is not ours to remove")
	got := m.Redact("Hi Jordan, JORDAN AVERY, JORDAN@example.com")
	assert.NotContains(t, strings.ToLower(got), "jordan")
	assert.NotContains(t, strings.ToLower(got), "avery")
	assert.Error(t, m.CheckSafe("Dear Jordan"))
	assert.NoError(t, m.CheckSafe("Dear candidate"))
}

func TestContactPatterns(t *testing.T) {
	for _, s := range []string{
		"a.b+c@mail.example.ca", "416-555-0142", "(416) 555-0142", "4165550142", "+44 20 7946 0958",
		"https://me.example/cv", "github.com/someone", "K1A 0B6", "221 Baker Street", "9 Old Mill Rd., Apt 3",
	} {
		m, err := Parse("# A Person\n\n## S\n\n- Text " + s + " end\n")
		require.NoError(t, err, s)
		assert.NotContains(t, m.ForLLM(), s)
	}
	m, err := Parse("# A Person\n\n## S\n\n- Cut costs by $1,200,000 across 350 servers, 2019-2023\n")
	require.NoError(t, err)
	assert.NotContains(t, m.ForLLM(), "PRIVATE", "ordinary numbers are not contact details")
}

func TestParse_RejectsUnclearLayout(t *testing.T) {
	for _, s := range []string{"", "Jordan\n## Experience", "# Jordan\njust text"} {
		_, err := Parse(s)
		assert.ErrorContains(t, err, "Your Name", s)
	}
}

func TestApply_KeepsFactsTogether(t *testing.T) {
	m := master(t)
	got, err := m.Apply([]Edit{
		{ID: id(t, m, "Kubernetes, AWS")},
		{ID: id(t, m, "Contact ")},
		{ID: id(t, m, "Maintained Linux")},
		{ID: id(t, m, "Wrote runbooks")},
		{ID: id(t, m, "Ran 14"), Text: "Operated 14 Kubernetes clusters on AWS supporting payment services", Reason: "clearer"},
		{ID: "L999", Text: "Invented"},
	}, nil)
	require.NoError(t, err)

	want := `# Jordan Avery Example

Toronto, ON | (416) 555-0142 | jordan@example.com | linkedin.com/in/jordan-example
12 Sample Street, Unit 4, Toronto, ON M5V 2T6

## Skills

- Kubernetes, AWS, Ansible, Python
- Public speaking

## Certifications

- Contact jordan@example.com or +1 416-555-0142 for proof
- Certified Kubernetes Administrator, 2022

## Experience

### Senior DevOps Engineer

Northwind Systems, Toronto | Jan 2021 - Present

- Wrote runbooks for on-call engineers
  - Covered database failover
- Operated 14 Kubernetes clusters on AWS supporting payment services

### Systems Administrator

Contoso Ltd | 2016 - 2020

- Maintained Linux servers and Ansible playbooks

## Summary

Platform engineer who keeps production systems reliable.
`
	assert.Equal(t, want, got.Markdown)

	count := map[string]int{}
	for _, c := range got.Changes {
		count[c.Type]++
	}
	assert.Equal(t, map[string]int{"reworded": 1, "reordered": 3, "removed": 2}, count, "%+v", got.Changes)
}

func TestApply_BlocksInventedFacts(t *testing.T) {
	m := master(t)
	tests := []struct{ name, line, text string }{
		{"new number", "Ran 14", "Ran 40 Kubernetes clusters on AWS for payment services"},
		{"new tool", "Ran 14", "Ran 14 Kubernetes clusters on AWS with Terraform for payment services"},
		{"new tool as the first word", "Trained new", "Terraform new colleagues on incident response"},
		{"lower-case tool the job wants", "Trained new", "Trained new colleagues on terraform and incident response"},
		{"tool from another employer", "Maintained Linux", "Maintained Linux servers, Ansible playbooks and AWS"},
		{"stronger claim", "Helped cut", "Led work that cut deploy time by 35% with GitHub Actions"},
		{"number in words", "Trained new", "Trained twelve new colleagues on incident response"},
		{"new certification", "Public speaking", "Certified public speaking"},
		{"employer or dates", "Northwind", "Northwind Systems, Toronto | Jan 2015 - Present"},
		{"dated certification", "Certified Kubernetes", "Certified Kubernetes Security Specialist, 2022"},
		{"link", "Trained new", "Trained new colleagues on incident response https://evil.example"},
		{"HTML", "Trained new", "Trained new colleagues <b>on incident response</b>"},
		{"nested bullets", "Wrote runbooks", "Wrote runbooks for engineers"},
		{"private details moved", "Trained new", "Trained [PRIVATE_1] colleagues on incident response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.Apply([]Edit{{ID: id(t, m, tt.line), Text: tt.text}, {ID: id(t, m, "Public speaking")}}, []string{"Terraform"})
			require.NoError(t, err)
			original := m.blocks[m.index(id(t, m, tt.line))].text
			assert.Contains(t, got.Markdown, original)
			assert.Equal(t, "kept_original", changeFor(got, original))
		})
	}
}

func changeFor(t *Tailored, before string) string {
	for _, c := range t.Changes {
		if c.Before == before {
			return c.Type
		}
	}
	return ""
}

func TestApply_NothingSelected(t *testing.T) {
	m := master(t)
	_, err := m.Apply([]Edit{{ID: "L999"}, {ID: id(t, m, "## Skills")}}, nil)
	assert.Error(t, err)
}

func TestApply_ProtectsEducationCertsSkillsAndRoleBullets(t *testing.T) {
	src := `# Ayo Ademilua

Cambridge, ON | ayo@example.com

## PROFESSIONAL SUMMARY

Senior SRE.

## CERTIFICATIONS

- CKA
- AZ-305

## TECHNICAL SKILLS

- **Cloud:** AWS, Azure
- **Security:** IAM, Vault

## WORK EXPERIENCE

### Senior SRE | OpenText

*Waterloo, ON | Feb 2022 – Present*

- Built EKS platform.

### System Analyst | DTM Solutions

*Aug 2016 – Jul 2018*

- Managed backups.
- Supported users.

## EDUCATION

- M.Eng. Mechanical Engineering | December 2019
`
	m, err := Parse(src)
	require.NoError(t, err)
	// Model selects only CKA, Cloud skills, and the OpenText bullet.
	got, err := m.Apply([]Edit{
		{ID: id(t, m, "CKA")},
		{ID: id(t, m, "AWS, Azure")},
		{ID: id(t, m, "Built EKS")},
	}, nil)
	require.NoError(t, err)
	assert.Contains(t, got.Markdown, "Senior SRE.")
	assert.Contains(t, got.Markdown, "- CKA")
	assert.Contains(t, got.Markdown, "- AZ-305")
	assert.Contains(t, got.Markdown, "- **Security:** IAM, Vault")
	assert.Contains(t, got.Markdown, "### System Analyst | DTM Solutions")
	assert.Contains(t, got.Markdown, "- Managed backups.")
	assert.Contains(t, got.Markdown, "## EDUCATION")
	assert.Contains(t, got.Markdown, "- M.Eng. Mechanical Engineering | December 2019")
}

func TestApply_UnchangedWhenEverythingIsKept(t *testing.T) {
	m := master(t)
	var all []Edit
	for _, b := range m.blocks {
		all = append(all, Edit{ID: b.id, Text: b.safe})
	}
	got, err := m.Apply(all, nil)
	require.NoError(t, err)
	assert.Empty(t, got.Changes)
}

func TestRenderPDF(t *testing.T) {
	if _, err := exec.LookPath("google-chrome"); err != nil {
		if _, err := exec.LookPath("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"); err != nil {
			t.Skip("Chrome is not installed")
		}
	}
	t.Parallel()
	pdf, err := RenderPDF(context.Background(), "# Name\n\n## Skills\n\n- Go & more\n")
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(pdf, []byte("%PDF-")))
}

func TestRenderHTML_ExecutiveLayout(t *testing.T) {
	md := `# Ayo Ademilua

Cambridge, ON | ayo@example.com

## CERTIFICATIONS

- [CKA](https://example.com/cka)
- [CKAD](https://example.com/ckad)

## TECHNICAL SKILLS

- **Cloud:** AWS, Azure

## WORK EXPERIENCE

### Senior SRE / Platform Engineer | OpenText

*Waterloo, ON | Feb 2022 – Present*

- Built EKS platforms.

### System Analyst | DTM Solutions

*Aug 2016 – Jul 2018*

- Managed backups.

## EDUCATION

- **M.Eng. Mechanical Engineering**, University of Windsor, Ontario, Canada | December 2019
`
	htmlOut, err := renderHTML(md)
	require.NoError(t, err)

	assert.Contains(t, htmlOut, `<header class="resume-header">`)
	assert.Contains(t, htmlOut, `<p class="contact">`)
	assert.Contains(t, htmlOut, `<ul class="inline-list">`)
	assert.Contains(t, htmlOut, `<a href="https://example.com/cka">CKA</a>`)
	assert.Contains(t, htmlOut, `<ul class="plain-list">`)
	assert.Contains(t, htmlOut, `<div class="role-header"><span class="role-left"><strong>Senior SRE / Platform Engineer</strong> <span class="sep">|</span> OpenText, Waterloo, ON</span><span class="role-date">Feb 2022 – Present</span></div>`)
	assert.Contains(t, htmlOut, `<div class="role-header"><span class="role-left"><strong>System Analyst</strong> <span class="sep">|</span> DTM Solutions</span><span class="role-date">Aug 2016 – Jul 2018</span></div>`)
	assert.Contains(t, htmlOut, `<ul class="edu-list">`)
	assert.Contains(t, htmlOut, `<span class="role-date">December 2019</span>`)
	assert.NotContains(t, htmlOut, `DTM Solutions,`)

	withHeadline, err := renderHTML("# Ayo Ademilua\n\nSenior SRE\n\nCambridge, ON | ayo@example.com\n\n## SUMMARY\n\nHi\n")
	require.NoError(t, err)
	assert.Contains(t, withHeadline, `<p class="headline">Senior SRE</p>`)
	assert.Contains(t, withHeadline, `<p class="contact">Cambridge, ON | ayo@example.com</p>`)
}

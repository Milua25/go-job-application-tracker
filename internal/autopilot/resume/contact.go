package resume

import (
	"regexp"
	"strings"
)

// Contact holds the details used to fill in application forms. They come from
// the resume header (optionally merged with resume/profile.yaml) and stay on
// this computer until a form is filled.
type Contact struct {
	FullName, FirstName, LastName string
	Email, Phone                  string
	LinkedIn, GitHub, Website     string

	Location, City, Province, Country         string
	CurrentCompany, CurrentTitle              string
	YearsExperience, NoticePeriod             string
	WorkAuthCanada, WorkAuthUS                string
	RequiresSponsorship                       string
	WillingToRelocate                         string
	ReferralSource, SalaryExpectation         string
	EEOOptOut                                 bool
}

var (
	emailPattern = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	linkPattern  = regexp.MustCompile(`(?i)\b(?:https?://|www\.|(?:[a-z]+\.)?(?:linkedin|github)\.com/)[^\s)>\]|]+`)
)

// Contact reads the details from the resume header. Missing ones are empty.
func (m *Master) Contact() Contact {
	first, rest, _ := strings.Cut(m.header, "\n")
	// "Jordan Example, P.Eng." is Jordan Example.
	name, _, _ := strings.Cut(strings.TrimPrefix(first, "# "), ",")
	words := strings.Fields(strings.Trim(name, " *_"))

	c := Contact{FullName: strings.Join(words, " "), Email: emailPattern.FindString(rest)}
	if n := len(words); n > 1 {
		c.FirstName, c.LastName = strings.Join(words[:n-1], " "), words[n-1]
	} else {
		c.FirstName = c.FullName
	}
	for _, p := range phonePatterns {
		if c.Phone = strings.TrimSpace(p.FindString(rest)); c.Phone != "" {
			break
		}
	}
	for _, l := range linkPattern.FindAllString(rest, -1) {
		l = strings.TrimRight(l, ".,;*_")
		if !strings.HasPrefix(strings.ToLower(l), "http") {
			l = "https://" + l
		}
		target := &c.Website
		switch low := strings.ToLower(l); {
		case strings.Contains(low, "linkedin.com/"):
			target = &c.LinkedIn
		case strings.Contains(low, "github.com/"):
			target = &c.GitHub
		}
		if *target == "" {
			*target = l
		}
	}
	return c
}

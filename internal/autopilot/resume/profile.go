package resume

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Profile holds optional local-only application defaults loaded from
// resume/profile.yaml. It is never sent to any LLM.
type Profile struct {
	FullName            string `yaml:"full_name"`
	FirstName           string `yaml:"first_name"`
	LastName            string `yaml:"last_name"`
	Email               string `yaml:"email"`
	Phone               string `yaml:"phone"`
	LinkedIn            string `yaml:"linkedin"`
	GitHub              string `yaml:"github"`
	Website             string `yaml:"website"`
	Location            string `yaml:"location"`
	City                string `yaml:"city"`
	Province            string `yaml:"province"`
	Country             string `yaml:"country"`
	CurrentCompany      string `yaml:"current_company"`
	CurrentTitle        string `yaml:"current_title"`
	YearsExperience     string `yaml:"years_experience"`
	WorkAuthCanada      string `yaml:"work_auth_canada"`
	WorkAuthUS          string `yaml:"work_auth_us"`
	RequiresSponsorship string `yaml:"requires_sponsorship"`
	WillingToRelocate   string `yaml:"willing_to_relocate"`
	ReferralSource      string `yaml:"referral_source"`
	SalaryExpectation   string `yaml:"salary_expectation"`
	EEOOptOut           bool   `yaml:"eeo_opt_out"`
	NoticePeriod        string `yaml:"notice_period"`
}

// LoadProfile reads a local YAML profile. A missing file is not an error and
// returns (nil, nil).
func LoadProfile(path string) (*Profile, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read profile: %w", err)
	}
	var p Profile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, x := range []struct {
		name string
		val  *string
	}{
		{"work_auth_canada", &p.WorkAuthCanada},
		{"work_auth_us", &p.WorkAuthUS},
		{"requires_sponsorship", &p.RequiresSponsorship},
		{"willing_to_relocate", &p.WillingToRelocate},
	} {
		v := strings.ToLower(strings.TrimSpace(*x.val))
		switch v {
		case "", "yes", "no":
			*x.val = v
		default:
			return nil, fmt.Errorf("%s: %s must be yes or no", path, x.name)
		}
	}
	return &p, nil
}

// MergeProfile overlays non-empty profile fields onto c.
func (c Contact) MergeProfile(p *Profile) Contact {
	if p == nil {
		return c
	}
	set := func(dst *string, v string) {
		if s := strings.TrimSpace(v); s != "" {
			*dst = s
		}
	}
	set(&c.FullName, p.FullName)
	if strings.TrimSpace(p.FullName) != "" && strings.TrimSpace(p.FirstName) == "" && strings.TrimSpace(p.LastName) == "" {
		words := strings.Fields(c.FullName)
		if n := len(words); n > 1 {
			c.FirstName, c.LastName = strings.Join(words[:n-1], " "), words[n-1]
		} else {
			c.FirstName, c.LastName = c.FullName, ""
		}
	}
	set(&c.FirstName, p.FirstName)
	set(&c.LastName, p.LastName)
	set(&c.Email, p.Email)
	set(&c.Phone, p.Phone)
	set(&c.LinkedIn, p.LinkedIn)
	set(&c.GitHub, p.GitHub)
	set(&c.Website, p.Website)
	set(&c.Location, p.Location)
	set(&c.City, p.City)
	set(&c.Province, p.Province)
	set(&c.Country, p.Country)
	if c.Location == "" {
		var parts []string
		for _, part := range []string{c.City, c.Province, c.Country} {
			if part != "" {
				parts = append(parts, part)
			}
		}
		c.Location = strings.Join(parts, ", ")
	}
	set(&c.CurrentCompany, p.CurrentCompany)
	set(&c.CurrentTitle, p.CurrentTitle)
	set(&c.YearsExperience, p.YearsExperience)
	set(&c.WorkAuthCanada, p.WorkAuthCanada)
	set(&c.WorkAuthUS, p.WorkAuthUS)
	set(&c.RequiresSponsorship, p.RequiresSponsorship)
	set(&c.WillingToRelocate, p.WillingToRelocate)
	set(&c.ReferralSource, p.ReferralSource)
	set(&c.SalaryExpectation, p.SalaryExpectation)
	if p.EEOOptOut {
		c.EEOOptOut = true
	}
	set(&c.NoticePeriod, p.NoticePeriod)
	return c
}

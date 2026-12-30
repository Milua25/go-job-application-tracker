// Package job holds the autopilot job model and the rules that apply to it.
package job

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

type DescriptionStatus string

const (
	DescriptionFull  DescriptionStatus = "full"
	DescriptionNeeds DescriptionStatus = "needs_description"
)

// minFullDescription is the length below which a description from an automated
// source is treated as a snippet. Real postings run to thousands of characters.
const minFullDescription = 500

var (
	ErrNotFound  = errors.New("job not found")
	ErrAmbiguous = errors.New("more than one job matches that ID; use more characters")
)

// Job is a job posting. Text fields come from third parties: treat them as
// data, never as instructions, and pass them through Printable before showing
// them in a terminal.
type Job struct {
	ID                  uuid.UUID `gorm:"type:uuid;primaryKey"`
	Source              string
	ExternalID          string
	Title               string
	Company             string
	Location            string
	IsRemote            bool
	URL                 string
	ApplyURL            string
	Publisher           string
	Description         string
	DescriptionStatus   DescriptionStatus
	DescriptionIsManual bool
	ContentHash         string
	Fingerprint         string
	PossibleDuplicateOf *uuid.UUID `gorm:"type:uuid"`
	PostedAt            *time.Time
	LastSeenAt          time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (Job) TableName() string { return "autopilot_jobs" }

type SaveResult int

const (
	Unchanged SaveResult = iota
	Created
	Updated
)

type Repository interface {
	// Save inserts the job, or refreshes the stored one with the same source
	// and external ID. It fills in the stored ID and any duplicate link.
	Save(ctx context.Context, j *Job) (SaveResult, error)
	// FindByIDPrefix looks a job up by the start of its ID.
	FindByIDPrefix(ctx context.Context, prefix string) (*Job, error)
	// SetDescription stores a description supplied by the user.
	SetDescription(ctx context.Context, id uuid.UUID, description string) (*Job, error)
	ListNeedingDescription(ctx context.Context) ([]*Job, error)
}

// Prepare cleans the text fields and sets everything derived from them.
func (j *Job) Prepare() {
	for _, f := range []*string{&j.Title, &j.Company, &j.Location, &j.Publisher} {
		*f = strings.Join(strings.Fields(clean(*f)), " ")
	}
	j.URL, j.ApplyURL = strings.TrimSpace(clean(j.URL)), strings.TrimSpace(clean(j.ApplyURL))
	j.Description = strings.TrimSpace(clean(j.Description))
	j.DescriptionStatus = descriptionStatus(j.Description, j.DescriptionIsManual)
	j.Fingerprint = fingerprint(j.Company, j.Title)
	j.ContentHash = hash(j.Title, j.Company, j.Location, j.Description)
}

func descriptionStatus(d string, manual bool) DescriptionStatus {
	if d == "" {
		return DescriptionNeeds
	}
	if manual {
		return DescriptionFull
	}
	if len([]rune(d)) < minFullDescription || strings.HasSuffix(d, "…") || strings.HasSuffix(d, "...") {
		return DescriptionNeeds
	}
	return DescriptionFull
}

var (
	nonAlnum      = regexp.MustCompile(`[^\p{L}\p{N}+#]+`)
	parenSuffix   = regexp.MustCompile(`\([^)]*\)`)
	legalSuffixes = map[string]bool{
		"inc": true, "ltd": true, "limited": true, "llc": true, "corp": true,
		"corporation": true, "co": true, "company": true, "ulc": true, "incorporated": true,
	}
	titleAliases  = map[string]string{"sr": "senior", "jr": "junior"}
	workModeWords = map[string]bool{"remote": true, "hybrid": true, "onsite": true}
)

// fingerprint identifies a likely-identical job across sources. It leaves out
// the location because sources write locations too differently to compare.
func fingerprint(company, title string) string {
	var c []string
	for _, w := range words(company) {
		if !legalSuffixes[w] {
			c = append(c, w)
		}
	}
	t := words(title)
	for i, w := range t {
		if full, ok := titleAliases[w]; ok {
			t[i] = full
		}
	}
	// Strip trailing work-mode words (e.g. "Senior DevOps Engineer - Remote").
	for len(t) > 1 {
		last := t[len(t)-1]
		if workModeWords[last] {
			t = t[:len(t)-1]
			continue
		}
		if len(t) > 2 && t[len(t)-2] == "on" && last == "site" {
			t = t[:len(t)-2]
			continue
		}
		break
	}
	if len(c) == 0 || len(t) == 0 {
		return ""
	}
	return hash(strings.Join(c, " "), strings.Join(t, " "))
}

// NormalizeLocationKey reduces a location string to its primary city/region key
// so formatting variants like "Toronto, ON" and "Toronto, ON, Ontario, Canada"
// compare equal.
func NormalizeLocationKey(loc string) string {
	s := strings.ToLower(parenSuffix.ReplaceAllString(loc, " "))
	primary, _, _ := strings.Cut(s, ",")
	return strings.Join(strings.Fields(primary), " ")
}

// NormalizeApplyURL strips fragments and common tracking query parameters so
// reposts pointing to the same application page compare equal.
func NormalizeApplyURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.Fragment = ""
	q := u.Query()
	for k := range q {
		l := strings.ToLower(k)
		if strings.HasPrefix(l, "utm_") || l == "gclid" || l == "fbclid" ||
			l == "gh_src" || l == "lever-source" || l == "ref" || l == "src" ||
			l == "source" || l == "trk" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// IsDuplicateOf reports whether candidate represents the same posting as existing.
func IsDuplicateOf(candidate, existing *Job) bool {
	if candidate == nil || existing == nil {
		return false
	}
	if candidate.Source == existing.Source && candidate.ExternalID == existing.ExternalID && candidate.ExternalID != "" {
		return false
	}
	if candidate.Fingerprint != "" && candidate.Fingerprint == existing.Fingerprint {
		if candidate.Source != existing.Source ||
			NormalizeLocationKey(candidate.Location) == NormalizeLocationKey(existing.Location) {
			return true
		}
	}
	if cu := NormalizeApplyURL(candidate.ApplyURL); cu != "" && cu == NormalizeApplyURL(existing.ApplyURL) {
		return true
	}
	if candidate.DescriptionStatus == DescriptionFull && existing.DescriptionStatus == DescriptionFull &&
		candidate.Description != "" && candidate.Description == existing.Description &&
		utf8.RuneCountInString(candidate.Description) >= minFullDescription {
		if candidate.Company == "" || existing.Company == "" ||
			strings.EqualFold(strings.TrimSpace(candidate.Company), strings.TrimSpace(existing.Company)) {
			return true
		}
	}
	return false
}

func words(s string) []string {
	return strings.Fields(nonAlnum.ReplaceAllString(strings.ToLower(s), " "))
}

func hash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// clean makes third-party text safe to store: PostgreSQL rejects NUL bytes
// and invalid UTF-8.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\x00", "")
}

// Printable removes control and invisible formatting characters, so a posting
// cannot send escape sequences to the terminal.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

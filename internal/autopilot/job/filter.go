package job

import (
	"regexp"
	"strings"
)

// Filter decides whether a job found by a search is relevant enough to save.
type Filter struct {
	title, seniority, location, remoteLocation []*regexp.Regexp
}

func NewFilter(title, seniority, location, remoteLocation []string) Filter {
	return Filter{
		title:          compile(title),
		seniority:      compile(seniority),
		location:       compile(location),
		remoteLocation: compile(remoteLocation),
	}
}

func (f Filter) Match(j *Job) bool {
	return matchAny(f.title, j.Title) && matchAny(f.seniority, j.Title) && f.matchLocation(j)
}

var (
	remoteWord = regexp.MustCompile(`(?i)\b(fully|100%|remote|work from home)\b`)
	hasLetter  = regexp.MustCompile(`\p{L}`)
)

func (f Filter) matchLocation(j *Job) bool {
	if matchAny(f.location, j.Location) {
		return true
	}
	if !j.IsRemote {
		return false
	}
	if matchAny(f.remoteLocation, j.Location) {
		return true
	}
	// "Remote" with no country says nothing about eligibility, so keep it.
	return !hasLetter.MatchString(remoteWord.ReplaceAllString(j.Location, ""))
}

// matchAny reports whether any term matches. No terms means no restriction.
func matchAny(terms []*regexp.Regexp, s string) bool {
	if len(terms) == 0 {
		return true
	}
	for _, t := range terms {
		if t.MatchString(s) {
			return true
		}
	}
	return false
}

func compile(terms []string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, t := range terms {
		w := strings.Fields(t)
		if len(w) == 0 {
			continue
		}
		for i := range w {
			w[i] = regexp.QuoteMeta(w[i])
		}
		// Words may be separated by punctuation: "London Ontario" matches "London, Ontario".
		p := `(?:^|[^\p{L}\p{N}])` + strings.Join(w, `[^\p{L}\p{N}]+`) + `(?:$|[^\p{L}\p{N}])`
		// Abbreviations such as ON must not match the word "on".
		if !(len(t) <= 3 && t == strings.ToUpper(t)) {
			p = `(?i)` + p
		}
		out = append(out, regexp.MustCompile(p))
	}
	return out
}

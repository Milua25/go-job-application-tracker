package resume

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Edit selects one line of the master resume, optionally reworded.
type Edit struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// Change is one difference between the master and a tailored resume.
type Change struct {
	Type   string `json:"type"` // reworded, removed, reordered or kept_original
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`
}

type Tailored struct {
	Markdown string
	Changes  []Change
}

// Apply builds a tailored resume from the edits. The edits come from a model,
// so nothing in them is trusted: lines are placed under their own headings,
// dates and headings are copied from the master, and any rewording that adds a
// fact is replaced by the original line. unmet lists skills the job wants and
// the resume lacks.
func (m *Master) Apply(edits []Edit, unmet []string) (*Tailored, error) {
	children := map[int][]int{} // heading index (-1 for none) to blocks, in new order
	text := map[int]string{}
	used := map[int]bool{}
	var changes []Change

	var include func(i int)
	include = func(i int) {
		if used[i] {
			return
		}
		b := m.blocks[i]
		if b.parent >= 0 {
			include(b.parent)
		}
		used[i], text[i] = true, b.text
		children[b.parent] = append(children[b.parent], i)
		if b.kind == heading {
			// A role must never appear without its employer and dates.
			for j, c := range m.blocks {
				if c.parent == i && c.kind == paragraph && c.locked() {
					include(j)
				}
			}
		}
	}

	reworded := map[int]bool{}
	for _, e := range edits {
		i := m.index(e.ID)
		if i < 0 {
			continue
		}
		include(i)
		b := m.blocks[i]
		after := normalizeEdit(b, e.Text)
		if reworded[i] || after == "" || after == strings.Join(strings.Fields(b.safe), " ") {
			continue
		}
		reworded[i] = true
		if b.kind == heading {
			continue
		}
		if why := m.reject(i, after, unmet); why != "" {
			changes = append(changes, Change{Type: "kept_original", Before: b.text, After: m.restore(after), Note: why})
			continue
		}
		text[i] = m.restore(after)
		changes = append(changes, Change{Type: "reworded", Before: b.text, After: text[i], Note: strings.TrimSpace(e.Reason)})
	}

	content := false
	for i := range used {
		content = content || m.blocks[i].kind != heading
	}
	if !content {
		return nil, errors.New("the model selected no resume content")
	}

	// Never drop core sections (summary, education, certifications, skills) or
	// leave a work-history role empty, even if the model omitted them.
	topSection := func(i int) string {
		cur := i
		for cur >= 0 {
			b := m.blocks[cur]
			if b.kind == heading && b.level == 2 {
				return strings.ToLower(strings.TrimSpace(strings.TrimLeft(b.text, "# ")))
			}
			cur = b.parent
		}
		return ""
	}
	for i := range m.blocks {
		if isProtectedSection(topSection(i)) {
			include(i)
		}
	}
	for i, b := range m.blocks {
		if b.kind != heading || b.level < 3 || !isExperienceSection(topSection(i)) {
			continue
		}
		include(i)
		hasBullet := false
		firstBullet := -1
		for j, c := range m.blocks {
			if c.parent == i && c.kind == bullet {
				if firstBullet < 0 {
					firstBullet = j
				}
				if used[j] {
					hasBullet = true
					break
				}
			}
		}
		if !hasBullet && firstBullet >= 0 {
			include(firstBullet)
		}
	}

	// Roles and degrees stay in the master's order, so the history stays chronological.
	for p, c := range children {
		if p >= 0 {
			slices.SortStableFunc(c, func(a, b int) int {
				ha, hb := m.blocks[a].kind == heading, m.blocks[b].kind == heading
				switch {
				case ha && hb:
					return a - b
				case ha:
					return 1
				case hb:
					return -1
				}
				return 0
			})
		}
		if !slices.IsSorted(c) {
			where := "sections"
			if p >= 0 {
				where = "lines under " + title(m.blocks[p].text)
			}
			var order []string
			for _, i := range c {
				order = append(order, title(text[i]))
			}
			changes = append(changes, Change{Type: "reordered", Before: where, After: strings.Join(order, " / ")})
		}
	}
	for i, b := range m.blocks {
		// A removed heading covers everything below it.
		if !used[i] && (b.parent < 0 || used[b.parent]) {
			note := ""
			if b.kind == heading {
				note = "with everything under it"
			}
			changes = append(changes, Change{Type: "removed", Before: b.text, Note: note})
		}
	}
	slices.SortStableFunc(changes, func(a, b Change) int { return strings.Compare(b.Type, a.Type) })

	var out strings.Builder
	out.WriteString(m.header + "\n")
	var write func(p int)
	write = func(p int) {
		prev := heading
		for _, i := range children[p] {
			b := m.blocks[i]
			if b.kind != bullet || prev != bullet {
				out.WriteString("\n")
			}
			out.WriteString(text[i] + "\n")
			prev = b.kind
			if b.kind == heading {
				write(i)
			}
		}
	}
	write(-1)
	return &Tailored{Markdown: out.String(), Changes: changes}, nil
}

func isProtectedSection(sec string) bool {
	return strings.Contains(sec, "summary") ||
		strings.Contains(sec, "education") ||
		strings.Contains(sec, "certification") ||
		strings.Contains(sec, "skill")
}

func isExperienceSection(sec string) bool {
	return strings.Contains(sec, "experience") || strings.Contains(sec, "work")
}

func title(s string) string {
	s, _, _ = strings.Cut(strings.TrimLeft(s, "#-*+ "), "\n")
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "..."
	}
	return s
}

// normalizeEdit reduces a proposed text to one line with the original's marker.
func normalizeEdit(b block, s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || b.kind != bullet {
		return s
	}
	marker := strings.Fields(b.text)[0]
	if f := strings.Fields(s); bulletLine.MatchString(s) && len(f) > 1 {
		s = strings.TrimSpace(strings.TrimPrefix(s, f[0]))
	}
	return marker + " " + s
}

var (
	token       = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}+#.]*`)
	placeholder = regexp.MustCompile(`\[PRIVATE_\d+\]`)
	markup      = regexp.MustCompile(`(?i)https?:|www\.|<[a-z/!]|\]\(`)

	// claims change what a sentence asserts even though they are ordinary words.
	claims = wordSet(`led lead leads leading managed manage manages managing directed headed owned own owner
		architected spearheaded founded mentored supervised certified certification certificate licensed expert
		expertise specialist award awarded winning degree bachelor bachelors master masters phd diploma
		sole solely single-handedly one two three four five six seven eight nine ten eleven twelve dozen dozens
		hundred hundreds thousand thousands million millions billion billions half double doubled triple tripled
		quadrupled percent year years month months senior principal`)
)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// reject returns why a rewording may not be used, or "" if it is acceptable.
// Facts must come from the same line or its headings: a tool used at one
// employer must not move to another.
func (m *Master) reject(i int, after string, unmet []string) string {
	b := m.blocks[i]
	if b.locked() {
		return "this line has dates or sub-points, so it must stay as written"
	}
	source := b.safe
	for p := b.parent; p >= 0; p = m.blocks[p].parent {
		source += "\n" + m.blocks[p].safe
	}
	for _, p := range placeholder.FindAllString(after, -1) {
		if !strings.Contains(b.safe, p) {
			return "it moves private details"
		}
	}
	if markup.MatchString(after) && !markup.MatchString(b.safe) {
		return "it adds a link or HTML"
	}

	known := map[string]bool{}
	for _, t := range token.FindAllString(source, -1) {
		known[normalizeToken(t)] = true
	}
	stripped := placeholder.ReplaceAllString(after, " ")
	for _, loc := range token.FindAllStringIndex(stripped, -1) {
		t := strings.TrimRight(stripped[loc[0]:loc[1]], ".")
		n := normalizeToken(t)
		if known[n] {
			continue
		}
		if claims[n] || looksLikeFact(t, sentenceStart(stripped[:loc[0]])) {
			return fmt.Sprintf("%q is not in the original line", t)
		}
	}
	for _, term := range unmet {
		if containsTerm(after, term) && !containsTerm(source, term) {
			return fmt.Sprintf("%q is not in the original line", strings.TrimSpace(term))
		}
	}
	return ""
}

func normalizeToken(t string) string { return strings.ToLower(strings.TrimRight(t, ".")) }

// looksLikeFact spots numbers and names (employers, tools, certifications).
func looksLikeFact(t string, first bool) bool {
	for i, r := range t {
		if unicode.IsDigit(r) || r == '+' || r == '#' || r == '.' {
			return true
		}
		if unicode.IsUpper(r) && (i > 0 || !first) {
			return true
		}
	}
	return false
}

func sentenceStart(before string) bool {
	before = strings.TrimRight(before, " *_\"'(")
	return before == "" || strings.ContainsAny(before[len(before)-1:], ".!?:-+*") && !strings.HasSuffix(before, "--")
}

func containsTerm(s, term string) bool {
	term = strings.TrimSpace(term)
	if term == "" {
		return false
	}
	re, err := regexp.Compile(`(?i)(?:^|[^\p{L}\p{N}])` + regexp.QuoteMeta(term) + `(?:$|[^\p{L}\p{N}])`)
	return err == nil && re.MatchString(s)
}

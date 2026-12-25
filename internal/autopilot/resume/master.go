// Package resume reads the master resume, keeps contact details out of what is
// sent to the LLM, and builds tailored versions that only contain its facts.
package resume

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

type kind int

const (
	heading kind = iota
	bullet
	paragraph
)

// block is one heading, top-level bullet or paragraph of the resume.
type block struct {
	id     string
	kind   kind
	level  int // headings only
	parent int // index of the enclosing heading, or -1
	text   string
	safe   string // text with contact details replaced by placeholders
}

// locked blocks must be used word for word. Lines with a year usually state
// an employer, role or degree with its dates. A bullet with nested bullets
// cannot be reworded without losing its layout.
func (b block) locked() bool {
	return b.kind == heading || year.MatchString(b.text) || nestedBullet.MatchString(b.text)
}

// Master is the parsed master resume.
type Master struct {
	Hash    string
	header  string // name and contact details; never sent anywhere
	blocks  []block
	secrets []secret
	phones  map[string]string // last ten digits to placeholder
	names   map[string]bool
}

type secret struct{ value, placeholder string }

var (
	year         = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	headingLine  = regexp.MustCompile(`^(#{1,6})\s+\S`)
	nestedBullet = regexp.MustCompile(`\n\s+([-*+]|\d+[.)])\s`)
	bulletLine   = regexp.MustCompile(`^([-*+]|\d+[.)])\s+\S`)

	phonePatterns = []*regexp.Regexp{
		regexp.MustCompile(`\+\d[\d\s().-]{7,}\d`),
		regexp.MustCompile(`(?:\b1[\s.-]?)?(?:\(\d{3}\)|\b\d{3})[\s.-]*\d{3}[\s.-]*\d{4}\b`),
	}
	contactPatterns = append([]*regexp.Regexp{
		regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`),
		regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s)>\]]+`),
		regexp.MustCompile(`(?i)\b(?:[a-z]+\.)?(?:linkedin|github|gitlab)\.com/[^\s)>\]|]+`),
		// Canadian postal codes and street addresses.
		regexp.MustCompile(`\b[A-Za-z]\d[A-Za-z][ -]?\d[A-Za-z]\d\b`),
		regexp.MustCompile(`(?i)\b\d{1,6}\s+(?:[a-z'.]+\s+){1,4}(?:street|st|avenue|ave|road|rd|drive|dr|boulevard|blvd|lane|ln|court|crt|crescent|cres|way|place|pl|terrace|parkway|pkwy)\b\.?(?:,?\s*(?:unit|apt|suite|#)\s*\w+)?`),
	}, phonePatterns...)
)

const layoutHelp = `it must start with "# Your Name" and your contact details, followed by sections that start with "## "`

func Load(path string) (*Master, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read master resume: %w", err)
	}
	m, err := Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

func Parse(src string) (*Master, error) {
	if !utf8.ValidString(src) {
		return nil, errors.New("not a UTF-8 text file")
	}
	src = strings.TrimPrefix(strings.ReplaceAll(src, "\r\n", "\n"), "\ufeff")
	sum := sha256.Sum256([]byte(src))
	m := &Master{Hash: hex.EncodeToString(sum[:])}

	lines := strings.Split(strings.TrimSpace(src), "\n")
	if !strings.HasPrefix(lines[0], "# ") {
		return nil, errors.New(layoutHelp)
	}
	body := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "## ") {
			body = i
			break
		}
	}
	if body < 0 {
		return nil, errors.New(layoutHelp)
	}
	m.header = strings.TrimSpace(strings.Join(lines[:body], "\n"))
	m.parseBlocks(lines[body:])
	m.findSecrets()
	for i := range m.blocks {
		m.blocks[i].safe = m.Redact(m.blocks[i].text)
	}
	if err := m.CheckSafe(m.ForLLM()); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Master) parseBlocks(lines []string) {
	var path []int // enclosing headings
	cur := -1      // block that continuation lines belong to
	add := func(b block) int {
		b.id = fmt.Sprintf("L%d", len(m.blocks)+1)
		b.parent = -1
		if len(path) > 0 {
			b.parent = path[len(path)-1]
		}
		m.blocks = append(m.blocks, b)
		return len(m.blocks) - 1
	}
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		switch h := headingLine.FindStringSubmatch(l); {
		case h != nil:
			level := len(h[1])
			for len(path) > 0 && m.blocks[path[len(path)-1]].level >= level {
				path = path[:len(path)-1]
			}
			path = append(path, add(block{kind: heading, level: level, text: l}))
			cur = -1
		case l == "":
			cur = -1
		case bulletLine.MatchString(l):
			cur = add(block{kind: bullet, text: l})
		case cur >= 0:
			m.blocks[cur].text += "\n" + l
		case strings.HasPrefix(l, " ") && len(m.blocks) > 0 && m.blocks[len(m.blocks)-1].kind == bullet:
			// Indented text after a blank line still belongs to the bullet.
			cur = len(m.blocks) - 1
			m.blocks[cur].text += "\n" + l
		default:
			cur = add(block{kind: paragraph, text: l})
		}
	}
}

// findSecrets collects every value that identifies or locates the person: the
// name and its parts, each item of the contact header, and anything in the
// body that looks like an email, phone number, link or address.
func (m *Master) findSecrets() {
	found := map[string]bool{}
	lines := strings.Split(m.header, "\n")
	name := strings.Trim(strings.TrimPrefix(lines[0], "# "), " *_")
	found[name] = true
	m.names = map[string]bool{name: true}
	for _, w := range strings.Fields(name) {
		if w = strings.Trim(w, ".,()"); utf8.RuneCountInString(w) > 2 {
			found[w], m.names[w] = true, true
		}
	}
	for _, l := range lines[1:] {
		for _, item := range regexp.MustCompile(`\s*[|•·]\s*|\s{2,}`).Split(l, -1) {
			item = strings.Trim(item, " *_-<>")
			if utf8.RuneCountInString(item) > 4 && len(strings.Fields(item)) <= 10 {
				found[item] = true
			}
		}
	}
	for _, text := range append([]string{m.header}, m.texts()...) {
		for _, p := range contactPatterns {
			for _, v := range p.FindAllString(text, -1) {
				found[strings.TrimSpace(v)] = true
			}
		}
	}
	delete(found, "")

	values := make([]string, 0, len(found))
	for v := range found {
		values = append(values, v)
	}
	// Longest first, so a full address is replaced before its parts.
	sort.Slice(values, func(i, j int) bool {
		if len(values[i]) != len(values[j]) {
			return len(values[i]) > len(values[j])
		}
		return values[i] < values[j]
	})
	m.phones = map[string]string{}
	for i, v := range values {
		x := secret{value: v, placeholder: fmt.Sprintf("[PRIVATE_%d]", i+1)}
		m.secrets = append(m.secrets, x)
		for _, p := range phonePatterns {
			for _, n := range p.FindAllString(v, -1) {
				m.phones[phoneKey(n)] = x.placeholder
			}
		}
	}
}

func (m *Master) texts() []string {
	out := make([]string, len(m.blocks))
	for i, b := range m.blocks {
		out[i] = b.text
	}
	return out
}

// phoneKey makes differently written copies of one phone number equal.
func phoneKey(s string) string {
	d := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
	return d[max(0, len(d)-10):]
}

func (m *Master) pattern(v string) *regexp.Regexp {
	p := regexp.QuoteMeta(v)
	if m.names[v] {
		// "Will" is a name but "will" is not, so only add the all-caps form.
		p = `(?:` + p + `|` + regexp.QuoteMeta(strings.ToUpper(v)) + `)`
	}
	if regexp.MustCompile(`^\w`).MatchString(v) {
		p = `\b` + p
	}
	if regexp.MustCompile(`\w$`).MatchString(v) {
		p += `\b`
	}
	if strings.ContainsAny(v, "@/.") {
		p = `(?i)` + p
	}
	return regexp.MustCompile(p)
}

// Redact replaces the person's details with placeholders.
func (m *Master) Redact(s string) string {
	for _, x := range m.secrets {
		s = m.pattern(x.value).ReplaceAllLiteralString(s, x.placeholder)
	}
	for _, p := range phonePatterns {
		s = p.ReplaceAllStringFunc(s, func(n string) string {
			if ph, ok := m.phones[phoneKey(n)]; ok {
				return ph
			}
			return n
		})
	}
	return s
}

func (m *Master) restore(s string) string {
	for _, x := range m.secrets {
		s = strings.ReplaceAll(s, x.placeholder, x.value)
	}
	return s
}

var errUnsafe = errors.New("contact details were still present after removal, so nothing was sent")

// CheckSafe is the last check before text leaves the machine.
func (m *Master) CheckSafe(s string) error {
	for _, x := range m.secrets {
		if m.pattern(x.value).MatchString(s) {
			return errUnsafe
		}
	}
	for _, p := range phonePatterns {
		for _, n := range p.FindAllString(s, -1) {
			if _, ok := m.phones[phoneKey(n)]; ok {
				return errUnsafe
			}
		}
	}
	return nil
}

// ForLLM returns the resume without its header, one numbered line per block.
func (m *Master) ForLLM() string {
	var b strings.Builder
	for _, x := range m.blocks {
		mark := ""
		if x.locked() {
			mark = " (fixed)"
		}
		fmt.Fprintf(&b, "[%s]%s %s\n", x.id, mark, x.safe)
	}
	return b.String()
}

// HasID reports whether id names a line of the resume.
func (m *Master) HasID(id string) bool { return m.index(id) >= 0 }

func (m *Master) index(id string) int {
	for i := range m.blocks {
		if m.blocks[i].id == id {
			return i
		}
	}
	return -1
}

package style

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

var ansiCSI = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// Column configures one column of a Table.
type Column struct {
	Header   string
	Right    bool
	MaxWidth int
}

// Truncate trims s to at most max runes, appending "..." when shortened.
func Truncate(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}

func visibleLen(s string) int {
	return utf8.RuneCountInString(ansiCSI.ReplaceAllString(s, ""))
}

// Table formats aligned text columns that ignore ANSI color codes when padding.
type Table struct {
	Cols          []Column
	Widths        []int
	Color         Palette
	headerWritten bool
}

// NewTable creates a Table sized to fit its column headers.
func NewTable(cols []Column, color Palette) *Table {
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = visibleLen(c.Header)
	}
	return &Table{Cols: cols, Widths: widths, Color: color}
}

// Fit expands column widths to accommodate every cell in rows.
func (t *Table) Fit(rows [][]string) {
	for _, row := range rows {
		for i := 0; i < len(t.Cols) && i < len(row); i++ {
			if n := visibleLen(row[i]); n > t.Widths[i] {
				t.Widths[i] = n
			}
		}
	}
}

// WriteHeader writes the header and underline rows once.
func (t *Table) WriteHeader(w io.Writer) {
	if t.headerWritten {
		return
	}
	t.headerWritten = true

	headers := make([]string, len(t.Cols))
	rules := make([]string, len(t.Cols))
	for i, c := range t.Cols {
		headers[i] = t.Color.Bold(c.Header)
		rules[i] = t.Color.Dim(strings.Repeat("-", t.Widths[i]))
	}
	t.writeCells(w, headers)
	t.writeCells(w, rules)
}

// WriteRow writes a single row, emitting the header lazily on the first row.
func (t *Table) WriteRow(w io.Writer, cells []string) {
	t.WriteHeader(w)
	t.writeCells(w, cells)
}

// Render fits widths to rows and writes the table. It writes nothing for empty rows.
func (t *Table) Render(w io.Writer, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	t.Fit(rows)
	for _, row := range rows {
		t.WriteRow(w, row)
	}
}

func (t *Table) writeCells(w io.Writer, cells []string) {
	var b strings.Builder
	for i, c := range t.Cols {
		if i > 0 {
			b.WriteString("  ")
		}
		cell := ""
		if i < len(cells) {
			cell = cells[i]
		}
		pad := t.Widths[i] - visibleLen(cell)
		if pad < 0 {
			pad = 0
		}
		last := i == len(t.Cols)-1
		if c.Right {
			b.WriteString(strings.Repeat(" ", pad))
			b.WriteString(cell)
		} else {
			b.WriteString(cell)
			if !last {
				b.WriteString(strings.Repeat(" ", pad))
			}
		}
	}
	fmt.Fprintln(w, b.String())
}

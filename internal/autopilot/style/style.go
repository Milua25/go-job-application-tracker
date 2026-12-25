// Package style adds color to terminal output.
package style

import (
	"io"
	"os"
)

// weakMargin is how far below the threshold a score can be before it is red.
const weakMargin = 20

// Palette colors text when it is true and returns it unchanged when false.
type Palette bool

// For returns a palette for w. Color is used only on a terminal, so files and
// scheduled logs stay plain, and never when NO_COLOR is set (no-color.org).
func For(w io.Writer) Palette {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	info, err := f.Stat()
	return Palette(err == nil && info.Mode()&os.ModeCharDevice != 0)
}

func (p Palette) wrap(code, s string) string {
	if !p || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p Palette) Bold(s string) string   { return p.wrap("1", s) }
func (p Palette) Dim(s string) string    { return p.wrap("2", s) }
func (p Palette) Red(s string) string    { return p.wrap("31", s) }
func (p Palette) Green(s string) string  { return p.wrap("32", s) }
func (p Palette) Yellow(s string) string { return p.wrap("33", s) }

// Score colors s green when score reaches the threshold, yellow when it is
// close and red when it is not.
func (p Palette) Score(s string, score, threshold int) string {
	switch {
	case score >= threshold:
		return p.Green(s)
	case score >= threshold-weakMargin:
		return p.Yellow(s)
	default:
		return p.Red(s)
	}
}

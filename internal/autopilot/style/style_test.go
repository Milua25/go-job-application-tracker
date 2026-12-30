package style_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFor_PlainWhenNotATerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	assert.False(t, bool(style.For(&bytes.Buffer{})))

	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	require.NoError(t, err)
	defer f.Close()
	assert.False(t, bool(style.For(f)))
}

func TestFor_RespectsNoColor(t *testing.T) {
	// The null device is a character device, like a terminal.
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer f.Close()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	assert.True(t, bool(style.For(f)))
	t.Setenv("NO_COLOR", "1")
	assert.False(t, bool(style.For(f)))
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	assert.False(t, bool(style.For(f)))
}

func TestScore(t *testing.T) {
	p := style.Palette(true)
	assert.Equal(t, "\x1b[32m70\x1b[0m", p.Score("70", 70, 70))
	assert.Equal(t, "\x1b[33m50\x1b[0m", p.Score("50", 50, 70))
	assert.Equal(t, "\x1b[31m49\x1b[0m", p.Score("49", 49, 70))
	assert.Equal(t, "70", style.Palette(false).Score("70", 70, 70))
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "short", style.Truncate("short", 10))
	assert.Equal(t, "hello...", style.Truncate("hello world", 8))
	assert.Equal(t, "ab", style.Truncate("abcdef", 2))
	assert.Equal(t, "a…cdef", style.Truncate("a…cdef", 6))
	assert.Equal(t, "a…...", style.Truncate("a…cdef", 5))
}

func TestTable_RenderPlainAndColored(t *testing.T) {
	var plain bytes.Buffer
	style.NewTable([]style.Column{
		{Header: "SCORE", Right: true},
		{Header: "TITLE"},
		{Header: "NOTE"},
	}, false).Render(&plain, [][]string{
		{"80", "SRE", "ok"},
		{"7", "Platform Engineer", "longer"},
	})
	expected := "" +
		"SCORE  TITLE              NOTE\n" +
		"-----  -----------------  ------\n" +
		"   80  SRE                ok\n" +
		"    7  Platform Engineer  longer\n"
	assert.Equal(t, expected, plain.String())

	var colored bytes.Buffer
	p := style.Palette(true)
	style.NewTable([]style.Column{
		{Header: "SCORE", Right: true},
		{Header: "TITLE"},
	}, p).Render(&colored, [][]string{
		{p.Green("80"), "SRE"},
		{p.Red("7"), "Platform"},
	})
	lines := bytes.Split(bytes.TrimSuffix(colored.Bytes(), []byte("\n")), []byte("\n"))
	require.Len(t, lines, 4)
	assert.Equal(t, "   \x1b[32m80\x1b[0m  SRE", string(lines[2]))
	assert.Equal(t, "    \x1b[31m7\x1b[0m  Platform", string(lines[3]))

	var empty bytes.Buffer
	style.NewTable([]style.Column{{Header: "ID"}}, false).Render(&empty, nil)
	assert.Empty(t, empty.String())
}

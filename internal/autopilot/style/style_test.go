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

package settings_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, yaml, env string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600))
	if env != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600))
	}
	return filepath.Join(dir, "config.yaml")
}

func TestLoad_ShippedConfigIsValid(t *testing.T) {
	raw, err := os.ReadFile("../../../config.yaml")
	require.NoError(t, err)
	s, err := settings.Load(write(t, string(raw), ""))
	require.NoError(t, err)
	assert.Equal(t, "ca", s.Sources.JSearch.Country)
	assert.Contains(t, s.Filter.LocationAny, "ON", "ON must stay a string, not a YAML boolean")
}

func TestLoad_ReadsEnvNextToConfig(t *testing.T) {
	os.Unsetenv("JSEARCH_API_KEY")
	t.Cleanup(func() { os.Unsetenv("JSEARCH_API_KEY") })
	s, err := settings.Load(write(t, "search: {roles: [a]}", "JSEARCH_API_KEY=k\n"))
	require.NoError(t, err)
	assert.Equal(t, "k", s.JSearchAPIKey)
}

func TestLoad_DoesNotLeakABadEnvFile(t *testing.T) {
	_, err := settings.Load(write(t, "search: {roles: [a]}", "THIS IS s3cret\n"))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cret")
}

func TestLoad_RejectsMistakes(t *testing.T) {
	_, err := settings.Load(write(t, "serach: {}", ""))
	assert.Error(t, err, "unknown key")
	_, err = settings.Load(write(t, "sources: {jsearch: {enabled: true, country: ca, date_posted: yesterday, pages_per_search: 1}}", ""))
	assert.ErrorContains(t, err, "date_posted")
}

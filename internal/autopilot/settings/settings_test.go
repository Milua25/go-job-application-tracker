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
	assert.Equal(t, "openai", s.Match.Provider)
	assert.NotEmpty(t, s.Match.Model)
	assert.Equal(t, "~/.autopilot-chrome", s.Browser.ProfileDir)
}

func TestLoad_BrowserProfileDirOverride(t *testing.T) {
	s, err := settings.Load(write(t, "search: {roles: [a]}", ""))
	require.NoError(t, err)
	assert.Equal(t, "~/.autopilot-chrome", s.Browser.ProfileDir)
	assert.True(t, s.Browser.AutoDraft)
	assert.Equal(t, 48271, s.Browser.BridgePort)

	s, err = settings.Load(write(t, `browser: {profile_dir: "", auto_draft: false, bridge_port: 0}`, ""))
	require.NoError(t, err)
	assert.Equal(t, "", s.Browser.ProfileDir)
	assert.False(t, s.Browser.AutoDraft)
	assert.Equal(t, 0, s.Browser.BridgePort)

	_, err = settings.Load(write(t, `browser: {bridge_port: 70000}`, ""))
	assert.ErrorContains(t, err, "bridge_port")
}

func TestLoad_ReadsEnvNextToConfig(t *testing.T) {
	os.Unsetenv("JSEARCH_API_KEY")
	os.Unsetenv("OPENAI_API_KEY")
	t.Cleanup(func() {
		os.Unsetenv("JSEARCH_API_KEY")
		os.Unsetenv("OPENAI_API_KEY")
	})
	s, err := settings.Load(write(t, "search: {roles: [a]}", "JSEARCH_API_KEY=k\nOPENAI_API_KEY=sk-test\n"))
	require.NoError(t, err)
	assert.Equal(t, "k", s.JSearchAPIKey)
	assert.Equal(t, "sk-test", s.OpenAIAPIKey)
}

func TestLoad_ProviderAndModelDefaults(t *testing.T) {
	s, err := settings.Load(write(t, "search: {roles: [a]}", ""))
	require.NoError(t, err)
	assert.Equal(t, "openai", s.Match.Provider)
	assert.Equal(t, "gpt-5.2-codex", s.Match.Model)

	s, err = settings.Load(write(t, "match: {model: claude-sonnet-5-6}", ""))
	require.NoError(t, err)
	assert.Equal(t, "anthropic", s.Match.Provider)
	assert.Equal(t, "claude-sonnet-5-6", s.Match.Model)

	s, err = settings.Load(write(t, "match: {provider: anthropic}", ""))
	require.NoError(t, err)
	assert.Equal(t, "anthropic", s.Match.Provider)
	assert.Equal(t, "claude-opus-5-6", s.Match.Model)
}

func TestLoad_EffortValidationPerProvider(t *testing.T) {
	_, err := settings.Load(write(t, "match: {provider: openai, effort: max}", ""))
	assert.ErrorContains(t, err, "match.effort for openai")

	_, err = settings.Load(write(t, "match: {provider: openai, effort: xhigh}", ""))
	assert.NoError(t, err)

	_, err = settings.Load(write(t, "match: {provider: anthropic, effort: none}", ""))
	assert.ErrorContains(t, err, "match.effort for anthropic")

	_, err = settings.Load(write(t, "match: {provider: anthropic, effort: max}", ""))
	assert.NoError(t, err)

	_, err = settings.Load(write(t, "match: {provider: gemini}", ""))
	assert.ErrorContains(t, err, "match.provider")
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
	_, err = settings.Load(write(t, "sources: {adzuna: {enabled: true, country: canada}}", ""))
	assert.ErrorContains(t, err, "adzuna.country")
	_, err = settings.Load(write(t, "sources: {workday: [evil.example/jobs]}", ""))
	assert.ErrorContains(t, err, "myworkdayjobs.com")
}

func TestLoad_AdzunaEnvKeys(t *testing.T) {
	os.Unsetenv("ADZUNA_APP_ID")
	os.Unsetenv("ADZUNA_APP_KEY")
	t.Cleanup(func() {
		os.Unsetenv("ADZUNA_APP_ID")
		os.Unsetenv("ADZUNA_APP_KEY")
	})
	s, err := settings.Load(write(t, "sources: {adzuna: {enabled: true}}", "ADZUNA_APP_ID=myid\nADZUNA_APP_KEY=mykey\n"))
	require.NoError(t, err)
	assert.Equal(t, "myid", s.AdzunaAppID)
	assert.Equal(t, "mykey", s.AdzunaAppKey)
}

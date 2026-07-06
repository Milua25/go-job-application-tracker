package config_test

import (
	"os"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setRequiredSecrets(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET_KEY", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	t.Setenv("SESSION_SECRET", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	t.Setenv("CSRF_SECRET", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
}

func TestLoadConfig_RejectsMissingAdminPassword(t *testing.T) {
	setRequiredSecrets(t)
	os.Unsetenv("ADMIN_PASSWORD")

	_, err := config.LoadConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ADMIN_PASSWORD")
}

func TestLoadConfig_RejectsWeakAdminPassword(t *testing.T) {
	setRequiredSecrets(t)
	t.Setenv("ADMIN_PASSWORD", "weakpassword")

	_, err := config.LoadConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ADMIN_PASSWORD")
}

func TestLoadConfig_RejectsShortAdminPassword(t *testing.T) {
	setRequiredSecrets(t)
	t.Setenv("ADMIN_PASSWORD", "Sh0rt!")

	_, err := config.LoadConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ADMIN_PASSWORD")
}

func TestLoadConfig_AcceptsStrongAdminPassword(t *testing.T) {
	setRequiredSecrets(t)
	t.Setenv("ADMIN_PASSWORD", "Str0ng!AdminPass")

	cfg, err := config.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "Str0ng!AdminPass", cfg.Admin.Password)
}

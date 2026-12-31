package resume

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadProfile_MissingReturnsNil(t *testing.T) {
	p, err := LoadProfile(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)
	assert.Nil(t, p)

	p, err = LoadProfile("")
	require.NoError(t, err)
	assert.Nil(t, p)
}

func TestLoadProfile_ValidAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.yaml")
	content := `
full_name: Ayo Ademilua
phone: "416-555-0100"
city: Cambridge
province: Ontario
country: Canada
current_company: OpenText
work_auth_canada: Yes
work_auth_us: "NO"
requires_sponsorship: no
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	p, err := LoadProfile(path)
	require.NoError(t, err)
	require.NotNil(t, p)
	assert.Equal(t, "yes", p.WorkAuthCanada)
	assert.Equal(t, "no", p.WorkAuthUS)
	assert.Equal(t, "no", p.RequiresSponsorship)

	badUnknown := filepath.Join(dir, "unknown.yaml")
	require.NoError(t, os.WriteFile(badUnknown, []byte("phoen: 123\n"), 0o600))
	_, err = LoadProfile(badUnknown)
	assert.Error(t, err)

	badBool := filepath.Join(dir, "badbool.yaml")
	require.NoError(t, os.WriteFile(badBool, []byte("work_auth_canada: maybe\n"), 0o600))
	_, err = LoadProfile(badBool)
	assert.ErrorContains(t, err, "work_auth_canada")

	badRelocate := filepath.Join(dir, "badrelocate.yaml")
	require.NoError(t, os.WriteFile(badRelocate, []byte("willing_to_relocate: maybe\n"), 0o600))
	_, err = LoadProfile(badRelocate)
	assert.ErrorContains(t, err, "willing_to_relocate")
}

func TestMergeProfile(t *testing.T) {
	base := Contact{FullName: "Old Name", FirstName: "Old", LastName: "Name", Email: "old@example.com"}
	assert.Equal(t, base, base.MergeProfile(nil))

	merged := base.MergeProfile(&Profile{
		FullName:            "Ayo Ademilua",
		Phone:               "416-555-0100",
		City:                "Cambridge",
		Province:            "Ontario",
		Country:             "Canada",
		CurrentCompany:      "OpenText",
		WorkAuthCanada:      "yes",
		RequiresSponsorship: "no",
		WillingToRelocate:   "yes",
		ReferralSource:      "Online job board",
		SalaryExpectation:   "$180,000 CAD",
		EEOOptOut:           true,
	})
	assert.Equal(t, "Ayo Ademilua", merged.FullName)
	assert.Equal(t, "Ayo", merged.FirstName)
	assert.Equal(t, "Ademilua", merged.LastName)
	assert.Equal(t, "old@example.com", merged.Email)
	assert.Equal(t, "416-555-0100", merged.Phone)
	assert.Equal(t, "Cambridge, Ontario, Canada", merged.Location)
	assert.Equal(t, "OpenText", merged.CurrentCompany)
	assert.Equal(t, "yes", merged.WorkAuthCanada)
	assert.Equal(t, "no", merged.RequiresSponsorship)
	assert.Equal(t, "yes", merged.WillingToRelocate)
	assert.Equal(t, "Online job board", merged.ReferralSource)
	assert.Equal(t, "$180,000 CAD", merged.SalaryExpectation)
	assert.True(t, merged.EEOOptOut)
}

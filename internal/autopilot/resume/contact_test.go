package resume_test

import (
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContact(t *testing.T) {
	m, err := resume.Load("testdata/master.md")
	require.NoError(t, err)
	assert.Equal(t, resume.Contact{
		FullName: "Jordan Avery Example", FirstName: "Jordan Avery", LastName: "Example",
		Email: "jordan@example.com", Phone: "(416) 555-0142", LinkedIn: "https://linkedin.com/in/jordan-example",
	}, m.Contact())

	m, err = resume.Parse("# **Sam Lee**, P.Eng.\n+1 416 555 0199 • [LinkedIn](https://www.linkedin.com/in/sam) • github.com/sam • https://sam.example.\n\n## Work\n\nDid things.")
	require.NoError(t, err)
	assert.Equal(t, resume.Contact{
		FullName: "Sam Lee", FirstName: "Sam", LastName: "Lee", Phone: "+1 416 555 0199",
		LinkedIn: "https://www.linkedin.com/in/sam", GitHub: "https://github.com/sam", Website: "https://sam.example",
	}, m.Contact())
}

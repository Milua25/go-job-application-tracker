package store_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/Milua25/go-job-application-tracker/internal/repository/sqlconnect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newStore needs a migrated database in AUTOPILOT_TEST_DSN. Everything a test
// writes is rolled back.
func newStore(t *testing.T) *store.JobStore {
	t.Helper()
	return store.NewJobStore(newTx(t))
}

func newTx(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("AUTOPILOT_TEST_DSN")
	if dsn == "" {
		t.Skip("AUTOPILOT_TEST_DSN is not set")
	}
	db, err := sqlconnect.ConnectToPgDB(dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() {
		tx.Rollback()
		closeDB(db)
	})
	return tx
}

func closeDB(db *gorm.DB) {
	if s, err := db.DB(); err == nil {
		_ = s.Close()
	}
}

var full = strings.Repeat("Run Kubernetes clusters. ", 40)

func posting(source, id, location, description string) *job.Job {
	return &job.Job{Source: source, ExternalID: id, Title: "Senior SRE", Company: "Store Test " + "Acme",
		Location: location, Description: description}
}

func TestSave_DeduplicatesBySourceAndID(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	require.True(t, s.Ready(ctx))

	a := posting("t1", "1", "Toronto", full)
	res, err := s.Save(ctx, a)
	require.NoError(t, err)
	assert.Equal(t, job.Created, res)

	again := posting("t1", "1", "Toronto", full)
	res, err = s.Save(ctx, again)
	require.NoError(t, err)
	assert.Equal(t, job.Unchanged, res)
	assert.Equal(t, a.ID, again.ID)

	res, err = s.Save(ctx, posting("t1", "1", "Toronto", full+"Now with Go."))
	require.NoError(t, err)
	assert.Equal(t, job.Updated, res)
}

func TestSave_FlagsLikelyDuplicates(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	a := posting("t1", "1", "Toronto", full)
	b := posting("t2", "9", "Toronto, ON", full)
	c := posting("t1", "2", "Ottawa", full)
	d := posting("t1", "3", "toronto", full)
	for _, j := range []*job.Job{a, b, c, d} {
		_, err := s.Save(ctx, j)
		require.NoError(t, err)
	}
	assert.Nil(t, a.PossibleDuplicateOf)
	assert.Equal(t, &a.ID, b.PossibleDuplicateOf, "same job on another source")
	assert.Nil(t, c.PossibleDuplicateOf, "another city on the same source is another opening")
	assert.Equal(t, &a.ID, d.PossibleDuplicateOf, "reposted under a new ID")
}

func TestSetDescription_SurvivesTheNextFind(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	j := posting("t1", "1", "Toronto", "snippet")
	_, err := s.Save(ctx, j)
	require.NoError(t, err)
	needs, err := s.ListNeedingDescription(ctx)
	require.NoError(t, err)
	assert.Contains(t, ids(needs), j.ID)

	found, err := s.FindByIDPrefix(ctx, strings.ToUpper(j.ID.String()[:13]))
	require.NoError(t, err)
	_, err = s.SetDescription(ctx, found.ID, "the text I pasted")
	require.NoError(t, err)

	refetched := posting("t1", "1", "Toronto", full)
	res, err := s.Save(ctx, refetched)
	require.NoError(t, err)
	assert.Equal(t, job.Unchanged, res)
	assert.Equal(t, "the text I pasted", refetched.Description)
	assert.Equal(t, job.DescriptionFull, refetched.DescriptionStatus)
}

func TestSave_KeepsFullTextOverASnippet(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	_, err := s.Save(ctx, posting("t1", "1", "Toronto", full))
	require.NoError(t, err)
	j := posting("t1", "1", "Toronto", "snippet")
	res, err := s.Save(ctx, j)
	require.NoError(t, err)
	assert.Equal(t, job.Unchanged, res)
	assert.Equal(t, job.DescriptionFull, j.DescriptionStatus)
}

func TestFindByIDPrefix_NotFound(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	for _, id := range []string{"", "%", "zzzz", uuid.NewString()} {
		_, err := s.FindByIDPrefix(ctx, id)
		assert.ErrorIs(t, err, job.ErrNotFound, id)
	}
}

func ids(jobs []*job.Job) []uuid.UUID {
	var out []uuid.UUID
	for _, j := range jobs {
		out = append(out, j.ID)
	}
	return out
}

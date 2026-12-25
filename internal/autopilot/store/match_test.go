package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchStore(t *testing.T) {
	tx, ctx := newTx(t), context.Background()
	jobs, s := store.NewJobStore(tx), store.NewMatchStore(tx)
	require.True(t, s.Ready(ctx))
	hash := strings.Repeat("a", 64)

	_, before, err := s.ListUnscored(ctx, hash, 1)
	require.NoError(t, err)

	first := posting("t1", "1", "Toronto", full)
	dup := posting("t2", "1", "Toronto", full)
	snippet := &job.Job{Source: "t1", ExternalID: "2", Title: "Snippet SRE", Company: "Store Test B", Description: "short"}
	fullCopy := &job.Job{Source: "t2", ExternalID: "2", Title: "Snippet SRE", Company: "Store Test B", Description: full}
	for _, j := range []*job.Job{first, dup, snippet, fullCopy} {
		_, err := jobs.Save(ctx, j)
		require.NoError(t, err)
	}

	list, total, err := s.ListUnscored(ctx, hash, 1000)
	require.NoError(t, err)
	assert.Equal(t, before+2, total)
	got := ids(list)
	assert.Contains(t, got, first.ID)
	assert.NotContains(t, got, dup.ID, "the original is scored instead")
	assert.NotContains(t, got, snippet.ID)
	assert.Contains(t, got, fullCopy.ID, "a full copy of a snippet must be scored")

	m := &match.Match{ID: uuid.New(), JobID: first.ID, JobHash: first.ContentHash, ResumeHash: hash, Model: "m", Score: 80,
		Reasons: []string{"r"}, Requirements: []llm.Requirement{{Text: "Go", Status: llm.Met}}}
	require.NoError(t, s.SaveMatch(ctx, m))
	_, total, err = s.ListUnscored(ctx, hash, 1000)
	require.NoError(t, err)
	assert.Equal(t, before+1, total, "scored jobs are skipped")
	_, total, err = s.ListUnscored(ctx, strings.Repeat("b", 64), 1000)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, before+2, "a changed resume scores jobs again")

	incomplete, err := s.ListIncomplete(ctx, hash, 70)
	require.NoError(t, err)
	require.Len(t, incomplete, 1)
	assert.Equal(t, "Go", incomplete[0].Requirements[0].Text)
	low, err := s.ListIncomplete(ctx, hash, 81)
	require.NoError(t, err)
	assert.Empty(t, low)

	m.ResumeMDPath, m.ResumePDFPath = "a.md", "a.pdf"
	m.Changes = []resume.Change{{Type: "removed", Before: "x"}}
	require.NoError(t, s.SaveMatch(ctx, m))
	incomplete, err = s.ListIncomplete(ctx, hash, 70)
	require.NoError(t, err)
	assert.Empty(t, incomplete)

	changed := posting("t1", "1", "Toronto", full+" New duty.")
	_, err = jobs.Save(ctx, changed)
	require.NoError(t, err)
	list, _, err = s.ListUnscored(ctx, hash, 1000)
	require.NoError(t, err)
	assert.Contains(t, ids(list), first.ID, "a changed posting is scored again")
}

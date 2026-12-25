package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/llm"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/review"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/store"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewStore(t *testing.T) {
	tx, ctx := newTx(t), context.Background()
	jobs, s := store.NewJobStore(tx), store.NewReviewStore(tx)
	require.True(t, s.Ready(ctx))

	user := uuid.New()
	require.NoError(t, tx.Exec(`INSERT INTO users (id, email, password_hash, first_name, last_name)
		VALUES (?, 'Review.Test@example.com', 'x', 'A', 'B')`, user).Error)
	got, err := s.FindUser(ctx, "review.test@EXAMPLE.com")
	require.NoError(t, err)
	assert.Equal(t, user, got)
	_, err = s.FindUser(ctx, "nobody@example.com")
	assert.ErrorIs(t, err, review.ErrNoUser)

	add := func(id string, scores ...int) *job.Job {
		j := posting("review", id, "Toronto "+id, full)
		j.URL = "https://x.test/" + id
		_, err := jobs.Save(ctx, j)
		require.NoError(t, err)
		for i, score := range scores {
			require.NoError(t, s.SaveMatch(ctx, &match.Match{ID: uuid.New(), JobID: j.ID, JobHash: j.ContentHash,
				ResumeHash: strings.Repeat(string(rune('a'+i)), 64), Model: "m", Score: score, Reasons: []string{}, Requirements: []llm.Requirement{},
				CreatedAt: time.Now().UTC().Add(time.Duration(i) * time.Minute)}))
		}
		return j
	}
	a, b := add("1", 95, 60), add("2", 80)
	list := func(minScore int, skipped bool) (out []*review.Item) {
		items, err := s.ListForReview(ctx, minScore, skipped)
		require.NoError(t, err)
		for _, it := range items {
			if it.Job.ID == a.ID || it.Job.ID == b.ID {
				out = append(out, it)
			}
		}
		return out
	}

	items := list(0, false)
	require.Len(t, items, 2)
	assert.Equal(t, b.ID, items[0].Job.ID)
	assert.Equal(t, 60, items[1].Match.Score, "only the newest score counts")
	assert.Len(t, list(70, false), 1)

	require.NoError(t, s.SaveDecision(ctx, a.ID, review.Skipped))
	assert.Len(t, list(0, false), 1)
	assert.Len(t, list(0, true), 2)
	require.NoError(t, s.SaveDecision(ctx, b.ID, review.Approved))
	assert.Equal(t, review.Approved, list(0, false)[0].Decision)

	// Late evening in Toronto is already the next day in UTC.
	at := time.Date(2026, 12, 25, 23, 30, 0, 0, time.FixedZone("EST", -5*3600))
	b.Title = strings.Repeat("é", 400)
	require.NoError(t, s.RecordApplied(ctx, b, user, at))
	require.NoError(t, s.RecordApplied(ctx, b, user, at))
	require.NoError(t, s.SaveDecision(ctx, b.ID, review.Skipped))
	assert.Empty(t, list(0, false), "an application stays recorded")

	var rows []struct {
		Title, URL, Day, Status, History, Notes string
	}
	require.NoError(t, tx.Raw(`SELECT a.job_title AS title, a.job_url AS url, a.applied_at::text AS day, a.notes,
			s.label AS status, hs.label AS history
		FROM autopilot_reviews r JOIN job_applications a ON a.id = r.application_id
		JOIN application_statuses s ON s.id = a.status_id
		JOIN application_status_history h ON h.application_id = a.id AND h.changed_by = a.user_id
		JOIN application_statuses hs ON hs.id = h.status_id WHERE a.user_id = ?`, user).Scan(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, 300, len([]rune(rows[0].Title)))
	assert.Equal(t, "https://x.test/2", rows[0].URL)
	assert.Equal(t, "2026-12-25", rows[0].Day)
	assert.Equal(t, "Applied", rows[0].Status)
	assert.Equal(t, "Applied", rows[0].History)
	assert.Equal(t, "Company: Store Test Acme", rows[0].Notes)
	var n int64
	require.NoError(t, tx.Table("job_applications").Where("user_id = ?", user).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

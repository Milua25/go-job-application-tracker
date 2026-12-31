package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/review"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ReviewStore struct {
	*MatchStore
}

func NewReviewStore(db *gorm.DB) *ReviewStore {
	return &ReviewStore{MatchStore: NewMatchStore(db)}
}

var _ review.Repository = (*ReviewStore)(nil)

type decisionRow struct {
	JobID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	Decision      review.Decision
	ApplicationID *uuid.UUID `gorm:"type:uuid"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (decisionRow) TableName() string { return "autopilot_reviews" }

type applicationRow struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid"`
	StatusID  uuid.UUID `gorm:"type:uuid"`
	JobTitle  string
	JobURL    *string `gorm:"column:job_url"`
	Notes     string
	AppliedAt time.Time `gorm:"type:date"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (applicationRow) TableName() string { return "job_applications" }

type historyRow struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	ApplicationID uuid.UUID `gorm:"type:uuid"`
	StatusID      uuid.UUID `gorm:"type:uuid"`
	Notes         string
	ChangedAt     time.Time
	ChangedBy     uuid.UUID `gorm:"type:uuid"`
}

func (historyRow) TableName() string { return "application_status_history" }

func (s *ReviewStore) Ready(ctx context.Context) bool {
	m := s.db.WithContext(ctx).Migrator()
	return s.MatchStore.Ready(ctx) && m.HasTable(&decisionRow{}) && m.HasTable(&historyRow{})
}

func (s *ReviewStore) FindUser(ctx context.Context, email string) (uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.db.WithContext(ctx).Table("users").
		Where("lower(email) = lower(?) AND is_active AND deleted_at IS NULL", email).
		Limit(1).Pluck("id", &ids).Error
	if err != nil {
		return uuid.Nil, err
	}
	if len(ids) == 0 {
		return uuid.Nil, review.ErrNoUser
	}
	return ids[0], nil
}

func (s *ReviewStore) ListForReview(ctx context.Context, minScore int, includeSkipped bool) ([]*review.Item, error) {
	db := s.db.WithContext(ctx)
	done := []review.Decision{review.Applied, review.Skipped}
	if includeSkipped {
		done = done[:1]
	}
	var matches []*match.Match
	err := db.Where(`id IN (SELECT DISTINCT ON (job_id) id FROM autopilot_matches
			ORDER BY job_id, created_at DESC, id)`).
		Where("score >= ?", minScore).
		Where(`NOT EXISTS (SELECT 1 FROM autopilot_reviews r
			WHERE r.job_id = autopilot_matches.job_id AND r.decision IN ?)`, done).
		Order("score DESC, id").Find(&matches).Error
	if err != nil || len(matches) == 0 {
		return nil, err
	}

	jobIDs := make([]uuid.UUID, len(matches))
	for i, m := range matches {
		jobIDs[i] = m.JobID
	}
	var jobs []*job.Job
	if err := db.Where("id IN ?", jobIDs).Find(&jobs).Error; err != nil {
		return nil, err
	}
	var rows []decisionRow
	if err := db.Where("job_id IN ?", jobIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]*job.Job{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	decided := map[uuid.UUID]review.Decision{}
	for _, r := range rows {
		decided[r.JobID] = r.Decision
	}
	var items []*review.Item
	for _, m := range matches {
		if j := byID[m.JobID]; j != nil {
			items = append(items, &review.Item{Match: m, Job: j, Decision: decided[j.ID]})
		}
	}
	return items, nil
}

func (s *ReviewStore) SaveDecision(ctx context.Context, jobID uuid.UUID, d review.Decision) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "job_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"decision", "updated_at"}),
		// A recorded application is final here.
		Where: clause.Where{Exprs: []clause.Expression{gorm.Expr("autopilot_reviews.decision <> ?", review.Applied)}},
	}).Create(&decisionRow{JobID: jobID, Decision: d, CreatedAt: now, UpdatedAt: now}).Error
}

const (
	maxTitle = 300
	maxURL   = 2048
)

func (s *ReviewStore) RecordApplied(ctx context.Context, j *job.Job, userID uuid.UUID, at time.Time) error {
	if err := s.SaveDecision(ctx, j.ID, review.Approved); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The lock makes recording the same job twice impossible.
		var row decisionRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, "job_id = ?", j.ID).Error; err != nil {
			return err
		}
		if row.Decision == review.Applied {
			return nil
		}
		var statuses []uuid.UUID
		if err := tx.Table("application_statuses").Where("label = ?", "Applied").Pluck("id", &statuses).Error; err != nil {
			return err
		}
		if len(statuses) == 0 {
			return errors.New(`the "Applied" status is missing from application_statuses`)
		}

		now := time.Now().UTC()
		app := applicationRow{
			ID: uuid.New(), UserID: userID, StatusID: statuses[0], JobTitle: j.Title,
			// The date is the user's own calendar day, not the UTC one.
			AppliedAt: time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC),
			CreatedAt: now, UpdatedAt: now,
		}
		if r := []rune(app.JobTitle); len(r) > maxTitle {
			app.JobTitle = string(r[:maxTitle])
		}
		if j.URL != "" && len(j.URL) <= maxURL {
			app.JobURL = &j.URL
		}
		if j.Company != "" {
			// There is no companies table yet, so keep the name readable here.
			app.Notes = fmt.Sprintf("Company: %s", j.Company)
		}
		if err := tx.Create(&app).Error; err != nil {
			return err
		}
		if err := tx.Create(&historyRow{
			ID: uuid.New(), ApplicationID: app.ID, StatusID: app.StatusID,
			Notes: "Recorded by autopilot", ChangedAt: now, ChangedBy: userID,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&row).Updates(map[string]any{
			"decision": review.Applied, "application_id": app.ID, "updated_at": now,
		}).Error
	})
}

// Application summarizes a recorded row from job_applications, enriched with
// the autopilot company and latest match score when linked.
type Application struct {
	ID        uuid.UUID  `gorm:"column:id"`
	AppliedAt *time.Time `gorm:"column:applied_at"`
	Status    string     `gorm:"column:status"`
	Company   string     `gorm:"column:company"`
	JobTitle  string     `gorm:"column:job_title"`
	JobURL    string     `gorm:"column:job_url"`
	Score     int        `gorm:"column:score"`
}

// ListApplications returns active job applications for userID, newest first.
// Score is -1 when no autopilot match is linked.
func (s *ReviewStore) ListApplications(ctx context.Context, userID uuid.UUID, status string, onDate *time.Time, limit int) ([]Application, error) {
	q := s.db.WithContext(ctx).Table("job_applications AS a").
		Select(`a.id AS id,
			a.applied_at AS applied_at,
			s.label AS status,
			COALESCE(NULLIF(j.company, ''), NULLIF(regexp_replace(COALESCE(a.notes, ''), '^Company:\s*', ''), ''), '') AS company,
			a.job_title AS job_title,
			COALESCE(a.job_url, '') AS job_url,
			COALESCE((
				SELECT m.score FROM autopilot_matches m
				WHERE m.job_id = r.job_id
				ORDER BY m.created_at DESC, m.id DESC
				LIMIT 1
			), -1) AS score`).
		Joins("JOIN application_statuses s ON s.id = a.status_id").
		Joins("LEFT JOIN autopilot_reviews r ON r.application_id = a.id").
		Joins("LEFT JOIN autopilot_jobs j ON j.id = r.job_id").
		Where("a.user_id = ? AND a.deleted_at IS NULL", userID)
	if status != "" {
		q = q.Where("lower(s.label) = lower(?)", status)
	}
	if onDate != nil {
		q = q.Where("a.applied_at = ?", *onDate)
	}
	q = q.Order("a.applied_at DESC NULLS LAST, a.created_at DESC, a.id")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var out []Application
	err := q.Scan(&out).Error
	return out, err
}

// PipelineCounts returns counts of autopilot_jobs grouped by review decision
// (with undecided rows counted under "undecided").
func (s *ReviewStore) PipelineCounts(ctx context.Context) (map[string]int64, error) {
	var rows []struct {
		Decision string `gorm:"column:decision"`
		Count    int64  `gorm:"column:count"`
	}
	err := s.db.WithContext(ctx).Table("autopilot_jobs AS j").
		Select("COALESCE(r.decision, 'undecided') AS decision, COUNT(*) AS count").
		Joins("LEFT JOIN autopilot_reviews r ON r.job_id = j.id").
		Group("COALESCE(r.decision, 'undecided')").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, r := range rows {
		counts[r.Decision] = r.Count
	}
	return counts, nil
}

// StatusHistoryEntry is one recorded row from application_status_history.
type StatusHistoryEntry struct {
	Status    string    `gorm:"column:status"`
	Notes     string    `gorm:"column:notes"`
	ChangedAt time.Time `gorm:"column:changed_at"`
}

// StatusCount counts active applications in one status.
type StatusCount struct {
	Status string `gorm:"column:status"`
	Count  int64  `gorm:"column:count"`
}

const applicationSelect = `a.id AS id,
	a.applied_at AS applied_at,
	s.label AS status,
	COALESCE(NULLIF(j.company, ''), NULLIF(regexp_replace(COALESCE(a.notes, ''), '^Company:\s*', ''), ''), '') AS company,
	a.job_title AS job_title,
	COALESCE(a.job_url, '') AS job_url,
	COALESCE((
		SELECT m.score FROM autopilot_matches m
		WHERE m.job_id = r.job_id
		ORDER BY m.created_at DESC, m.id DESC
		LIMIT 1
	), -1) AS score`

// FindApplicationByIDPrefix looks up one active application for userID by ID prefix.
func (s *ReviewStore) FindApplicationByIDPrefix(ctx context.Context, userID uuid.UUID, prefix string) (*Application, error) {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if !idPrefix.MatchString(prefix) {
		return nil, job.ErrNotFound
	}
	var found []Application
	err := s.db.WithContext(ctx).Table("job_applications AS a").
		Select(applicationSelect).
		Joins("JOIN application_statuses s ON s.id = a.status_id").
		Joins("LEFT JOIN autopilot_reviews r ON r.application_id = a.id").
		Joins("LEFT JOIN autopilot_jobs j ON j.id = r.job_id").
		Where("a.user_id = ? AND a.deleted_at IS NULL AND a.id::text LIKE ?", userID, prefix+"%").
		Limit(2).
		Scan(&found).Error
	if err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return nil, job.ErrNotFound
	case 1:
		return &found[0], nil
	default:
		return nil, job.ErrAmbiguous
	}
}

// UpdateApplicationStatus changes an active application's status and appends
// an entry to application_status_history without overwriting job_applications.notes.
func (s *ReviewStore) UpdateApplicationStatus(ctx context.Context, userID, appID uuid.UUID, statusLabel, note string, at time.Time) (string, error) {
	var canonical string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var statusRow struct {
			ID    uuid.UUID `gorm:"column:id"`
			Label string    `gorm:"column:label"`
		}
		err := tx.Table("application_statuses").
			Select("id, label").
			Where("lower(label) = lower(?)", statusLabel).
			Take(&statusRow).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("unknown application status %q", statusLabel)
		}
		if err != nil {
			return err
		}

		var app applicationRow
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&app, "id = ? AND user_id = ? AND deleted_at IS NULL", appID, userID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return job.ErrNotFound
		}
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		if err := tx.Model(&applicationRow{}).
			Where("id = ? AND user_id = ?", appID, userID).
			Updates(map[string]any{"status_id": statusRow.ID, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Create(&historyRow{
			ID:            uuid.New(),
			ApplicationID: appID,
			StatusID:      statusRow.ID,
			Notes:         note,
			ChangedAt:     at.UTC(),
			ChangedBy:     userID,
		}).Error; err != nil {
			return err
		}
		canonical = statusRow.Label
		return nil
	})
	return canonical, err
}

// ListApplicationHistory returns the status timeline for one active application, oldest first.
func (s *ReviewStore) ListApplicationHistory(ctx context.Context, userID, appID uuid.UUID) ([]StatusHistoryEntry, error) {
	var out []StatusHistoryEntry
	err := s.db.WithContext(ctx).Table("application_status_history AS h").
		Select("s.label AS status, COALESCE(h.notes, '') AS notes, h.changed_at AS changed_at").
		Joins("JOIN application_statuses s ON s.id = h.status_id").
		Joins("JOIN job_applications a ON a.id = h.application_id").
		Where("h.application_id = ? AND a.user_id = ? AND a.deleted_at IS NULL", appID, userID).
		Order("h.changed_at ASC, h.id ASC").
		Scan(&out).Error
	return out, err
}

// UpdateApplyURL persists a user-supplied direct application URL on the job so
// future retries open it directly.
func (s *ReviewStore) UpdateApplyURL(ctx context.Context, jobID uuid.UUID, applyURL string) error {
	return s.db.WithContext(ctx).Table("autopilot_jobs").
		Where("id = ?", jobID).
		Updates(map[string]any{"apply_url": applyURL, "updated_at": time.Now().UTC()}).Error
}

// DailyCount counts active applications recorded on one calendar day.
type DailyCount struct {
	Day   time.Time `gorm:"column:applied_at"`
	Count int64     `gorm:"column:count"`
}

// DailyCounts returns active application counts grouped by applied_at, newest first.
func (s *ReviewStore) DailyCounts(ctx context.Context, userID uuid.UUID, limit int) ([]DailyCount, error) {
	q := s.db.WithContext(ctx).Table("job_applications").
		Select("applied_at, COUNT(*) AS count").
		Where("user_id = ? AND deleted_at IS NULL AND applied_at IS NOT NULL", userID).
		Group("applied_at").
		Order("applied_at DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var out []DailyCount
	err := q.Scan(&out).Error
	return out, err
}

// AppliedCounts returns how many active applications were recorded on today
// and on or after weekStart.
func (s *ReviewStore) AppliedCounts(ctx context.Context, userID uuid.UUID, today, weekStart time.Time) (int64, int64, error) {
	var row struct {
		TodayCount int64 `gorm:"column:today_count"`
		WeekCount  int64 `gorm:"column:week_count"`
	}
	err := s.db.WithContext(ctx).Table("job_applications").
		Select("COALESCE(SUM(CASE WHEN applied_at = ? THEN 1 ELSE 0 END), 0) AS today_count, COALESCE(SUM(CASE WHEN applied_at >= ? THEN 1 ELSE 0 END), 0) AS week_count", today, weekStart).
		Where("user_id = ? AND deleted_at IS NULL AND applied_at IS NOT NULL", userID).
		Scan(&row).Error
	return row.TodayCount, row.WeekCount, err
}

// StatusCounts returns active application counts grouped by status in sort_order.
func (s *ReviewStore) StatusCounts(ctx context.Context, userID uuid.UUID) ([]StatusCount, error) {
	var out []StatusCount
	err := s.db.WithContext(ctx).Table("job_applications AS a").
		Select("s.label AS status, COUNT(*) AS count").
		Joins("JOIN application_statuses s ON s.id = a.status_id").
		Where("a.user_id = ? AND a.deleted_at IS NULL", userID).
		Group("s.label, s.sort_order").
		Order("s.sort_order ASC").
		Scan(&out).Error
	return out, err
}

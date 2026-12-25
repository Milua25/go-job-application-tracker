package store

import (
	"context"
	"errors"
	"fmt"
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

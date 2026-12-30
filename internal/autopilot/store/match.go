package store

import (
	"context"
	"errors"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/match"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MatchStore struct {
	db *gorm.DB
}

func NewMatchStore(db *gorm.DB) *MatchStore {
	return &MatchStore{db: db}
}

var _ match.Repository = (*MatchStore)(nil)

func (s *MatchStore) Ready(ctx context.Context) bool {
	return s.db.WithContext(ctx).Migrator().HasTable(&match.Match{})
}

func (s *MatchStore) ListUnscored(ctx context.Context, resumeHash string, limit int) ([]*job.Job, int64, error) {
	q := s.db.WithContext(ctx).Table("autopilot_jobs AS j").
		Where("j.description_status = ?", job.DescriptionFull).
		// A duplicate is skipped only if the original can be scored instead.
		Where(`NOT EXISTS (SELECT 1 FROM autopilot_jobs o
			WHERE o.id = j.possible_duplicate_of AND o.description_status = ?)`, job.DescriptionFull).
		Where(`NOT EXISTS (SELECT 1 FROM autopilot_matches m
			WHERE m.job_id = j.id AND m.job_hash = j.content_hash AND m.resume_hash = ?)`, resumeHash).
		Session(&gorm.Session{})

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var jobs []*job.Job
	err := q.Select("j.*").Order("COALESCE(j.posted_at, j.created_at) DESC, j.id").Limit(limit).Find(&jobs).Error
	return jobs, total, err
}

func (s *MatchStore) ListIncomplete(ctx context.Context, resumeHash string, threshold int) ([]*match.Match, error) {
	var out []*match.Match
	err := s.db.WithContext(ctx).
		Joins("JOIN autopilot_jobs j ON j.id = autopilot_matches.job_id AND j.content_hash = autopilot_matches.job_hash").
		Where("autopilot_matches.resume_hash = ? AND autopilot_matches.score >= ?", resumeHash, threshold).
		Where("autopilot_matches.resume_md_path = '' OR autopilot_matches.resume_pdf_path = ''").
		Order("autopilot_matches.score DESC, autopilot_matches.id").Find(&out).Error
	return out, err
}

func (s *MatchStore) GetJob(ctx context.Context, id uuid.UUID) (*job.Job, error) {
	var j job.Job
	if err := s.db.WithContext(ctx).First(&j, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, job.ErrNotFound
		}
		return nil, err
	}
	return &j, nil
}

func (s *MatchStore) SaveMatch(ctx context.Context, m *match.Match) error {
	m.UpdatedAt = time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = m.UpdatedAt
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		UpdateAll: true,
	}).Create(m).Error
}

func (s *MatchStore) CountNeedingDescription(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&job.Job{}).
		Where("description_status = ? AND possible_duplicate_of IS NULL", job.DescriptionNeeds).Count(&n).Error
	return n, err
}

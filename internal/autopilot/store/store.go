// Package store saves autopilot data in PostgreSQL.
package store

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type JobStore struct {
	db *gorm.DB
}

func NewJobStore(db *gorm.DB) *JobStore {
	return &JobStore{db: db}
}

var _ job.Repository = (*JobStore)(nil)

// Ready reports whether the autopilot migration has been applied.
func (s *JobStore) Ready(ctx context.Context) bool {
	return s.db.WithContext(ctx).Migrator().HasTable(&job.Job{})
}

func (s *JobStore) Save(ctx context.Context, j *job.Job) (job.SaveResult, error) {
	j.Prepare()
	now := time.Now().UTC()
	result := job.Unchanged

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		fresh := *j
		fresh.ID, fresh.LastSeenAt, fresh.CreatedAt, fresh.UpdatedAt = uuid.New(), now, now, now
		dup, err := findDuplicate(tx, &fresh)
		if err != nil {
			return err
		}
		fresh.PossibleDuplicateOf = dup

		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "source"}, {Name: "external_id"}},
			DoNothing: true,
		}).Create(&fresh)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 1 {
			*j, result = fresh, job.Created
			return nil
		}

		var old job.Job
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&old, "source = ? AND external_id = ?", j.Source, j.ExternalID).Error; err != nil {
			return err
		}
		merged := *j
		merged.ID, merged.CreatedAt, merged.UpdatedAt = old.ID, old.CreatedAt, old.UpdatedAt
		merged.PossibleDuplicateOf, merged.LastSeenAt = old.PossibleDuplicateOf, now
		// Never replace text the user supplied, or a full description with a snippet.
		if !merged.DescriptionIsManual && (old.DescriptionIsManual ||
			old.DescriptionStatus == job.DescriptionFull && merged.DescriptionStatus != job.DescriptionFull) {
			merged.Description, merged.DescriptionIsManual = old.Description, old.DescriptionIsManual
			merged.Prepare()
		}
		if merged.ContentHash != old.ContentHash {
			merged.UpdatedAt, result = now, job.Updated
		}
		*j = merged
		return tx.Save(&merged).Error
	})
	return result, err
}

// findDuplicate returns the oldest job that looks like the same posting. Within
// one source, the same title at the same company is often several openings, so
// there the location has to match as well.
func findDuplicate(tx *gorm.DB, j *job.Job) (*uuid.UUID, error) {
	if j.Fingerprint == "" {
		return nil, nil
	}
	var ids []uuid.UUID
	err := tx.Model(&job.Job{}).
		Where("fingerprint = ? AND NOT (source = ? AND external_id = ?)", j.Fingerprint, j.Source, j.ExternalID).
		Where("source <> ? OR lower(location) = lower(?)", j.Source, j.Location).
		Where("possible_duplicate_of IS NULL").
		Order("created_at, id").Limit(1).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return &ids[0], nil
}

var idPrefix = regexp.MustCompile(`^[0-9a-f-]{4,36}$`)

func (s *JobStore) FindByIDPrefix(ctx context.Context, prefix string) (*job.Job, error) {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if !idPrefix.MatchString(prefix) {
		return nil, job.ErrNotFound
	}
	var found []*job.Job
	if err := s.db.WithContext(ctx).Where("id::text LIKE ?", prefix+"%").Limit(2).Find(&found).Error; err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return nil, job.ErrNotFound
	case 1:
		return found[0], nil
	default:
		return nil, job.ErrAmbiguous
	}
}

func (s *JobStore) SetDescription(ctx context.Context, id uuid.UUID, description string) (*job.Job, error) {
	var j job.Job
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&j, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return job.ErrNotFound
			}
			return err
		}
		j.Description, j.DescriptionIsManual = description, true
		j.Prepare()
		j.UpdatedAt = time.Now().UTC()
		return tx.Save(&j).Error
	})
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *JobStore) ListNeedingDescription(ctx context.Context) ([]*job.Job, error) {
	var jobs []*job.Job
	err := s.db.WithContext(ctx).
		Where("description_status = ? AND possible_duplicate_of IS NULL", job.DescriptionNeeds).
		Order("created_at DESC").Find(&jobs).Error
	return jobs, err
}

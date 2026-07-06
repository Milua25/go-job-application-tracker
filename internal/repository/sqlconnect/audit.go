package sqlconnect

import (
	"context"
	"database/sql"

	"github.com/Milua25/go-job-application-tracker/internal/audit"
	"gorm.io/gorm"
)

type AuditStore struct {
	db *gorm.DB
}

func (s *AuditStore) Create(ctx context.Context, log *audit.AuditLog) error {
	return withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		return tx.Create(log).Error
	}, &sql.TxOptions{})
}

func (s *AuditStore) List(ctx context.Context, params audit.ListParams) ([]*audit.AuditLog, int64, error) {
	query := s.db.WithContext(ctx).Model(&audit.AuditLog{})

	if params.ActorUserID != nil {
		query = query.Where("actor_user_id = ?", *params.ActorUserID)
	}
	if params.Method != "" {
		query = query.Where("method = ?", params.Method)
	}
	if params.Route != "" {
		query = query.Where("route = ?", params.Route)
	}
	if params.From != nil {
		query = query.Where("created_at >= ?", *params.From)
	}
	if params.To != nil {
		query = query.Where("created_at <= ?", *params.To)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var logs []*audit.AuditLog
	offset := (params.Page - 1) * params.Limit
	if err := query.Order("created_at DESC").Offset(offset).Limit(params.Limit).Find(&logs).Error; err != nil {
		return nil, 0, err
	}

	return logs, total, nil
}

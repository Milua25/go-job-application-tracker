package audit

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ListParams filters and paginates the admin audit log query.
type ListParams struct {
	ActorUserID *uuid.UUID
	Method      string
	Route       string
	From        *time.Time
	To          *time.Time
	Page        int
	Limit       int
}

type Repository interface {
	Create(ctx context.Context, log *AuditLog) error
	List(ctx context.Context, params ListParams) ([]*AuditLog, int64, error)
}

package audit

import "context"

const (
	defaultLimit = 20
	maxLimit     = 100
)

type auditService struct {
	store Repository
}

func newAuditService(store Repository) *auditService {
	return &auditService{store: store}
}

func (s *auditService) list(ctx context.Context, params *ListParams) ([]*AuditLog, int64, error) {
	if params.Page <= 0 {
		params.Page = 1
	}
	if params.Limit <= 0 || params.Limit > maxLimit {
		params.Limit = defaultLimit
	}
	return s.store.List(ctx, *params)
}

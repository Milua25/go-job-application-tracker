package user

import (
	"context"

	"github.com/google/uuid"
)

// ListParams paginates GetAll.
type ListParams struct {
	Page  int
	Limit int
}

type Repository interface {
	GetByID(ctx context.Context, id string) (*User, error)
	GetAll(ctx context.Context, params ListParams) ([]*User, int64, error)
	Create(ctx context.Context, u *User) error
	GetByEmail(ctx context.Context, email string) (*User, error)
	Update(ctx context.Context, u *User) error
	Delete(ctx context.Context, id string) error
	FindAllWithSessions(ctx context.Context) ([]*User, error)
	CountAdmins(ctx context.Context) (int64, error)
}

type SessionRevoker interface {
	DeleteSessionsByUserID(ctx context.Context, userID uuid.UUID) error
}

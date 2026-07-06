package token

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Session represents a single login's long-lived "family". Refresh tokens
// rotate within a Session; revoking a Session invalidates every
// RefreshToken issued under it, regardless of which one is currently active.
type Session struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"     json:"id"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	IsRevoked bool      `gorm:"not null;default:false"   json:"is_revoked"`
	CreatedAt time.Time `                                json:"created_at"`
	ExpiresAt time.Time `gorm:"not null"                 json:"expires_at"`
}

// RefreshToken is one token issued within a Session's rotation chain.
// UsedAt is set the moment it is exchanged for a new one; a token presented
// again once UsedAt is non-nil has already been rotated away, which means
// it is being replayed rather than merely expired or unknown.
//
// TODO(cleanup): rows accumulate one per rotation and are never deleted.
// Add a periodic sweep (goroutine ticker in cmd/api, or a DB-scheduled job
// like pg_cron) that deletes rows where expires_at < now() — once a token
// is past its own expiry it no longer needs to be retained for reuse
// detection, since it would already be rejected on expiry alone.
type RefreshToken struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey"          json:"id"`
	SessionID uuid.UUID  `gorm:"type:uuid;not null;index"      json:"session_id"`
	TokenHash string     `gorm:"uniqueIndex;not null;size:512" json:"-"`
	UsedAt    *time.Time `                                     json:"used_at,omitempty"`
	CreatedAt time.Time  `                                     json:"created_at"`
	ExpiresAt time.Time  `gorm:"not null"                      json:"expires_at"`
}

type Repository interface {
	CreateSession(ctx context.Context, s *Session) error
	GetSessionByID(ctx context.Context, id string) (*Session, error)
	RevokeSessionByID(ctx context.Context, id uuid.UUID) error
	DeleteSessionsByUserID(ctx context.Context, userID uuid.UUID) error
	DeleteSessionByID(ctx context.Context, id string) error

	CreateRefreshToken(ctx context.Context, rt *RefreshToken) error
	GetRefreshTokenByHash(ctx context.Context, tokenHash string) (*RefreshToken, error)
	MarkRefreshTokenUsed(ctx context.Context, id uuid.UUID) (bool, error)
}

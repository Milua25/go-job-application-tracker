package sqlconnect

import (
	"context"
	"database/sql"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/token"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type SessionStore struct {
	db *gorm.DB
}

func (s *SessionStore) CreateSession(ctx context.Context, newUserSession *token.Session) error {
	return withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		return tx.Create(newUserSession).Error
	}, &sql.TxOptions{})
}

func (s *SessionStore) GetSessionByID(ctx context.Context, sessionID string) (*token.Session, error) {
	var sess token.Session
	err := s.db.WithContext(ctx).First(&sess, "id = ?", sessionID).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, token.ErrNotFound
		}
		return nil, err
	}
	return &sess, nil
}

func (s *SessionStore) RevokeSessionByID(ctx context.Context, id uuid.UUID) error {
	return withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		return tx.Model(&token.Session{}).
			Where("id = ?", id).
			Update("is_revoked", true).Error
	}, &sql.TxOptions{})
}

func (s *SessionStore) DeleteSessionByID(ctx context.Context, sessionID string) error {
	return withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		result := tx.Delete(&token.Session{}, "id = ?", sessionID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return token.ErrNotFound
		}
		return nil
	}, &sql.TxOptions{})
}

func (s *SessionStore) DeleteSessionsByUserID(ctx context.Context, userID uuid.UUID) error {
	return withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		return tx.Delete(&token.Session{}, "user_id = ?", userID).Error
	}, &sql.TxOptions{})
}

func (s *SessionStore) CreateRefreshToken(ctx context.Context, rt *token.RefreshToken) error {
	return withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		return tx.Create(rt).Error
	}, &sql.TxOptions{})
}

func (s *SessionStore) GetRefreshTokenByHash(ctx context.Context, tokenHash string) (*token.RefreshToken, error) {
	var rt token.RefreshToken
	err := s.db.WithContext(ctx).First(&rt, "token_hash = ?", tokenHash).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, token.ErrNotFound
		}
		return nil, err
	}
	return &rt, nil
}

// MarkRefreshTokenUsed atomically marks the token as consumed, but only if
// it has not already been consumed. The returned bool reports whether this
// call won that race: false means the token was already used - by a prior
// rotation, a replay, or a concurrent request for the same token - which
// the caller should treat as refresh token reuse.
func (s *SessionStore) MarkRefreshTokenUsed(ctx context.Context, id uuid.UUID) (bool, error) {
	var claimed bool
	err := withTx(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		result := tx.Model(&token.RefreshToken{}).
			Where("id = ? AND used_at IS NULL", id).
			Update("used_at", time.Now())
		if result.Error != nil {
			return result.Error
		}
		claimed = result.RowsAffected > 0
		return nil
	}, &sql.TxOptions{})
	return claimed, err
}

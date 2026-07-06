package auth

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/token"
	"github.com/Milua25/go-job-application-tracker/internal/user"
	"github.com/Milua25/go-job-application-tracker/pkg/utils"
	"github.com/google/uuid"
)

type authService struct {
	userStore    user.Repository
	sessionStore token.Repository
	tokenMaker   *token.JWTMaker
}

func newAuthService(store user.Repository, sessionStore token.Repository, tokenMaker *token.JWTMaker) *authService {
	return &authService{
		userStore:    store,
		sessionStore: sessionStore,
		tokenMaker:   tokenMaker,
	}
}

func (h *authService) register(ctx context.Context, req RegisterRequest) (*user.User, error) {
	existingUser, err := h.userStore.GetByEmail(ctx, req.Email)
	if err != nil && !errors.Is(err, user.ErrNotFound) {
		slog.Error("failed to check existing user", "error", err)
		return nil, err
	}
	if existingUser != nil {
		return nil, ErrUserAlreadyExists
	}

	hashedPassword, err := utils.HashPassword(req.Password)
	if err != nil {
		return nil, err
	}

	newUser := user.User{
		ID:           uuid.New(),
		Email:        req.Email,
		PasswordHash: hashedPassword,
		FirstName:    req.FirstName,
		LastName:     req.LastName,
		Timezone:     "UTC",
		IsActive:     true,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err = h.userStore.Create(ctx, &newUser); err != nil {
		return nil, err
	}

	return &newUser, nil
}

func (h *authService) loginUser(ctx context.Context, req LoginRequest) (*user.User, string, string, time.Time, string, time.Time, error) {
	slog.Debug("logging in user", "email", req.Email)

	foundUser, err := h.userStore.GetByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, user.ErrNotFound) {
			return nil, "", "", time.Time{}, "", time.Time{}, ErrInvalidCredentials
		}
		slog.Error("failed to retrieve user by email", "email", req.Email, "error", err)
		return nil, "", "", time.Time{}, "", time.Time{}, err
	}

	// Check if the user is active
	if !foundUser.IsActive {
		slog.Warn("inactive user attempted to log in", "email", req.Email)
		return nil, "", "", time.Time{}, "", time.Time{}, ErrInactiveUser
	}

	if !utils.VerifyPassword(foundUser.PasswordHash, req.Password) {
		slog.Warn("authentication failed", "email", req.Email)
		return nil, "", "", time.Time{}, "", time.Time{}, ErrInvalidCredentials
	}

	sessionID := uuid.New()

	accessToken, accessTokenExpiresAt, err := h.tokenMaker.GenerateToken(foundUser.ID.String(), foundUser.Email, foundUser.FirstName, foundUser.LastName, foundUser.IsAdmin, sessionID.String())
	if err != nil {
		slog.Error("failed to generate token", "email", foundUser.Email, "error", err)
		return nil, "", "", time.Time{}, "", time.Time{}, err
	}

	refreshToken, refreshTokenIssuedAt, refreshTokenExpiresAt, err := h.tokenMaker.CreateRefreshToken(foundUser.ID.String())
	if err != nil {
		slog.Error("failed to generate refresh token", "email", foundUser.Email, "error", err)
		return nil, "", "", time.Time{}, "", time.Time{}, ErrTokenCreationFailed
	}

	// ExpiresAt on the Session is the absolute lifetime of this login: no
	// amount of rotation via /auth/refresh can push a token past it.
	newSession := token.Session{
		ID:        sessionID,
		UserID:    foundUser.ID,
		IsRevoked: false,
		CreatedAt: refreshTokenIssuedAt,
		ExpiresAt: refreshTokenExpiresAt,
	}

	if err = h.sessionStore.CreateSession(ctx, &newSession); err != nil {
		slog.Error("failed to create session", "email", foundUser.Email, "error", err)
		return nil, "", "", time.Time{}, "", time.Time{}, ErrSessionCreationFailed
	}

	firstToken := token.RefreshToken{
		ID:        uuid.New(),
		SessionID: sessionID,
		TokenHash: utils.HashToken(refreshToken),
		CreatedAt: refreshTokenIssuedAt,
		ExpiresAt: refreshTokenExpiresAt,
	}

	if err = h.sessionStore.CreateRefreshToken(ctx, &firstToken); err != nil {
		slog.Error("failed to store refresh token", "email", foundUser.Email, "error", err)
		return nil, "", "", time.Time{}, "", time.Time{}, ErrSessionCreationFailed
	}

	return foundUser, sessionID.String(), accessToken, accessTokenExpiresAt, refreshToken, refreshTokenExpiresAt, nil
}

// RefreshAccessToken exchanges a refresh token for a new access token and a
// new, rotated refresh token. The presented token is single-use: once
// consumed here, presenting it again is treated as reuse (e.g. a stolen
// token being replayed after the legitimate client already rotated past
// it) and revokes the entire session, forcing a fresh login.
func (h *authService) RefreshAccessToken(ctx context.Context, req RefreshTokenRequest) (string, time.Time, string, time.Time, error) {
	if req.RefreshToken == "" {
		return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
	}

	retrievedToken, err := h.sessionStore.GetRefreshTokenByHash(ctx, utils.HashToken(req.RefreshToken))
	if err != nil {
		if errors.Is(err, token.ErrNotFound) {
			return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
		}
		slog.Error("failed to retrieve refresh token", "error", err)
		return "", time.Time{}, "", time.Time{}, err
	}

	if time.Now().After(retrievedToken.ExpiresAt) {
		return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
	}

	sess, err := h.sessionStore.GetSessionByID(ctx, retrievedToken.SessionID.String())
	if err != nil {
		if errors.Is(err, token.ErrNotFound) {
			return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
		}
		slog.Error("failed to retrieve session", "session_id", retrievedToken.SessionID, "error", err)
		return "", time.Time{}, "", time.Time{}, err
	}

	if sess.IsRevoked || time.Now().After(sess.ExpiresAt) {
		return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
	}

	claimed, err := h.sessionStore.MarkRefreshTokenUsed(ctx, retrievedToken.ID)
	if err != nil {
		slog.Error("failed to claim refresh token", "id", retrievedToken.ID, "error", err)
		return "", time.Time{}, "", time.Time{}, err
	}
	if !claimed {
		slog.Warn("refresh token reuse detected, revoking session", "session_id", sess.ID, "user_id", sess.UserID)
		if revokeErr := h.sessionStore.RevokeSessionByID(ctx, sess.ID); revokeErr != nil {
			slog.Error("failed to revoke session after reuse detection", "session_id", sess.ID, "error", revokeErr)
		}
		return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
	}

	foundUser, err := h.userStore.GetByID(ctx, sess.UserID.String())
	if err != nil {
		if errors.Is(err, user.ErrNotFound) {
			return "", time.Time{}, "", time.Time{}, ErrInvalidRefreshToken
		}
		slog.Error("failed to retrieve user by id", "user_id", sess.UserID, "error", err)
		return "", time.Time{}, "", time.Time{}, err
	}

	accessToken, accessTokenExpiresAt, err := h.tokenMaker.GenerateToken(foundUser.ID.String(), foundUser.Email, foundUser.FirstName, foundUser.LastName, foundUser.IsAdmin, sess.ID.String())
	if err != nil {
		slog.Error("failed to generate access token", "email", foundUser.Email, "error", err)
		return "", time.Time{}, "", time.Time{}, err
	}

	newRefreshToken, refreshTokenIssuedAt, refreshTokenExpiresAt, err := h.tokenMaker.CreateRefreshToken(foundUser.ID.String())
	if err != nil {
		slog.Error("failed to generate refresh token", "email", foundUser.Email, "error", err)
		return "", time.Time{}, "", time.Time{}, ErrTokenCreationFailed
	}

	// A rotated token can never outlive the session's absolute lifetime.
	if refreshTokenExpiresAt.After(sess.ExpiresAt) {
		refreshTokenExpiresAt = sess.ExpiresAt
	}

	rotatedToken := token.RefreshToken{
		ID:        uuid.New(),
		SessionID: sess.ID,
		TokenHash: utils.HashToken(newRefreshToken),
		CreatedAt: refreshTokenIssuedAt,
		ExpiresAt: refreshTokenExpiresAt,
	}
	if err = h.sessionStore.CreateRefreshToken(ctx, &rotatedToken); err != nil {
		slog.Error("failed to store rotated refresh token", "session_id", sess.ID, "error", err)
		return "", time.Time{}, "", time.Time{}, ErrSessionCreationFailed
	}

	return accessToken, accessTokenExpiresAt, newRefreshToken, refreshTokenExpiresAt, nil
}

func (h *authService) LogoutUser(ctx context.Context, sessionID string) error {
	if err := h.sessionStore.DeleteSessionByID(ctx, sessionID); err != nil {
		if errors.Is(err, token.ErrNotFound) {
			return ErrNotFound
		}
		slog.Error("failed to delete session by id", "id", sessionID, "error", err)
		return err
	}
	return nil
}

func (h *authService) DeleteAllSessionsForUser(ctx context.Context, userID uuid.UUID) error {
	if err := h.sessionStore.DeleteSessionsByUserID(ctx, userID); err != nil {
		slog.Error("failed to delete sessions for user", "user_id", userID, "error", err)
		return err
	}
	return nil
}

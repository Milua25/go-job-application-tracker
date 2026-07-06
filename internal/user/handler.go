package user

import (
	"errors"
	"log/slog"
	"strconv"

	"github.com/Milua25/go-job-application-tracker/internal/authctx"
	"github.com/Milua25/go-job-application-tracker/internal/render"
	"github.com/Milua25/go-job-application-tracker/pkg/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type UserHandler struct {
	svc *userService
}

func NewUserHandler(store Repository, sessionRevoker SessionRevoker) *UserHandler {
	return &UserHandler{svc: newUserService(store, sessionRevoker)}
}

func (h *UserHandler) RegisterRoutes(r gin.IRouter, authMiddleware, adminMiddleware gin.HandlerFunc) {
	g := r.Group("/users", authMiddleware)
	g.GET("/me", h.GetMe)
	g.PATCH("/me", h.UpdateMe)
	g.PATCH("/me/password", h.UpdateUserPassword)

	// Admin-only routes
	admin := g.Group("", adminMiddleware)
	admin.GET("", h.GetAllUsers)
	admin.GET("/:id", h.GetUserByID)
	admin.POST("", h.CreateUser)
	admin.PATCH("/:id", h.UpdateUser)
	admin.POST("/:id/*action", h.DeactivateReactivateUser)
	admin.DELETE("/:id", h.DeleteUser)
	admin.GET("/sessions", h.FindAllLoginUsers)
}

// GetAllUsers returns a paginated list of users. Supported query params:
// page (default 1), limit (default 20, max 100).
func (h *UserHandler) GetAllUsers(c *gin.Context) {
	slog.Debug("fetching all users")

	var params ListParams
	params.Page, _ = strconv.Atoi(c.Query("page"))
	params.Limit, _ = strconv.Atoi(c.Query("limit"))

	users, total, err := h.svc.getAll(c.Request.Context(), &params)
	if err != nil {
		slog.Error("failed to fetch all users", "error", err)
		render.InternalServerError(c, "failed to get all users", err)
		return
	}

	slog.Debug("fetched users successfully", "count", len(users))
	render.OK(c, gin.H{
		"message": "get all users",
		"users":   toUserResps(users),
		"total":   total,
		"page":    params.Page,
		"limit":   params.Limit,
	})
}

func (h *UserHandler) GetMe(c *gin.Context) {
	id := c.GetString(authctx.ContextKeyUID)
	slog.Debug("fetching current user", "user_id", id)

	u, err := h.svc.getByID(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			render.NotFoundError(c, "user not found", err)
			return
		}
		slog.Error("failed to fetch current user", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to get current user", err)
		return
	}

	render.OK(c, gin.H{
		"message": "get current user",
		"user":    toUserResp(u),
	})
}

func (h *UserHandler) UpdateMe(c *gin.Context) {
	id := c.GetString(authctx.ContextKeyUID)

	if _, err := uuid.Parse(id); err != nil {
		render.BadRequestError(c, "invalid user id", err)
		return
	}

	var req UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		render.ValidationError(c, err)
		return
	}

	u, err := h.svc.updateByID(c.Request.Context(), id, req)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			render.NotFoundError(c, "user not found", err)
		case errors.Is(err, ErrEmailInUse):
			render.ConflictResponseError(c, "email already in use", err)
		default:
			slog.Error("failed to update user", "user_id", id, "error", err)
			render.InternalServerError(c, "failed to update user", err)
		}
		return
	}

	slog.Info("user updated successfully", "user_id", id)
	render.OK(c, gin.H{
		"message": "user updated successfully",
		"user":    toUserResp(u),
	})

}

func (h *UserHandler) GetUserByID(c *gin.Context) {
	id := c.Param("id")
	slog.Debug("fetching user by id", "user_id", id)

	if _, err := uuid.Parse(id); err != nil {
		render.BadRequestError(c, "invalid user id", err)
		return
	}

	u, err := h.svc.getByID(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			render.NotFoundError(c, "user not found", err)
			return
		}
		slog.Error("failed to fetch user by id", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to get user by id", err)
		return
	}

	render.OK(c, gin.H{
		"message": "get user by id",
		"user":    toUserResp(u),
	})
}

func (h *UserHandler) DeleteUser(c *gin.Context) {
	id := c.Param("id")
	slog.Debug("deleting user", "user_id", id)

	if _, err := uuid.Parse(id); err != nil {
		render.BadRequestError(c, "invalid user id", err)
		return
	}

	if err := h.svc.deleteByID(c.Request.Context(), id); err != nil {
		if errors.Is(err, ErrNotFound) {
			render.NotFoundError(c, "user not found", err)
			return
		}
		slog.Error("failed to delete user", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to delete user", err)
		return
	}

	slog.Info("user deleted successfully", "user_id", id)
	render.NoContent(c)
}

func (h *UserHandler) UpdateUser(c *gin.Context) {
	id := c.Param("id")

	if _, err := uuid.Parse(id); err != nil {
		render.BadRequestError(c, "invalid user id", err)
		return
	}

	var req UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		render.ValidationError(c, err)
		return
	}

	u, err := h.svc.updateByID(c.Request.Context(), id, req)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			render.NotFoundError(c, "user not found", err)
		case errors.Is(err, ErrEmailInUse):
			render.ConflictResponseError(c, "email already in use", err)
		default:
			slog.Error("failed to update user", "user_id", id, "error", err)
			render.InternalServerError(c, "failed to update user", err)
		}
		return
	}

	slog.Info("user updated successfully", "user_id", id)
	render.OK(c, gin.H{
		"message": "user updated successfully",
		"user":    toUserResp(u),
	})
}

func (h *UserHandler) CreateUser(c *gin.Context) {
	var req CreateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		render.ValidationError(c, err)
		return
	}

	// create the user
	u, err := h.svc.createUser(c.Request.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, ErrEmailInUse):
			render.ConflictResponseError(c, "email already in use", err)
		default:
			slog.Error("failed to create user", "error", err)
			render.InternalServerError(c, "failed to create user", err)
		}
		return
	}

	slog.Info("user created successfully", "user_id", u.ID)
	render.OK(c, gin.H{
		"message": "user created successfully",
		"user":    toUserResp(u),
	})
}

func (h *UserHandler) DeactivateReactivateUser(c *gin.Context) {
	// Get the user ID and action from the URL parameters
	id := c.Param("id")
	action := c.Param("action") // Remove the leading slash from the action
	if len(action) < 2 {
		render.BadRequestError(c, "invalid action", errors.New("action must be 'deactivate' or 'reactivate' or 'role'"))
		return
	}

	action = action[1:] // Remove the leading slash from the action
	isActive := true

	if _, err := uuid.Parse(id); err != nil {
		render.BadRequestError(c, "invalid user id", err)
		return
	}

	if action != "deactivate" && action != "reactivate" && action != "role" {
		slog.Info("invalid action for user", "user_id", id, "action", action)
		render.BadRequestError(c, "invalid action", errors.New("action must be 'deactivate', 'reactivate' or 'role'"))
		return
	}

	if action == "deactivate" {
		isActive = false
	}

	if action == "role" {
		var req UpdateUserRoleRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			render.ValidationError(c, err)
			return
		}
		if err := h.svc.updateUserRole(c.Request.Context(), id, req); err != nil {
			switch {
			case errors.Is(err, ErrNotFound):
				render.NotFoundError(c, "user not found", err)
			case errors.Is(err, ErrLastAdmin):
				render.ConflictResponseError(c, "cannot remove admin role from the last remaining admin", err)
			default:
				slog.Error("failed to update user role", "user_id", id, "error", err)
				render.InternalServerError(c, "failed to update user role", err)
			}
			return
		}
		slog.Info("user role updated successfully", "user_id", id)
		render.OK(c, gin.H{
			"message": "user role updated successfully",
		})
		return
	}

	if action == "deactivate" {
		if err := h.svc.deactivateUser(c.Request.Context(), id); err != nil {
			slog.Error("failed to deactivate user", "user_id", id, "error", err)
			if errors.Is(err, ErrNotFound) {
				render.NotFoundError(c, "user not found", err)
				return
			}
			render.InternalServerError(c, "failed to deactivate user", err)
			return
		}
	} else {
		if _, err := h.svc.updateByID(c.Request.Context(), id, UpdateUserRequest{IsActive: &isActive}); err != nil {
			slog.Error("failed to reactivate user", "user_id", id, "error", err)
			if errors.Is(err, ErrNotFound) {
				render.NotFoundError(c, "user not found", err)
				return
			}
			render.InternalServerError(c, "failed to reactivate user", err)
			return
		}
	}

	// Log the action and return a success response
	slog.Info("user "+action+"d"+" successfully", "user_id", id)
	render.OK(c, gin.H{
		"message": "user " + action + "d" + " successfully",
	})
}

func (h *UserHandler) FindAllLoginUsers(c *gin.Context) {
	users, err := h.svc.findAllWithSessions(c.Request.Context())
	if err != nil {
		slog.Error("failed to fetch users with sessions", "error", err)
		render.InternalServerError(c, "failed to fetch users with sessions", err)
		return
	}
	render.OK(c, gin.H{
		"users": toUserResps(users),
	})
}

func (h *UserHandler) GetUserByEmail(c *gin.Context) {}

func (h *UserHandler) UpdateUserPassword(c *gin.Context) {
	var req UpdateUserPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		render.ValidationError(c, err)
		return
	}

	// check if the password is the same as the current password
	id := c.GetString(authctx.ContextKeyUID)

	// convert id to uuid.UUID
	uuidID, err := uuid.Parse(id)
	if err != nil {
		slog.Error("failed to parse user id", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to parse user id", err)
		return
	}

	// fetch the user by ID
	user, err := h.svc.getByID(c.Request.Context(), id)
	if err != nil {
		slog.Error("failed to fetch user", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to fetch user", err)
		return
	}

	if !utils.VerifyPassword(user.PasswordHash, req.CurrentPassword) {
		render.ForbiddenResponseError(c, "current password is incorrect", errors.New("password is incorrect"))
		return
	}

	// update the user password
	if err := h.svc.updatePassword(c.Request.Context(), id, req.NewPassword); err != nil {
		slog.Error("failed to update user password", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to update user password", err)
		return
	}

	// revoke all sessions for the user
	if err := h.svc.sessionRevoker.DeleteSessionsByUserID(c.Request.Context(), uuidID); err != nil {
		slog.Error("failed to revoke sessions for user", "user_id", id, "error", err)
		render.InternalServerError(c, "failed to revoke sessions for user", err)
		return
	}

	slog.Info("user password updated successfully", "user_id", id)
	render.OK(c, gin.H{
		"message": "user password updated successfully",
	})

}

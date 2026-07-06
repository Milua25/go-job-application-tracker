package audit

import (
	"log/slog"
	"strconv"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/render"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AuditHandler struct {
	svc *auditService
}

func NewAuditHandler(store Repository) *AuditHandler {
	return &AuditHandler{svc: newAuditService(store)}
}

// RegisterRoutes registers the admin-only audit log query endpoint.
func (h *AuditHandler) RegisterRoutes(r gin.IRouter, adminMiddleware gin.HandlerFunc) {
	g := r.Group("/audit-logs", adminMiddleware)
	g.GET("", h.ListAuditLogs)
}

// ListAuditLogs returns a paginated, filterable view of the audit trail.
// Supported query params: actor_user_id, method, route, from, to (RFC3339),
// page, limit.
func (h *AuditHandler) ListAuditLogs(c *gin.Context) {
	var params ListParams

	if v := c.Query("actor_user_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			render.BadRequestError(c, "invalid actor_user_id", err)
			return
		}
		params.ActorUserID = &id
	}

	params.Method = c.Query("method")
	params.Route = c.Query("route")

	if v := c.Query("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			render.BadRequestError(c, "invalid from timestamp, expected RFC3339", err)
			return
		}
		params.From = &t
	}
	if v := c.Query("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			render.BadRequestError(c, "invalid to timestamp, expected RFC3339", err)
			return
		}
		params.To = &t
	}

	params.Page, _ = strconv.Atoi(c.Query("page"))
	params.Limit, _ = strconv.Atoi(c.Query("limit"))

	logs, total, err := h.svc.list(c.Request.Context(), &params)
	if err != nil {
		slog.Error("failed to list audit logs", "error", err)
		render.InternalServerError(c, "failed to list audit logs", err)
		return
	}

	render.OK(c, gin.H{
		"message":    "audit logs retrieved successfully",
		"audit_logs": toResps(logs),
		"total":      total,
		"page":       params.Page,
		"limit":      params.Limit,
	})
}

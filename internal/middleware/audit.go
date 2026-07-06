package middleware

import (
	"log/slog"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/audit"
	"github.com/Milua25/go-job-application-tracker/internal/authctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var auditedMethods = map[string]bool{
	"POST":   true,
	"PUT":    true,
	"PATCH":  true,
	"DELETE": true,
}

// AuditMiddleware records every successful mutating request (POST/PUT/PATCH/
// DELETE that returned a 2xx) to the audit log: who made it (if
// authenticated), which route and path, and from where. It runs the rest of
// the chain first so the response status and any actor set by AuthMiddleware
// are available by the time it logs. A failure to write the audit entry is
// logged but never fails the original request.
func AuditMiddleware(store audit.Repository) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		if !auditedMethods[c.Request.Method] {
			return
		}
		status := c.Writer.Status()
		if status < 200 || status >= 300 {
			return
		}

		entry := &audit.AuditLog{
			ID:         uuid.New(),
			ActorEmail: c.GetString(authctx.ContextKeyEmail),
			Method:     c.Request.Method,
			Route:      c.FullPath(),
			Path:       c.Request.URL.Path,
			StatusCode: status,
			IPAddress:  c.ClientIP(),
			UserAgent:  c.Request.UserAgent(),
			CreatedAt:  time.Now(),
		}

		if uid := c.GetString(authctx.ContextKeyUID); uid != "" {
			if id, err := uuid.Parse(uid); err == nil {
				entry.ActorUserID = &id
			}
		}
		if id := c.Param("id"); id != "" {
			entry.ResourceID = &id
		}

		if err := store.Create(c.Request.Context(), entry); err != nil {
			slog.Error("failed to write audit log", "route", entry.Route, "error", err)
		}
	}
}

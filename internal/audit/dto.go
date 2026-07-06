package audit

import "time"

// AuditLogResponse is the JSON representation of an AuditLog returned by
// the admin query endpoint.
type AuditLogResponse struct {
	ID          string    `json:"id"`
	ActorUserID string    `json:"actor_user_id,omitempty"`
	ActorEmail  string    `json:"actor_email,omitempty"`
	Method      string    `json:"method"`
	Route       string    `json:"route"`
	Path        string    `json:"path"`
	ResourceID  string    `json:"resource_id,omitempty"`
	StatusCode  int       `json:"status_code"`
	IPAddress   string    `json:"ip_address"`
	UserAgent   string    `json:"user_agent"`
	CreatedAt   time.Time `json:"created_at"`
}

func toResp(l *AuditLog) AuditLogResponse {
	resp := AuditLogResponse{
		ID:         l.ID.String(),
		ActorEmail: l.ActorEmail,
		Method:     l.Method,
		Route:      l.Route,
		Path:       l.Path,
		StatusCode: l.StatusCode,
		IPAddress:  l.IPAddress,
		UserAgent:  l.UserAgent,
		CreatedAt:  l.CreatedAt,
	}
	if l.ActorUserID != nil {
		resp.ActorUserID = l.ActorUserID.String()
	}
	if l.ResourceID != nil {
		resp.ResourceID = *l.ResourceID
	}
	return resp
}

func toResps(logs []*AuditLog) []AuditLogResponse {
	resps := make([]AuditLogResponse, len(logs))
	for i, l := range logs {
		resps[i] = toResp(l)
	}
	return resps
}

package audit

import (
	"time"

	"github.com/google/uuid"
)

// AuditLog records a single mutating HTTP request. Entries are immutable
// once written: ActorEmail is captured at the time of the action so the
// trail still reads correctly even if the actor's account is later deleted
// (ActorUserID becomes NULL via ON DELETE SET NULL, ActorEmail does not).
type AuditLog struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"    json:"id"`
	ActorUserID *uuid.UUID `gorm:"type:uuid;index"         json:"actor_user_id,omitempty"`
	ActorEmail  string     `gorm:"size:254"                json:"actor_email,omitempty"`
	Method      string     `gorm:"size:10;not null"        json:"method"`
	Route       string     `gorm:"size:255;not null;index" json:"route"`
	Path        string     `gorm:"size:2048;not null"      json:"path"`
	ResourceID  *string    `gorm:"size:255"                json:"resource_id,omitempty"`
	StatusCode  int        `gorm:"not null"                json:"status_code"`
	IPAddress   string     `gorm:"size:64"                 json:"ip_address"`
	UserAgent   string     `gorm:"size:512"                json:"user_agent"`
	CreatedAt   time.Time  `gorm:"index"                   json:"created_at"`
}

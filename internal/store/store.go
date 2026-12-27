// Package store keeps the console's state in PostgreSQL: sign-in sessions,
// the audit log, settings, code hosts, repositories, tasks and their events.
package store

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned when a record does not exist (or has expired).
var ErrNotFound = errors.New("store: not found")

// Session is a signed-in user. Only the SHA-256 of the session cookie is
// stored, so the table can't be used to sign in.
type Session struct {
	ID        int64
	Subject   string
	Email     string
	Name      string
	Groups    []string
	Verified  bool
	CSRF      string
	Created   time.Time
	Expires   time.Time
	LastSeen  time.Time
	IP        string
	UserAgent string
	// Role is worked out on every request from the sign-in rules; it is
	// not stored.
	Role string
	// Token is set when the request came with an API token instead of a
	// session cookie. It is not stored.
	Token *APIToken
}

// AuditEntry is one audit log record.
type AuditEntry struct {
	ID      int64          `json:"id"`
	At      time.Time      `json:"at"`
	Actor   string         `json:"actor"`
	Action  string         `json:"action"`
	Target  string         `json:"target"`
	Details map[string]any `json:"details"`
}

// Settings keys.
const (
	SettingLicenseKey = "license_key"
)

// Store is the console's state.
type Store interface {
	TaskStore
	ModelStore
	ScheduleStore
	FindingStore
	PullRequestStore
	TokenStore
	NotificationStore

	CreateSession(ctx context.Context, hash []byte, s Session) error
	// GetSession returns an unexpired session.
	GetSession(ctx context.Context, hash []byte) (*Session, error)
	// TouchSession records activity from ip.
	TouchSession(ctx context.Context, hash []byte, ip string) error
	DeleteSession(ctx context.Context, hash []byte) error
	// DeleteExpiredSessions removes expired sessions and says how many.
	DeleteExpiredSessions(ctx context.Context) (int, error)

	// Audit records an action. It is always recorded; viewing the log is a
	// paid feature. With WithAuditToken, the entry names the token.
	Audit(ctx context.Context, actor, action, target string, details map[string]any) error
	// ListAudit returns the newest entries first.
	ListAudit(ctx context.Context, limit int) ([]AuditEntry, error)

	// GetSetting returns ErrNotFound for a key that was never set.
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
	DeleteSetting(ctx context.Context, key string) error

	Ping(ctx context.Context) error
	Close()
}

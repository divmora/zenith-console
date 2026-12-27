package store

import (
	"context"
	"maps"
	"slices"
	"time"
)

// Scopes of an API token. Each allows only what it names: a token that
// creates tasks can't read others without ScopeRead.
const (
	ScopeRead    = "read"          // repositories, models, tasks, their events and diffs, findings
	ScopeCreate  = "tasks:create"  // create tasks and scans, start work on findings, cancel tasks
	ScopeApprove = "tasks:approve" // approve plans or ask for a new one
	ScopePublish = "tasks:publish" // open pull requests
)

// Scopes lists every scope.
var Scopes = []string{ScopeRead, ScopeCreate, ScopeApprove, ScopePublish}

// APIToken lets a script use the API. Only the SHA-256 of the token itself
// is stored.
type APIToken struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Service tokens act as themselves (ServiceActor), not as a person.
	Service bool `json:"service"`
	// The owner of a personal token, as of their last sign-in: the sign-in
	// rules are checked with it on every request.
	Subject  string   `json:"-"`
	Email    string   `json:"email,omitempty"`
	Groups   []string `json:"-"`
	Verified bool     `json:"-"`
	Scopes   []string `json:"scopes"`
	// RepoIDs limits the token to these repositories; empty means all.
	// Removed repositories stay in it, so the limit never goes away.
	RepoIDs    []string   `json:"repo_ids"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// ServiceActor is who a service token acts as in tasks and the audit log.
func (t APIToken) ServiceActor() string { return "service:" + t.Name }

// Allows reports whether the token may touch the repository. A nil token (a
// signed-in person) may touch all of them.
func (t *APIToken) Allows(repoID string) bool {
	return t == nil || len(t.RepoIDs) == 0 || repoID != "" && slices.Contains(t.RepoIDs, repoID)
}

// Limit is the token's repositories, or nil when it isn't limited.
func (t *APIToken) Limit() []string {
	if t == nil {
		return nil
	}
	return t.RepoIDs
}

func (t APIToken) clone() APIToken {
	t.Groups, t.Scopes, t.RepoIDs = slices.Clone(list(t.Groups)), slices.Clone(list(t.Scopes)), slices.Clone(list(t.RepoIDs))
	return t
}

// TokenStore keeps API tokens.
type TokenStore interface {
	// CreateToken sets the token's ID and creation time.
	CreateToken(ctx context.Context, hash []byte, t APIToken) (APIToken, error)
	// GetToken returns an unexpired token by its hash.
	GetToken(ctx context.Context, hash []byte) (APIToken, error)
	// TouchToken records that the token was used.
	TouchToken(ctx context.Context, id string) error
	// ListTokens returns every token, expired ones too, newest first.
	ListTokens(ctx context.Context) ([]APIToken, error)
	DeleteToken(ctx context.Context, id string) error
	// UpdateTokenOwner brings a person's tokens up to date with what the
	// identity provider said at their latest sign-in.
	UpdateTokenOwner(ctx context.Context, subject, email string, groups []string, verified bool) error
}

type auditTokenKey struct{}

// WithAuditToken makes Audit name the API token behind the actions of ctx.
func WithAuditToken(ctx context.Context, t APIToken) context.Context {
	return context.WithValue(ctx, auditTokenKey{}, t)
}

// auditDetails is details (never nil) with the API token of ctx, if any.
func auditDetails(ctx context.Context, details map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, details)
	if t, ok := ctx.Value(auditTokenKey{}).(APIToken); ok {
		out["api_token"], out["api_token_id"] = t.Name, t.ID
	}
	return out
}

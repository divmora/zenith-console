// Package license checks Divmora licence keys for Zenith Console and turns
// them into paid features and limits.
//
// The console works without a key: that is the free core. A valid key
// unlocks paid features and raises the limits. An expired key keeps
// working for a grace period, then the console falls back to the free core;
// it never stops working or locks data away.
//
// Paid features need a key in every environment (development and CI
// included): the line between free and paid is by feature, not by
// environment.
package license

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	lg "github.com/divmora/license-go/pkg/license"
)

// Product is the product ID licence keys must carry.
const Product = "zenith-console"

// Feature is a paid capability unlocked by a licence key.
type Feature string

// Paid features. Free-core capabilities (one code host, UI/API/issue
// triggers, plan approval, live view, publish, the Docker executor, the
// model proxy, built-in personas, OIDC sign-in) are not listed: they never
// need a key.
const (
	Hosts      Feature = "hosts"      // more than one code host, bot identities
	Schedules  Feature = "schedules"  // scheduled and recurring persona runs
	Kubernetes Feature = "kubernetes" // the Kubernetes executor
	Parallel   Feature = "parallel"   // more than one task at a time, priorities
	Budgets    Feature = "budgets"    // per-team and per-repository token and cost budgets
	Policies   Feature = "policies"   // organisation-wide custom personas and task policies
	SSORules   Feature = "sso_rules"  // domain and group sign-in rules, approver roles
	Metrics    Feature = "metrics"    // long history and metrics
	Audit      Feature = "audit"      // audit log view and export
	Egress     Feature = "egress"     // network egress allowlist for sandboxes
)

// All lists every paid feature.
var All = []Feature{Hosts, Schedules, Kubernetes, Parallel, Budgets, Policies, SSORules, Metrics, Audit, Egress}

// Titles are human-readable names for error messages and the status API.
var Titles = map[Feature]string{
	Hosts:      "Multiple code hosts and bot identities",
	Schedules:  "Scheduled and recurring persona runs",
	Kubernetes: "Kubernetes executor",
	Parallel:   "Parallel tasks and priorities",
	Budgets:    "Token and cost budgets",
	Policies:   "Organisation-wide personas and task policies",
	SSORules:   "SSO domain and group rules, approver roles",
	Metrics:    "Long history and metrics",
	Audit:      "Audit log",
	Egress:     "Sandbox egress allowlist",
}

// Tiers maps a plan to the features it includes. They must match the
// licence portal's product catalogue: the portal writes only add-ons into
// a key's "features", so what a plan includes is implied here.
var Tiers = lg.TierFeatures{
	"enterprise": {"*"},
	"trial":      {"*"},
}

// Grace is how long an expired key keeps working when the key sets none.
const Grace = 14 * 24 * time.Hour

// Limits are plan limits. Zero means unlimited.
type Limits struct {
	// Concurrency is how many tasks may run at once.
	Concurrency int `json:"concurrency"`
	// Hosts is how many code host connections may be configured.
	Hosts int `json:"hosts"`
	// RetentionDays is how long task history is kept.
	RetentionDays int `json:"retention_days"`
}

// Free is the free core: no key, an invalid key, or an expired key past
// grace.
var Free = Limits{Concurrency: 1, Hosts: 1, RetentionDays: 30}

// planLimits are the defaults per plan; a key's own "limits" claim
// overrides them.
var planLimits = map[string]Limits{
	"enterprise": {},
	"trial":      {},
}

// ErrFormat is returned for an empty key.
var ErrFormat = errors.New("not a Divmora license key")

// State is the licence state.
type State string

// Licence states.
const (
	None    State = "none"    // no key: free core
	Active  State = "active"  // valid
	InGrace State = "grace"   // expired, still within the grace period
	Expired State = "expired" // past grace: free core
	Invalid State = "invalid" // could not be verified: free core
)

// Status is the licence status reported by the API.
type Status struct {
	State      State     `json:"state"`
	Source     string    `json:"source,omitempty"`
	ID         string    `json:"id,omitempty"`
	Customer   string    `json:"customer,omitempty"`
	Plan       string    `json:"plan,omitempty"`
	Expires    time.Time `json:"expires_at,omitzero"`
	GraceUntil time.Time `json:"grace_until,omitzero"`
	Features   []Feature `json:"features"`
	Limits     Limits    `json:"limits"`
	Error      string    `json:"error,omitempty"`
}

// Manager holds the installed licence. It is safe for concurrent use, and
// a nil Manager is the free core.
type Manager struct {
	v   *lg.Validator
	now func() time.Time

	mu     sync.RWMutex
	claims *lg.Claims
	source string
	err    error
}

// New returns a Manager that verifies keys with v.
func New(v *lg.Validator) *Manager { return &Manager{v: v, now: time.Now} }

// NewValidator returns a validator for console keys signed by ring.
// Expired keys still verify so the grace period can apply.
func NewValidator(ring *lg.KeyRing) (*lg.Validator, error) {
	return lg.NewValidatorWithKeyRing(ring, lg.WithProduct(Product), lg.WithAllowExpired(true))
}

// SetClock replaces the clock (tests).
func (m *Manager) SetClock(now func() time.Time) { m.now = now }

// Verify checks key without installing it.
func (m *Manager) Verify(key string) error {
	k := strings.TrimSpace(key)
	if k == "" {
		return ErrFormat
	}
	_, err := m.v.Verify(k)
	return err
}

// Install verifies and installs key. An empty key removes the licence.
func (m *Manager) Install(key, source string) error {
	var c *lg.Claims
	if k := strings.TrimSpace(key); k != "" {
		var err error
		if c, err = m.v.Verify(k); err != nil {
			return err
		}
	} else {
		source = ""
	}
	m.mu.Lock()
	m.claims, m.source, m.err = c, source, nil
	m.mu.Unlock()
	return nil
}

// Fail records a key that could not be verified; the console runs the
// free core.
func (m *Manager) Fail(source string, err error) {
	m.mu.Lock()
	m.claims, m.source, m.err = nil, source, err
	m.mu.Unlock()
}

// Source is where the installed key came from ("env", "settings"), or "".
func (m *Manager) Source() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.source
}

func grace(c *lg.Claims) time.Duration {
	if c.GracePeriodDays > 0 {
		return time.Duration(c.GracePeriodDays) * 24 * time.Hour
	}
	return Grace
}

func (m *Manager) state() (State, *lg.Claims) {
	if m.claims == nil {
		if m.err != nil {
			return Invalid, nil
		}
		return None, nil
	}
	c, now := m.claims, m.now()
	switch {
	case !c.NotBefore.IsZero() && now.Before(c.NotBefore):
		return Invalid, c
	case c.ExpiresAt.IsZero() || now.Before(c.ExpiresAt):
		return Active, c
	case now.Before(c.ExpiresAt.Add(grace(c))):
		return InGrace, c
	}
	return Expired, c
}

func usable(st State) bool { return st == Active || st == InGrace }

// Has reports whether the installed licence grants f right now.
func (m *Manager) Has(f Feature) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, c := m.state()
	return usable(st) && c.HasFeatureWithTiers(string(f), Tiers)
}

// Limits returns the limits in force right now.
func (m *Manager) Limits() Limits {
	if m == nil {
		return Free
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, c := m.state()
	if !usable(st) {
		return Free
	}
	return limitsFor(c)
}

func limitsFor(c *lg.Claims) Limits {
	l, ok := planLimits[strings.ToLower(c.Plan)]
	if !ok {
		// An unknown plan keeps the free limits unless the key states its own.
		l = Free
	}
	// The licence portal writes -1 for "unlimited"; here that is 0.
	for name, dst := range map[string]*int{"concurrency": &l.Concurrency, "hosts": &l.Hosts, "retention_days": &l.RetentionDays} {
		if v, ok := c.Limits[name]; ok {
			*dst = max(int(v), 0)
		}
	}
	return l
}

// Status reports the licence for the API.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{State: None, Features: []Feature{}, Limits: Free}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, c := m.state()
	out := Status{State: st, Source: m.source, Features: []Feature{}, Limits: Free}
	if m.err != nil {
		out.Error = m.err.Error()
	}
	if c != nil {
		out.ID, out.Customer, out.Plan, out.Expires = c.ID, c.Customer.Name, c.Plan, c.ExpiresAt
		if !c.ExpiresAt.IsZero() {
			out.GraceUntil = c.ExpiresAt.Add(grace(c))
		}
		if usable(st) {
			out.Limits = limitsFor(c)
			for _, f := range All {
				if c.HasFeatureWithTiers(string(f), Tiers) {
					out.Features = append(out.Features, f)
				}
			}
		}
	}
	return out
}

// Error is returned when a paid feature is used without a licence for it.
type Error struct{ Feature Feature }

func (e *Error) Error() string {
	return fmt.Sprintf("%s needs a Divmora licence with the %q feature (contact licensing@divmora.com)", Titles[e.Feature], e.Feature)
}

// Require returns an *Error unless the licence grants f.
func (m *Manager) Require(f Feature) error {
	if m.Has(f) {
		return nil
	}
	return &Error{Feature: f}
}

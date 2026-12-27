package store

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Memory is an in-memory Store for tests and local experiments. It loses
// everything on restart.
type Memory struct {
	mu       sync.Mutex
	now      func() time.Time
	nextID   int64
	sessions map[string]Session
	audit    []AuditEntry
	settings map[string]string
	hosts    map[string]Host
	repos    map[string]Repo
	tasks    map[string]*memTask
	events   map[string][]TaskEvent
	delivery map[string]time.Time
	profiles map[string]ModelProfile
	sched    map[string]Schedule
	scans    map[areaKey]AreaScan
	findings map[string]*memFinding
	pulls    map[string]*PullRequest
	// ciChecked is when each pull request's CI was last checked.
	ciChecked map[string]time.Time
	reviewed  map[string]bool // pull request ID + " " + comment ID
	tokens    map[string]*memToken

	channels    []NotificationChannel
	subscribers map[string]Subscriber
	notices     []Notification
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{now: time.Now, sessions: map[string]Session{}, settings: map[string]string{}}
}

// SetClock replaces the clock (tests).
func (m *Memory) SetClock(now func() time.Time) { m.now = now }

func (m *Memory) CreateSession(_ context.Context, hash []byte, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	s.ID = m.nextID
	s.Created = m.now().UTC()
	s.LastSeen = s.Created
	s.Groups = slices.Clone(s.Groups)
	m.sessions[string(hash)] = s
	return nil
}

func (m *Memory) GetSession(_ context.Context, hash []byte) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[string(hash)]
	if !ok || !m.now().Before(s.Expires) {
		return nil, ErrNotFound
	}
	s.Groups = slices.Clone(s.Groups)
	return &s, nil
}

func (m *Memory) TouchSession(_ context.Context, hash []byte, ip string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[string(hash)]
	if !ok {
		return ErrNotFound
	}
	s.LastSeen = m.now().UTC()
	if ip != "" {
		s.IP = ip
	}
	m.sessions[string(hash)] = s
	return nil
}

func (m *Memory) DeleteSession(_ context.Context, hash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, string(hash))
	return nil
}

func (m *Memory) DeleteExpiredSessions(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, s := range m.sessions {
		if !m.now().Before(s.Expires) {
			delete(m.sessions, k)
			n++
		}
	}
	return n, nil
}

func (m *Memory) Audit(ctx context.Context, actor, action, target string, details map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	m.audit = append(m.audit, AuditEntry{ID: m.nextID, At: m.now().UTC(), Actor: actor, Action: action, Target: target, Details: auditDetails(ctx, details)})
	return nil
}

func (m *Memory) ListAudit(_ context.Context, limit int) ([]AuditEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditEntry, 0, min(limit, len(m.audit)))
	for i := len(m.audit) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.audit[i])
	}
	return out, nil
}

func (m *Memory) GetSetting(_ context.Context, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.settings[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *Memory) SetSetting(_ context.Context, key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings[key] = value
	return nil
}

func (m *Memory) DeleteSetting(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.settings, key)
	return nil
}

func (m *Memory) Ping(context.Context) error { return nil }

func (m *Memory) Close() {}

package store

import (
	"context"
	"sort"

	"github.com/google/uuid"
)

type memToken struct {
	APIToken
	hash string
	seq  int64
}

func (m *Memory) CreateToken(_ context.Context, hash []byte, t APIToken) (APIToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens == nil {
		m.tokens = map[string]*memToken{}
	}
	m.nextID++
	t = t.clone()
	t.ID, t.CreatedAt, t.LastUsedAt = uuid.NewString(), m.now().UTC(), nil
	m.tokens[t.ID] = &memToken{APIToken: t, hash: string(hash), seq: m.nextID}
	return t.clone(), nil
}

func (m *Memory) GetToken(_ context.Context, hash []byte) (APIToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if t.hash == string(hash) && m.now().Before(t.ExpiresAt) {
			return t.clone(), nil
		}
	}
	return APIToken{}, ErrNotFound
}

func (m *Memory) TouchToken(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return ErrNotFound
	}
	t.LastUsedAt = new(m.now().UTC())
	return nil
}

func (m *Memory) ListTokens(context.Context) ([]APIToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := make([]*memToken, 0, len(m.tokens))
	for _, t := range m.tokens {
		all = append(all, t)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq > all[j].seq })
	out := make([]APIToken, 0, len(all))
	for _, t := range all {
		out = append(out, t.clone())
	}
	return out, nil
}

func (m *Memory) DeleteToken(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tokens[id]; !ok {
		return ErrNotFound
	}
	delete(m.tokens, id)
	return nil
}

func (m *Memory) UpdateTokenOwner(_ context.Context, subject, email string, groups []string, verified bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if !t.Service && t.Subject == subject {
			t.Email, t.Groups, t.Verified = email, append([]string{}, groups...), verified
		}
	}
	return nil
}

package store

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (m *Memory) CreateChannel(_ context.Context, c NotificationChannel) (NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c = c.clone()
	c.ID, c.CreatedAt = uuid.NewString(), m.now().UTC()
	c.SummaryFrom = c.CreatedAt
	m.channels = append(m.channels, c)
	return c.clone(), nil
}

func (m *Memory) channel(id string) int {
	return slices.IndexFunc(m.channels, func(c NotificationChannel) bool { return c.ID == id })
}

func (m *Memory) UpdateChannel(_ context.Context, c NotificationChannel) (NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.channel(c.ID)
	if i < 0 {
		return NotificationChannel{}, ErrNotFound
	}
	old := m.channels[i]
	c = c.clone()
	c.CreatedBy, c.CreatedAt, c.SummaryFrom = old.CreatedBy, old.CreatedAt, old.SummaryFrom
	if old.Summary == "" {
		c.SummaryFrom = m.now().UTC()
	}
	m.channels[i] = c
	return c.clone(), nil
}

func (m *Memory) GetChannel(_ context.Context, id string) (NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.channel(id); i >= 0 {
		return m.channels[i].clone(), nil
	}
	return NotificationChannel{}, ErrNotFound
}

func (m *Memory) ListChannels(context.Context) ([]NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []NotificationChannel{}
	for _, c := range m.channels {
		out = append(out, c.clone())
	}
	return out, nil
}

func (m *Memory) DeleteChannel(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.channel(id)
	if i < 0 {
		return ErrNotFound
	}
	m.channels = slices.Delete(m.channels, i, i+1)
	m.notices = slices.DeleteFunc(m.notices, func(n Notification) bool { return n.ChannelID == id })
	return nil
}

func (m *Memory) GetSubscriber(_ context.Context, subject string) (Subscriber, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.subscribers[subject]; ok {
		return s.clone(), nil
	}
	return Subscriber{}, ErrNotFound
}

func (m *Memory) PutSubscriber(_ context.Context, s Subscriber) (Subscriber, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.subscribers == nil {
		m.subscribers = map[string]Subscriber{}
	}
	s = s.clone()
	s.SummaryFrom = m.now().UTC()
	if old := m.subscribers[s.Subject]; old.Summary != "" {
		s.SummaryFrom = old.SummaryFrom
	}
	m.subscribers[s.Subject] = s
	return s.clone(), nil
}

func (m *Memory) ListSubscribers(context.Context) ([]Subscriber, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Subscriber{}
	for _, s := range m.subscribers {
		out = append(out, s.clone())
	}
	slices.SortFunc(out, func(a, b Subscriber) int { return cmp.Compare(a.Subject, b.Subject) })
	return out, nil
}

func (m *Memory) UpdateSubscriberIdentity(_ context.Context, subject, email string, groups []string, verified bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.subscribers[subject]; ok {
		s.Email, s.Groups, s.Verified = email, slices.Clone(groups), verified
		m.subscribers[subject] = s
	}
	return nil
}

func (m *Memory) PendingNotices(_ context.Context, limit int) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Task{}
	for _, t := range m.tasks {
		if t.noticePending {
			out = append(out, m.view(t))
		}
	}
	slices.SortFunc(out, func(a, b Task) int { return cmp.Or(a.FinishedAt.Compare(*b.FinishedAt), cmp.Compare(a.ID, b.ID)) })
	return out[:min(limit, len(out))], nil
}

func (m *Memory) AddTaskNotices(_ context.Context, t Task, ns []Notification) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mt, ok := m.tasks[t.ID]
	if !ok || !mt.noticePending || mt.Status != t.Status || !mt.FinishedAt.Equal(*t.FinishedAt) {
		return nil
	}
	mt.noticePending = false
	for _, n := range ns {
		if _, err := m.addNotification(n); err != nil {
			return err
		}
	}
	return nil
}

func (m *Memory) addNotification(n Notification) (Notification, error) {
	if _, ok := m.subscribers[n.Subject]; !ok && m.channel(n.ChannelID) < 0 {
		return n, ErrNotFound
	}
	n.ID, n.CreatedAt, n.Status, n.Message = uuid.NewString(), m.now().UTC(), NotificationQueued, slices.Clone(n.Message)
	n.NextAttemptAt = n.CreatedAt
	m.notices = append(m.notices, n)
	return n, nil
}

func (m *Memory) AddNotification(_ context.Context, n Notification) (Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.addNotification(n)
}

func (m *Memory) AddSummary(_ context.Context, n Notification, from, to time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.subscribers[n.Subject]; ok {
		if s.Summary == "" || !s.SummaryFrom.Equal(from) {
			return nil
		}
		s.SummaryFrom = to
		m.subscribers[n.Subject] = s
	} else if i := m.channel(n.ChannelID); i >= 0 {
		if m.channels[i].Summary == "" || !m.channels[i].SummaryFrom.Equal(from) {
			return nil
		}
		m.channels[i].SummaryFrom = to
	} else {
		return nil
	}
	if len(n.Message) == 0 {
		return nil
	}
	_, err := m.addNotification(n)
	return err
}

func (m *Memory) CountNewFindings(_ context.Context, from, to time.Time, repoIDs []string) ([]FindingCount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	counts := map[FindingCount]int{}
	for _, f := range m.findings {
		if f.FirstSeenAt.Before(from) || !f.FirstSeenAt.Before(to) || f.Status != FindingOpen && f.Status != FindingInProgress ||
			len(repoIDs) > 0 && !slices.Contains(repoIDs, f.RepoID) {
			continue
		}
		counts[FindingCount{RepoID: f.RepoID, RepoPath: m.repos[f.RepoID].Path, Severity: string(f.Severity)}]++
	}
	out := []FindingCount{}
	for c, n := range counts {
		c.Count = n
		out = append(out, c)
	}
	names := severityNames()
	slices.SortFunc(out, func(a, b FindingCount) int {
		return cmp.Or(strings.Compare(a.RepoPath, b.RepoPath), strings.Compare(a.RepoID, b.RepoID), cmp.Compare(slices.Index(names, a.Severity), slices.Index(names, b.Severity)))
	})
	return out, nil
}

// notification is n as the API shows it, with its recipient.
func (m *Memory) notification(n Notification) Notification {
	n.Recipient, n.Message = m.subscribers[n.Subject].Email, slices.Clone(n.Message)
	if i := m.channel(n.ChannelID); i >= 0 {
		n.Recipient = m.channels[i].Name
	}
	return n
}

func (m *Memory) ClaimNotifications(_ context.Context, retry time.Time, limit int) ([]Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Notification{}
	for i := range m.notices {
		n := &m.notices[i]
		if len(out) < limit && n.Status == NotificationQueued && !n.NextAttemptAt.After(m.now()) {
			n.Attempts++
			n.NextAttemptAt = retry.UTC()
			out = append(out, m.notification(*n))
		}
	}
	return out, nil
}

func (m *Memory) FinishNotification(_ context.Context, n Notification, problem string, next *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.notices {
		x := &m.notices[i]
		if x.ID != n.ID || x.Attempts != n.Attempts || x.Status != NotificationQueued {
			continue
		}
		x.Error = problem
		switch {
		case problem == "":
			x.Status, x.SentAt = NotificationSent, new(m.now().UTC())
		case next == nil:
			x.Status = NotificationFailed
		default:
			x.NextAttemptAt = next.UTC()
		}
	}
	return nil
}

func (m *Memory) RetryNotification(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.notices {
		n := &m.notices[i]
		if n.ID != id {
			continue
		}
		if n.Status != NotificationFailed {
			return ErrConflict
		}
		n.Status, n.Attempts, n.NextAttemptAt = NotificationQueued, 0, m.now().UTC()
		return nil
	}
	return ErrNotFound
}

func (m *Memory) ListNotifications(_ context.Context, status string, limit int) ([]Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Notification{}
	for i := len(m.notices) - 1; i >= 0 && len(out) < limit; i-- {
		if status == "" || m.notices[i].Status == status {
			out = append(out, m.notification(m.notices[i]))
		}
	}
	return out, nil
}

func (m *Memory) DeleteNotificationsBefore(_ context.Context, t time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notices = slices.DeleteFunc(m.notices, func(n Notification) bool { return n.Status != NotificationQueued && n.CreatedAt.Before(t) })
	return nil
}

package store

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

func (m *Memory) CreateSchedule(_ context.Context, s Schedule) (Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	if _, ok := m.repos[s.RepoID]; !ok {
		return Schedule{}, ErrNotFound
	}
	if m.sched == nil {
		m.sched = map[string]Schedule{}
	}
	s.ID, s.CreatedAt = uuid.NewString(), m.now().UTC()
	m.sched[s.ID] = s
	return s, nil
}

func (m *Memory) GetSchedule(_ context.Context, id string) (Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sched[id]
	if !ok {
		return Schedule{}, ErrNotFound
	}
	return s, nil
}

func (m *Memory) ListSchedules(context.Context) ([]Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Schedule{}
	for _, s := range m.sched {
		if _, ok := m.repos[s.RepoID]; ok || m.repos == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || out[i].Name == out[j].Name && out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *Memory) UpdateSchedule(_ context.Context, s Schedule) (Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.sched[s.ID]
	if !ok {
		return Schedule{}, ErrNotFound
	}
	old.Name, old.Cron, old.Prompt, old.Persona, old.Model, old.ApprovePlan, old.Enabled, old.NextRunAt =
		s.Name, s.Cron, s.Prompt, s.Persona, s.Model, s.ApprovePlan, s.Enabled, s.NextRunAt
	m.sched[s.ID] = old
	return old, nil
}

func (m *Memory) DeleteSchedule(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sched[id]; !ok {
		return ErrNotFound
	}
	delete(m.sched, id)
	return nil
}

func (m *Memory) ClaimDueSchedule(_ context.Context, now time.Time, next func(Schedule) *time.Time) (*Schedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []Schedule
	for _, s := range m.sched {
		if _, ok := m.repos[s.RepoID]; !ok {
			continue
		}
		if s.Enabled && s.NextRunAt != nil && !s.NextRunAt.After(now) {
			due = append(due, s)
		}
	}
	if len(due) == 0 {
		return nil, nil
	}
	sort.Slice(due, func(i, j int) bool { return due[i].NextRunAt.Before(*due[j].NextRunAt) })
	s := due[0]
	at := now.UTC()
	s.LastRunAt, s.NextRunAt = &at, next(s)
	m.sched[s.ID] = s
	return &s, nil
}

func (m *Memory) SetScheduleTask(_ context.Context, id, taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sched[id]
	if !ok {
		return ErrNotFound
	}
	s.LastTaskID = taskID
	m.sched[id] = s
	return nil
}

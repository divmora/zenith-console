package store

import (
	"cmp"
	"context"
	"maps"
	"slices"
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
	s.Personas, s.Areas = slices.Clone(s.Personas), slices.Clone(s.Areas)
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
	old.Personas, old.Areas, old.MaxTokens = slices.Clone(s.Personas), slices.Clone(s.Areas), s.MaxTokens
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
	m.deleteSchedule(id)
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

// areaKey is the primary key of schedule_scans.
type areaKey struct{ schedule, persona, area string }

func keyOf(a AreaScan) areaKey { return areaKey{a.ScheduleID, a.Persona, a.Area} }

// deleteSchedule removes a schedule and what it scanned.
func (m *Memory) deleteSchedule(id string) {
	delete(m.sched, id)
	maps.DeleteFunc(m.scans, func(k areaKey, _ AreaScan) bool { return k.schedule == id })
}

func (m *Memory) ListAreaScans(_ context.Context, scheduleID string) ([]AreaScan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AreaScan{}
	for k, a := range m.scans {
		if scheduleID != "" && k.schedule != scheduleID {
			continue
		}
		if t, ok := m.tasks[a.TaskID]; ok {
			a.Status = t.Status
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b AreaScan) int {
		return cmp.Or(cmp.Compare(a.ScheduleID, b.ScheduleID), cmp.Compare(a.Persona, b.Persona), cmp.Compare(a.Area, b.Area))
	})
	return out, nil
}

func (m *Memory) StartAreaScan(_ context.Context, a AreaScan, t Task) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sched[a.ScheduleID]
	if !ok {
		return Task{}, ErrNotFound
	}
	t = m.insertTask(t)
	s.LastTaskID = t.ID
	m.sched[s.ID] = s
	m.setAreaScan(AreaScan{ScheduleID: a.ScheduleID, Persona: a.Persona, Area: a.Area, TaskID: t.ID, State: a.State,
		StartedAt: &t.CreatedAt, ScannedAt: m.scans[keyOf(a)].ScannedAt})
	return t, nil
}

func (m *Memory) setAreaScan(a AreaScan) {
	if m.scans == nil {
		m.scans = map[areaKey]AreaScan{}
	}
	m.scans[keyOf(a)] = a
}

func (m *Memory) SkipArea(_ context.Context, a AreaScan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sched[a.ScheduleID]; !ok {
		return ErrNotFound
	}
	old, ok := m.scans[keyOf(a)]
	if !ok {
		old = AreaScan{ScheduleID: a.ScheduleID, Persona: a.Persona, Area: a.Area}
	}
	now := m.now().UTC()
	old.CheckedAt, old.Missing = &now, a.Missing
	m.setAreaScan(old)
	return nil
}

func (m *Memory) FinishAreaScan(_ context.Context, taskID, status string, found int, covered bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, a := range m.scans {
		if a.TaskID != taskID || taskID == "" {
			continue
		}
		a.Status, a.Found, a.Covered = status, found, covered
		if scanEnded(status) {
			now := m.now().UTC()
			a.ScannedAt = &now
		}
		m.scans[k] = a
	}
	return nil
}

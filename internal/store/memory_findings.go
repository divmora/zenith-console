package store

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/divmora/zenith/pkg/protocol"
)

// memFinding is a finding with the columns the API doesn't return.
type memFinding struct {
	Finding
	prCheckedAt time.Time
}

func (m *Memory) SaveFindings(_ context.Context, s Scan, fs []protocol.Finding) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	repo, ok := m.repos[s.RepoID]
	if !ok {
		return 0, ErrNotFound
	}
	added, now := 0, m.now().UTC()
	for _, pf := range fs {
		pf = cleanFinding(pf)
		var f *memFinding
		for _, x := range m.findings {
			if x.RepoID == s.RepoID && x.Fingerprint == pf.Fingerprint {
				f = x
			}
		}
		if f == nil {
			f = &memFinding{Finding: Finding{ID: uuid.NewString(), RepoID: repo.ID, RepoPath: repo.Path, FirstSeenAt: now, Status: FindingOpen}}
			m.findings[f.ID] = f
			added++
		}
		f.Finding.Finding, f.Persona, f.BaseBranch, f.BaseSHA, f.ScanTaskID, f.LastSeenAt = pf, s.Persona, s.BaseBranch, s.BaseSHA, s.TaskID, now
		if f.FixedAt != nil && f.FixedAt.Before(s.StartedAt) {
			f.Status, f.FixedAt = FindingOpen, nil
		}
	}
	return added, nil
}

// findingView is f as PostgreSQL would return it: without links to tasks
// that were deleted since.
func (m *Memory) findingView(f *memFinding) Finding {
	v := f.Finding
	if m.tasks[v.TaskID] == nil {
		v.TaskID = ""
	}
	if m.tasks[v.ScanTaskID] == nil {
		v.ScanTaskID = ""
	}
	return v
}

// finding returns the finding, and its task when that still exists.
func (m *Memory) finding(id string) (*memFinding, *memTask, error) {
	m.initTasks()
	f, ok := m.findings[id]
	if !ok {
		return nil, nil, ErrNotFound
	}
	return f, m.tasks[f.TaskID], nil
}

func (m *Memory) GetFinding(_ context.Context, id string) (Finding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, _, err := m.finding(id)
	if err != nil {
		return Finding{}, err
	}
	return m.findingView(f), nil
}

func (m *Memory) ListFindings(_ context.Context, q FindingFilter) ([]Finding, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	in := func(want []string, got string) bool { return len(want) == 0 || slices.Contains(want, got) }
	all := []Finding{}
	for _, f := range m.findings {
		if (q.RepoID == "" || f.RepoID == q.RepoID) && in(q.RepoIDs, f.RepoID) && in(q.Severities, string(f.Severity)) && in(q.Categories, string(f.Category)) && in(q.Statuses, f.Status) {
			all = append(all, m.findingView(f))
		}
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if ra, rb := severityRank(a.Severity), severityRank(b.Severity); ra != rb {
			return ra < rb
		}
		if !a.FirstSeenAt.Equal(b.FirstSeenAt) {
			return a.FirstSeenAt.After(b.FirstSeenAt)
		}
		return a.ID < b.ID
	})
	total := len(all)
	all = all[min(max(q.Offset, 0), total):]
	if q.Limit > 0 {
		all = all[:min(q.Limit, len(all))]
	}
	return all, total, nil
}

func (m *Memory) StartFinding(_ context.Context, id string, t Task) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, _, err := m.finding(id)
	if err != nil {
		return Task{}, err
	}
	if f.Status != FindingOpen {
		return Task{}, ErrConflict
	}
	t.FindingID = id
	t = m.insertTask(t)
	f.Status, f.TaskID, f.StartedBy, f.StartedAt = FindingInProgress, t.ID, t.CreatedBy, &t.CreatedAt
	f.PRURL, f.PRNumber, f.PRState, f.prCheckedAt = "", 0, "", time.Time{}
	return t, nil
}

func (m *Memory) DismissFinding(_ context.Context, id, by, reason string) (Finding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, t, err := m.finding(id)
	if err != nil {
		return Finding{}, err
	}
	if f.Status != FindingOpen && f.Status != FindingInProgress || t != nil && taskActive(t.Task) {
		return Finding{}, ErrConflict
	}
	now := m.now().UTC()
	f.Status, f.DismissedBy, f.DismissedAt, f.DismissReason = FindingDismissed, by, &now, reason
	return m.findingView(f), nil
}

func (m *Memory) ReopenFinding(_ context.Context, id string) (Finding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, t, err := m.finding(id)
	if err != nil {
		return Finding{}, err
	}
	if f.Status == FindingOpen || t != nil && taskActive(t.Task) {
		return Finding{}, ErrConflict
	}
	f.Status, f.DismissedBy, f.DismissedAt, f.DismissReason, f.FixedAt = FindingOpen, "", nil, "", nil
	return m.findingView(f), nil
}

func (m *Memory) SyncFindings(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	for _, f := range m.findings {
		if f.Status != FindingOpen && f.Status != FindingInProgress {
			continue
		}
		t := m.tasks[f.TaskID]
		switch {
		case t != nil && f.PRURL == "" && t.PRURL != "":
			f.Status, f.PRURL, f.PRNumber, f.PRState, f.prCheckedAt = FindingInProgress, t.PRURL, t.PRNumber, PROpen, time.Time{}
		case t != nil && taskActive(t.Task):
			f.Status = FindingInProgress
		case f.Status == FindingInProgress && f.PRURL == "" &&
			(t == nil || t.Status != TaskAwaitingApproval && (t.Status != TaskDone || t.CommitSHA == "")):
			f.Status = FindingOpen
		}
	}
	return nil
}

func (m *Memory) ClaimPullRequestChecks(_ context.Context, before time.Time, limit int) ([]Finding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	out := []Finding{}
	for _, f := range m.findings {
		if len(out) < limit && f.PRState == PROpen && (f.Status == FindingOpen || f.Status == FindingInProgress) && f.prCheckedAt.Before(before) {
			f.prCheckedAt = m.now().UTC()
			out = append(out, m.findingView(f))
		}
	}
	return out, nil
}

func (m *Memory) ClosePullRequest(_ context.Context, id, prURL, state string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, _, err := m.finding(id)
	if err != nil || f.PRURL != prURL || f.PRState != PROpen || f.Status != FindingOpen && f.Status != FindingInProgress {
		return false, nil
	}
	f.PRState, f.Status = state, FindingOpen
	if state == PRMerged {
		at = at.UTC()
		f.Status, f.FixedAt = FindingFixed, &at
	}
	return true, nil
}

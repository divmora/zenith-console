package store

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
)

// pullRequestView is p as PostgreSQL would return it: without a link to a
// task that was deleted since.
func (m *Memory) pullRequestView(p *PullRequest) PullRequest {
	v := *p
	if m.tasks[v.TaskID] == nil {
		v.TaskID = ""
	}
	if m.tasks[v.CITaskID] == nil {
		v.CITaskID = ""
	}
	return v
}

func (m *Memory) GetPullRequest(_ context.Context, id string) (PullRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pulls[id]
	if !ok {
		return PullRequest{}, ErrNotFound
	}
	return m.pullRequestView(p), nil
}

func (m *Memory) findPullRequest(repoID string, number int) *PullRequest {
	for _, p := range m.pulls {
		if p.RepoID == repoID && p.Number == number {
			return p
		}
	}
	return nil
}

func (m *Memory) FindPullRequest(_ context.Context, repoID string, number int) (PullRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.findPullRequest(repoID, number)
	if p == nil {
		return PullRequest{}, ErrNotFound
	}
	return m.pullRequestView(p), nil
}

// addPullRequest records the pull request t opened.
func (m *Memory) addPullRequest(t *memTask) {
	repo, ok := m.repos[t.RepoID]
	if !ok || t.Kind == KindRevise || t.PRNumber == 0 || m.findPullRequest(t.RepoID, t.PRNumber) != nil {
		return
	}
	if m.pulls == nil {
		m.pulls = map[string]*PullRequest{}
	}
	p := &PullRequest{ID: uuid.NewString(), RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, Number: t.PRNumber, URL: t.PRURL,
		Branch: t.Branch, BaseBranch: t.BaseBranch, TaskID: t.ID, State: PROpen, CreatedAt: m.now().UTC(), Model: t.Model}
	m.pulls[p.ID] = p
}

func (m *Memory) StartRevise(_ context.Context, pullRequestID string, t Task, in ReviseInput) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pulls[pullRequestID]
	if !ok {
		return Task{}, ErrNotFound
	}
	return m.insertRevise(*p, t, in), nil
}

func (m *Memory) insertRevise(p PullRequest, t Task, in ReviseInput) Task {
	t = m.insertTask(reviseTask(p, t))
	in = in.clean()
	m.tasks[t.ID].revise = &in
	return t
}

func (m *Memory) TaskReviseInput(_ context.Context, taskID string) (ReviseInput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.revise == nil {
		return ReviseInput{}, ErrNotFound
	}
	return *t.revise, nil
}

// revising reports whether another task works on the pull request of t.
func (m *Memory) revising(t *memTask) bool {
	for _, o := range m.tasks {
		if t.PullRequestID != "" && o != t && o.PullRequestID == t.PullRequestID && (o.Status == TaskRunning || o.PublishState == PublishRunning) {
			return true
		}
	}
	return false
}

func (m *Memory) SetPullRequestState(_ context.Context, id, state string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pulls[id]; p != nil {
		p.State = state
	}
	return nil
}

// pullRequestIdle reports whether no task works on p or waits for it.
func (m *Memory) pullRequestIdle(id string) bool {
	for _, t := range m.tasks {
		if t.PullRequestID == id && taskActive(t.Task) {
			return false
		}
	}
	return true
}

func (m *Memory) ClaimCIChecks(_ context.Context, before time.Time, limit int) ([]PullRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ciChecked == nil {
		m.ciChecked = map[string]time.Time{}
	}
	out := []PullRequest{}
	for _, p := range m.pulls {
		if len(out) < limit && p.State == PROpen && m.repos[p.RepoID].FixCI && m.ciChecked[p.ID].Before(before) && m.pullRequestIdle(p.ID) {
			m.ciChecked[p.ID] = m.now().UTC()
			out = append(out, m.pullRequestView(p))
		}
	}
	return out, nil
}

func (m *Memory) StartCIFix(_ context.Context, pr PullRequest, key string, t Task, in ReviseInput) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pulls[pr.ID]
	if p == nil || p.CIAttempts != pr.CIAttempts || p.CIStopped || !m.pullRequestIdle(p.ID) {
		return Task{}, ErrConflict
	}
	t = m.insertRevise(*p, t, in)
	p.CIAttempts, p.CIKey, p.CITaskID = p.CIAttempts+1, key, t.ID
	return t, nil
}

func (m *Memory) StopCIFixes(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pulls[id]; p != nil {
		p.CIStopped = true
	}
	return nil
}

func (m *Memory) ResetCIFixes(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pulls[id]; p != nil {
		p.CIAttempts, p.CIKey, p.CITaskID, p.CIStopped = 0, "", "", false
	}
	return nil
}

func (m *Memory) QueueReviewComments(_ context.Context, pullRequestID string, t Task, comments []ReviewComment, startAfter time.Time) (Task, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pulls[pullRequestID]
	if !ok {
		return Task{}, 0, ErrNotFound
	}
	if m.reviewed == nil {
		m.reviewed = map[string]bool{}
	}
	var fresh []ReviewComment
	for _, c := range comments {
		if key := p.ID + " " + c.ID; !m.reviewed[key] {
			m.reviewed[key] = true
			fresh = append(fresh, c)
		}
	}
	if len(fresh) == 0 {
		return Task{}, 0, nil
	}
	startAfter = startAfter.UTC()
	for _, q := range m.sorted() {
		if q.PullRequestID == p.ID && q.Status == TaskQueued && q.Source == SourceReview && q.CreatedBy == t.CreatedBy &&
			len(q.revise.Comments)+len(fresh) <= MaxTaskComments {
			in := ReviseInput{Comments: append(slices.Clone(q.revise.Comments), fresh...), Logs: q.revise.Logs}.clean()
			q.revise, q.StartAfter = &in, &startAfter
			return m.view(q), len(fresh), nil
		}
	}
	t.Source, t.StartAfter = SourceReview, &startAfter
	return m.insertRevise(*p, t, ReviseInput{Comments: fresh}), len(fresh), nil
}

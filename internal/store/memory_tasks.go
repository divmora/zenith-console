package store

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// memTask is a task with the columns the API doesn't return.
type memTask struct {
	Task
	diff       *string
	bundle     []byte
	checkpoint []byte
	revise     *ReviseInput
	// noticePending: a run ended and nobody was notified yet.
	noticePending bool
}

func (m *Memory) initTasks() {
	if m.hosts == nil {
		m.hosts, m.repos, m.tasks, m.events = map[string]Host{}, map[string]Repo{}, map[string]*memTask{}, map[string][]TaskEvent{}
		m.findings = map[string]*memFinding{}
	}
}

func (m *Memory) CreateHost(_ context.Context, h Host) (Host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	h.ID, h.CreatedAt = uuid.NewString(), m.now().UTC()
	m.hosts[h.ID] = h
	return h, nil
}

func (m *Memory) GetHost(_ context.Context, id string) (Host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	h, ok := m.hosts[id]
	if !ok {
		return Host{}, ErrNotFound
	}
	return h, nil
}

func (m *Memory) ListHosts(context.Context) ([]Host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	out := make([]Host, 0, len(m.hosts))
	for _, h := range m.hosts {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt) || out[i].CreatedAt.Equal(out[j].CreatedAt) && out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *Memory) DeleteHost(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	if _, ok := m.hosts[id]; !ok {
		return ErrNotFound
	}
	for _, r := range m.repos {
		if r.HostID == id {
			return ErrInUse
		}
	}
	delete(m.hosts, id)
	return nil
}

func (m *Memory) CreateRepo(_ context.Context, r Repo) (Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	if _, ok := m.hosts[r.HostID]; !ok {
		return Repo{}, ErrNotFound
	}
	for _, x := range m.repos {
		if x.HostID == r.HostID && x.Path == r.Path {
			return Repo{}, ErrInUse
		}
	}
	r.ID, r.CreatedAt = uuid.NewString(), m.now().UTC()
	m.repos[r.ID] = r
	return r, nil
}

func (m *Memory) GetRepo(_ context.Context, id string) (Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	r, ok := m.repos[id]
	if !ok {
		return Repo{}, ErrNotFound
	}
	return r, nil
}

func (m *Memory) ListRepos(context.Context) ([]Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	out := make([]Repo, 0, len(m.repos))
	for _, r := range m.repos {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path || out[i].Path == out[j].Path && out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *Memory) UpdateRepo(_ context.Context, id string, s RepoSettings) (Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	r, ok := m.repos[id]
	if !ok {
		return Repo{}, ErrNotFound
	}
	r.RepoSettings = s
	m.repos[id] = r
	return r, nil
}

func (m *Memory) SetRepoEnvironment(_ context.Context, id string, e RepoEnvironment) (Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	r, ok := m.repos[id]
	if !ok {
		return Repo{}, ErrNotFound
	}
	e.Variables = slices.Clone(e.Variables)
	r.Environment = e
	m.repos[id] = r
	return r, nil
}

func (m *Memory) DeleteRepo(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	if _, ok := m.repos[id]; !ok {
		return ErrNotFound
	}
	delete(m.repos, id)
	for sid, sc := range m.sched {
		if sc.RepoID == id {
			m.deleteSchedule(sid)
		}
	}
	for fid, f := range m.findings {
		if f.RepoID == id {
			delete(m.findings, fid)
		}
	}
	for pid, p := range m.pulls {
		if p.RepoID == id {
			delete(m.pulls, pid)
		}
	}
	for _, t := range m.tasks {
		if t.RepoID == id {
			t.RepoID, t.FindingID, t.PullRequestID = "", "", ""
		}
	}
	return nil
}

func (m *Memory) CreateTask(_ context.Context, t Task) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	return m.insertTask(t), nil
}

func (m *Memory) insertTask(t Task) Task {
	t.ID, t.CreatedAt, t.Status = uuid.NewString(), m.now().UTC(), TaskQueued
	m.tasks[t.ID] = &memTask{Task: t}
	return t
}

func (m *Memory) view(t *memTask) Task {
	v := t.Task
	v.HasDiff, v.HasBundle, v.HasCheckpoint = t.diff != nil, t.bundle != nil, t.checkpoint != nil
	v.Result = slices.Clone(t.Result)
	return v
}

func (m *Memory) GetTask(_ context.Context, id string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return Task{}, ErrNotFound
	}
	return m.view(t), nil
}

func (m *Memory) sorted() []*memTask {
	out := make([]*memTask, 0, len(m.tasks))
	for _, t := range m.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.CreatedAt.Before(b.CreatedAt) || a.CreatedAt.Equal(b.CreatedAt) && a.ID < b.ID
	})
	return out
}

func (m *Memory) ListTasks(_ context.Context, limit, offset int, repoIDs ...string) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	all := m.sorted()
	slices.Reverse(all)
	if len(repoIDs) > 0 {
		all = slices.DeleteFunc(all, func(t *memTask) bool { return !slices.Contains(repoIDs, t.RepoID) })
	}
	out := []Task{}
	for i := max(offset, 0); i < len(all) && len(out) < limit; i++ {
		out = append(out, m.view(all[i]))
	}
	return out, nil
}

func (m *Memory) ClaimTask(_ context.Context, runner, image string, limit int) (*Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	running := 0
	for _, t := range m.tasks {
		if t.Status == TaskRunning {
			running++
		}
	}
	if limit > 0 && running >= limit {
		return nil, nil
	}
	for _, t := range m.sorted() {
		if now := m.now().UTC(); t.Status == TaskQueued && !m.revising(t) && (t.StartAfter == nil || !t.StartAfter.After(now)) {
			if own := m.repos[t.RepoID].Environment.Image; own != "" {
				image = own
			}
			t.Status, t.Runner, t.Image, t.StartedAt, t.HeartbeatAt = TaskRunning, runner, image, &now, &now
			v := m.view(t)
			return &v, nil
		}
	}
	return nil, nil
}

func (m *Memory) Heartbeat(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return false, ErrNotFound
	}
	now := m.now().UTC()
	t.HeartbeatAt = &now
	return t.CancelRequested, nil
}

func (m *Memory) RequestCancel(_ context.Context, id, by string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return Task{}, ErrNotFound
	}
	switch t.Status {
	case TaskQueued:
		now := m.now().UTC()
		t.Status, t.FinishedAt, t.CancelledBy = TaskCancelled, &now, by
	case TaskRunning:
		t.CancelRequested, t.CancelledBy = true, by
	}
	return m.view(t), nil
}

func (m *Memory) FinishTask(_ context.Context, id string, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return ErrNotFound
	}
	now := m.now().UTC()
	t.Status, t.ExitCode, t.Error, t.Result, t.FinishedAt = f.Status, f.ExitCode, f.Error, slices.Clone(f.Result), &now
	t.Branch, t.CommitSHA, t.DiffTruncated = f.Branch, f.CommitSHA, f.DiffTruncated
	if f.Diff != "" {
		d := f.Diff
		t.diff = &d
	}
	if len(f.Bundle) > 0 {
		t.bundle = slices.Clone(f.Bundle)
	}
	if f.Checkpoint != nil {
		t.checkpoint = slices.Clone(f.Checkpoint)
	}
	if f.Status == TaskDone {
		t.checkpoint = nil
	}
	t.ResumeAction, t.ResumeText, t.noticePending = "", "", true
	if u := f.Usage; u != nil {
		t.ModelSpec, t.InputTokens, t.OutputTokens, t.CachedTokens, t.ModelCalls, t.CostUSD = u.ModelSpec, u.InputTokens, u.OutputTokens, u.CachedTokens, u.ModelCalls, u.CostUSD
		t.ReviewTokens, t.ReviewCostUSD = u.ReviewTokens, u.ReviewCostUSD
	}
	if f.Publish {
		t.PublishState, t.PublishStartedAt, t.PublishedBy = PublishRunning, &now, t.CreatedBy
	}
	return nil
}

func (m *Memory) TaskBundle(_ context.Context, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok || t.bundle == nil {
		return nil, ErrNotFound
	}
	return slices.Clone(t.bundle), nil
}

func (m *Memory) TaskCheckpoint(_ context.Context, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok || t.checkpoint == nil {
		return nil, ErrNotFound
	}
	return slices.Clone(t.checkpoint), nil
}

func (m *Memory) RequestResume(_ context.Context, id, action, text, by string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return Task{}, ErrNotFound
	}
	if t.Status != TaskAwaitingApproval || t.checkpoint == nil {
		return Task{}, ErrConflict
	}
	t.Status, t.ResumeAction, t.ResumeText, t.ResumedBy = TaskQueued, action, text, by
	t.ExitCode, t.Error, t.FinishedAt, t.CancelRequested, t.CancelledBy = nil, "", nil, false, ""
	t.noticePending = false
	return m.view(t), nil
}

func (m *Memory) StartPublish(_ context.Context, id, by string, draft bool) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return Task{}, ErrNotFound
	}
	if t.Status != TaskDone || t.CommitSHA == "" || t.bundle == nil || t.PublishState == PublishRunning || t.PublishState == PublishDone {
		return Task{}, ErrConflict
	}
	now := m.now().UTC()
	t.PublishState, t.PublishError, t.PublishStartedAt, t.PublishedBy, t.PRDraft = PublishRunning, "", &now, by, draft
	return m.view(t), nil
}

func (m *Memory) FinishPublish(_ context.Context, id string, o PublishOutcome) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok {
		return ErrNotFound
	}
	if o.Error != "" {
		t.PublishState, t.PublishError = PublishFailed, o.Error
		return nil
	}
	now := m.now().UTC()
	t.PublishState, t.PublishError, t.PRURL, t.PRNumber, t.PRDraft, t.PublishedAt = PublishDone, "", o.URL, o.Number, o.Draft, &now
	m.addPullRequest(t)
	return nil
}

func (m *Memory) FailStalePublishes(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	n := 0
	for _, t := range m.tasks {
		if t.PublishState == PublishRunning && t.PublishStartedAt != nil && t.PublishStartedAt.Before(before) {
			t.PublishState, t.PublishError = PublishFailed, "the console publishing this task stopped"
			n++
		}
	}
	return n, nil
}

func (m *Memory) LastEventSeq(_ context.Context, taskID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	evs := m.events[taskID]
	if len(evs) == 0 {
		return 0, nil
	}
	return evs[len(evs)-1].Seq, nil
}

func (m *Memory) FailStaleTasks(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	n := 0
	now := m.now().UTC()
	for _, t := range m.tasks {
		if t.Status == TaskRunning && t.HeartbeatAt != nil && t.HeartbeatAt.Before(before) {
			t.Status, t.Error, t.FinishedAt, t.noticePending = TaskError, "the console running this task stopped", &now, true
			n++
		}
	}
	return n, nil
}

func (m *Memory) DeleteTasksBefore(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	n := 0
	for id, t := range m.tasks {
		if Finished(t.Status) && t.CreatedAt.Before(before) {
			delete(m.tasks, id)
			delete(m.events, id)
			n++
		}
	}
	return n, nil
}

func (m *Memory) TaskDiff(_ context.Context, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	t, ok := m.tasks[id]
	if !ok || t.diff == nil {
		return "", ErrNotFound
	}
	return *t.diff, nil
}

func (m *Memory) AddEvent(_ context.Context, taskID string, e TaskEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	if _, ok := m.tasks[taskID]; !ok {
		return ErrNotFound
	}
	for _, x := range m.events[taskID] {
		if x.Seq == e.Seq {
			return nil
		}
	}
	e.Data = slices.Clone(e.Data)
	m.events[taskID] = append(m.events[taskID], e)
	sort.Slice(m.events[taskID], func(i, j int) bool { return m.events[taskID][i].Seq < m.events[taskID][j].Seq })
	return nil
}

func (m *Memory) ListEvents(_ context.Context, taskID string, after, limit int) ([]TaskEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	out := []TaskEvent{}
	for _, e := range m.events[taskID] {
		if e.Seq > after && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *Memory) FindRepo(_ context.Context, hostID, path string) (Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	for _, r := range m.repos {
		if r.HostID == hostID && strings.EqualFold(r.Path, path) {
			return r, nil
		}
	}
	return Repo{}, ErrNotFound
}

func (m *Memory) NewDelivery(_ context.Context, hostID, deliveryID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.delivery == nil {
		m.delivery = map[string]time.Time{}
	}
	k := hostID + "/" + deliveryID
	if _, ok := m.delivery[k]; ok {
		return false, nil
	}
	m.delivery[k] = m.now().UTC()
	return true, nil
}

func (m *Memory) DeleteDeliveriesBefore(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, at := range m.delivery {
		if at.Before(before) {
			delete(m.delivery, k)
			n++
		}
	}
	return n, nil
}

func (m *Memory) ListModelProfiles(context.Context) ([]ModelProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ModelProfile, 0, len(m.profiles))
	for _, p := range m.profiles {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *Memory) GetModelProfile(_ context.Context, name string) (ModelProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[name]
	if !ok {
		return ModelProfile{}, ErrNotFound
	}
	return p, nil
}

func (m *Memory) PutModelProfile(_ context.Context, p ModelProfile) (ModelProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.profiles == nil {
		m.profiles = map[string]ModelProfile{}
	}
	now := m.now().UTC()
	if old, ok := m.profiles[p.Name]; ok {
		p.CreatedBy, p.CreatedAt = old.CreatedBy, old.CreatedAt
	} else {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	m.profiles[p.Name] = p
	return p, nil
}

func (m *Memory) DeleteModelProfile(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.profiles[name]; !ok {
		return ErrNotFound
	}
	delete(m.profiles, name)
	return nil
}

func (m *Memory) finishedSince(since time.Time) []*memTask {
	var out []*memTask
	for _, t := range m.tasks {
		if t.FinishedAt != nil && !t.FinishedAt.Before(since) {
			out = append(out, t)
		}
	}
	return out
}

func (m *Memory) TokensUsed(_ context.Context, since time.Time, repoPath string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	var n int64
	for _, t := range m.finishedSince(since) {
		if repoPath == "" || t.RepoPath == repoPath {
			n += t.InputTokens + t.OutputTokens
		}
	}
	return n, nil
}

func (m *Memory) UsageByRepo(_ context.Context, since time.Time) ([]RepoUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	by := map[string]*RepoUsage{}
	for _, t := range m.finishedSince(since) {
		if t.Kind == KindSetup {
			continue
		}
		u := by[t.RepoPath]
		if u == nil {
			u = &RepoUsage{RepoPath: t.RepoPath}
			by[t.RepoPath] = u
		}
		u.Tasks++
		u.InputTokens += t.InputTokens
		u.OutputTokens += t.OutputTokens
		u.CostUSD += t.CostUSD
		u.ReviewTokens += t.ReviewTokens
		u.ReviewCostUSD += t.ReviewCostUSD
	}
	out := []RepoUsage{}
	for _, u := range by {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CostUSD != out[j].CostUSD {
			return out[i].CostUSD > out[j].CostUSD
		}
		return out[i].InputTokens+out[i].OutputTokens > out[j].InputTokens+out[j].OutputTokens
	})
	return out, nil
}

func (m *Memory) DailyStats(_ context.Context, since time.Time) ([]DayStat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	by := map[time.Time]*DayStat{}
	secs := map[time.Time]float64{}
	ran := map[time.Time]int{}
	for _, t := range m.finishedSince(since) {
		if t.Kind == KindSetup {
			continue
		}
		y, mo, d := t.FinishedAt.UTC().Date()
		day := time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
		s := by[day]
		if s == nil {
			s = &DayStat{Day: day}
			by[day] = s
		}
		addDay(s, t.Task)
		if t.StartedAt != nil {
			secs[day] += t.FinishedAt.Sub(*t.StartedAt).Seconds()
			ran[day]++
		}
	}
	out := []DayStat{}
	for day, s := range by {
		if ran[day] > 0 {
			s.AvgSeconds = secs[day] / float64(ran[day])
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, nil
}

func addDay(s *DayStat, t Task) {
	s.Tasks++
	switch t.Status {
	case TaskDone:
		s.Done++
	case TaskCancelled:
		s.Cancelled++
	case TaskAwaitingApproval:
		s.Plans++
	default:
		s.Failed++
	}
	if t.PublishState == PublishDone && t.Kind != KindRevise {
		s.Published++
	}
	s.InputTokens += t.InputTokens
	s.OutputTokens += t.OutputTokens
	s.CostUSD += t.CostUSD
}

func (m *Memory) CountTasks(context.Context) (map[string]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initTasks()
	out := map[string]int{}
	for _, t := range m.tasks {
		out[t.Status]++
	}
	return out, nil
}

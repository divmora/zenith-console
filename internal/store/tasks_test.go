package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestTaskStoreContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
			setClock(base)

			// Hosts and repositories
			h, err := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", TokenEnv: "GH_TOKEN", CreatedBy: "a"})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.GetHost(ctx, h.ID); err != nil || got.TokenEnv != "GH_TOKEN" || !got.CreatedAt.Equal(base) {
				t.Errorf("GetHost = %+v, %v", got, err)
			}
			if _, err := s.GetHost(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
				t.Errorf("GetHost(bad id) = %v", err)
			}
			r, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "divmora/zenith", DefaultBranch: "main", CreatedBy: "a"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "divmora/zenith", DefaultBranch: "main"}); !errors.Is(err, ErrInUse) {
				t.Errorf("duplicate repo: %v", err)
			}
			if _, err := s.CreateRepo(ctx, Repo{HostID: "6f1c2e7a-0000-4000-8000-000000000000", Path: "x/y", DefaultBranch: "main"}); !errors.Is(err, ErrNotFound) {
				t.Errorf("repo on a missing host: %v", err)
			}
			if err := s.DeleteHost(ctx, h.ID); !errors.Is(err, ErrInUse) {
				t.Errorf("DeleteHost with repos: %v", err)
			}
			if hs, _ := s.ListHosts(ctx); len(hs) != 1 {
				t.Errorf("ListHosts = %d", len(hs))
			}
			if rs, _ := s.ListRepos(ctx); len(rs) != 1 || rs[0].Path != "divmora/zenith" {
				t.Errorf("ListRepos = %+v", rs)
			}

			// Tasks: queue order and the concurrency limit
			var ids []string
			for i := range 3 {
				setClock(base.Add(time.Duration(i) * time.Second))
				tk, err := s.CreateTask(ctx, Task{RepoID: r.ID, HostID: h.ID, RepoPath: r.Path, BaseBranch: "main", Prompt: "do it", CreatedBy: "dev"})
				if err != nil {
					t.Fatal(err)
				}
				if tk.Status != TaskQueued {
					t.Errorf("new task status = %s", tk.Status)
				}
				ids = append(ids, tk.ID)
			}
			c1, err := s.ClaimTask(ctx, "runner-1", "img:1", 1)
			if err != nil || c1 == nil || c1.ID != ids[0] || c1.Status != TaskRunning || c1.Image != "img:1" || c1.StartedAt == nil {
				t.Fatalf("first claim = %+v, %v", c1, err)
			}
			if c, err := s.ClaimTask(ctx, "runner-1", "img:1", 1); err != nil || c != nil {
				t.Errorf("claim at the limit = %+v, %v", c, err)
			}
			c2, err := s.ClaimTask(ctx, "runner-1", "img:1", 0)
			if err != nil || c2 == nil || c2.ID != ids[1] {
				t.Errorf("claim without a limit = %+v, %v", c2, err)
			}

			// Cancel: queued at once, running by request
			if tk, err := s.RequestCancel(ctx, ids[2], "boss"); err != nil || tk.Status != TaskCancelled || tk.CancelledBy != "boss" || tk.FinishedAt == nil {
				t.Errorf("cancel queued = %+v, %v", tk, err)
			}
			if tk, _ := s.RequestCancel(ctx, ids[1], "boss"); tk.Status != TaskRunning || !tk.CancelRequested {
				t.Errorf("cancel running = %+v", tk)
			}
			if cancel, err := s.Heartbeat(ctx, ids[1]); err != nil || !cancel {
				t.Errorf("Heartbeat = %v, %v", cancel, err)
			}
			if cancel, _ := s.Heartbeat(ctx, ids[0]); cancel {
				t.Error("task 0 was not cancelled")
			}

			// Events
			for _, seq := range []int{2, 1, 3, 2} {
				data, _ := json.Marshal(map[string]any{"seq": seq, "type": "tool_call", "tool": map[string]any{"output": "nul \u0000 byte"}})
				if err := s.AddEvent(ctx, ids[0], TaskEvent{Seq: seq, Type: "tool_call", Data: data}); err != nil {
					t.Fatal(err)
				}
			}
			evs, err := s.ListEvents(ctx, ids[0], 1, 10)
			if err != nil || len(evs) != 2 || evs[0].Seq != 2 || evs[1].Seq != 3 || !json.Valid(evs[0].Data) {
				t.Errorf("ListEvents = %+v, %v", evs, err)
			}

			// Finish
			code := 0
			if err := s.FinishTask(ctx, ids[0], Finish{Status: TaskDone, ExitCode: &code, Result: json.RawMessage(`{"status":"done"}`),
				Branch: "zenith/x", CommitSHA: "abc", Diff: "diff --git a/x b/x\n", Bundle: []byte("bundle")}); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetTask(ctx, ids[0])
			if err != nil || got.Status != TaskDone || *got.ExitCode != 0 || got.Branch != "zenith/x" || !got.HasDiff || !got.HasBundle ||
				got.FinishedAt == nil || !json.Valid(got.Result) {
				t.Errorf("finished task = %+v, %v", got, err)
			}
			if d, err := s.TaskDiff(ctx, ids[0]); err != nil || d != "diff --git a/x b/x\n" {
				t.Errorf("TaskDiff = %q, %v", d, err)
			}
			if _, err := s.TaskDiff(ctx, ids[2]); !errors.Is(err, ErrNotFound) {
				t.Errorf("TaskDiff without a diff: %v", err)
			}
			if list, _ := s.ListTasks(ctx, 2, 0); len(list) != 2 || list[0].ID != ids[2] {
				t.Errorf("ListTasks newest first = %+v", list)
			}

			// Stale running tasks end; old finished tasks go
			setClock(base.Add(time.Hour))
			if n, err := s.FailStaleTasks(ctx, base.Add(30*time.Minute)); err != nil || n != 1 {
				t.Errorf("FailStaleTasks = %d, %v", n, err)
			}
			if tk, _ := s.GetTask(ctx, ids[1]); tk.Status != TaskError || tk.Error == "" {
				t.Errorf("stale task = %+v", tk)
			}
			if n, err := s.DeleteTasksBefore(ctx, base.Add(1500*time.Millisecond)); err != nil || n != 2 {
				t.Errorf("DeleteTasksBefore = %d, %v", n, err)
			}
			if evs, _ := s.ListEvents(ctx, ids[0], 0, 10); len(evs) != 0 {
				t.Errorf("events of a deleted task remain: %d", len(evs))
			}

			// Removing the repository keeps its tasks
			if err := s.DeleteRepo(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			if tk, err := s.GetTask(ctx, ids[2]); err != nil || tk.RepoID != "" || tk.RepoPath != "divmora/zenith" {
				t.Errorf("task after repo removal = %+v, %v", tk, err)
			}
			if err := s.DeleteHost(ctx, h.ID); err != nil {
				t.Errorf("DeleteHost: %v", err)
			}
		})
	}
}

func TestPlanAndPublishContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
			setClock(base)
			h, _ := s.CreateHost(ctx, Host{Platform: PlatformGitLab, Name: "GitLab", BaseURL: "https://gitlab.example.com", APIURL: "https://gitlab.example.com/api/v4", TokenEnv: "GL"})
			if got, _ := s.GetHost(ctx, h.ID); got.APIURL != "https://gitlab.example.com/api/v4" {
				t.Errorf("APIURL = %q", got.APIURL)
			}
			tk, _ := s.CreateTask(ctx, Task{HostID: h.ID, RepoPath: "g/r", BaseBranch: "main", Prompt: "p", CreatedBy: "dev", ApprovePlan: true})
			if got, _ := s.GetTask(ctx, tk.ID); !got.ApprovePlan {
				t.Error("ApprovePlan not stored")
			}
			if _, err := s.RequestResume(ctx, tk.ID, ResumeApprove, "", "dev"); !errors.Is(err, ErrConflict) {
				t.Errorf("resume a queued task: %v", err)
			}
			if _, err := s.RequestResume(ctx, "6f1c2e7a-0000-4000-8000-000000000000", ResumeApprove, "", "dev"); !errors.Is(err, ErrNotFound) {
				t.Errorf("resume a missing task: %v", err)
			}

			// Plan proposed: checkpoint stored.
			if c, _ := s.ClaimTask(ctx, "r", "img", 0); c == nil || !c.ApprovePlan {
				t.Fatalf("claim = %+v", c)
			}
			code := 10
			if err := s.FinishTask(ctx, tk.ID, Finish{Status: TaskAwaitingApproval, ExitCode: &code, Result: json.RawMessage(`{"plan":"1. do it"}`), Checkpoint: []byte(`{"v":1}`)}); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetTask(ctx, tk.ID); got.Status != TaskAwaitingApproval || !got.HasCheckpoint {
				t.Errorf("after plan: %+v", got)
			}
			if cp, err := s.TaskCheckpoint(ctx, tk.ID); err != nil || string(cp) != `{"v":1}` {
				t.Errorf("TaskCheckpoint = %q, %v", cp, err)
			}

			// Feedback queues it again with the text; the next finish clears it.
			got, err := s.RequestResume(ctx, tk.ID, ResumeFeedback, "smaller please", "lead")
			if err != nil || got.Status != TaskQueued || got.ResumeAction != ResumeFeedback || got.ResumeText != "smaller please" || got.ResumedBy != "lead" || got.ExitCode != nil {
				t.Fatalf("RequestResume = %+v, %v", got, err)
			}
			if c, _ := s.ClaimTask(ctx, "r", "img", 0); c == nil || c.ResumeAction != ResumeFeedback {
				t.Fatalf("claim resumed = %+v", c)
			}
			if err := s.FinishTask(ctx, tk.ID, Finish{Status: TaskAwaitingApproval, ExitCode: &code, Checkpoint: []byte(`{"v":2}`)}); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetTask(ctx, tk.ID); got.ResumeAction != "" || got.ResumeText != "" {
				t.Errorf("resume not cleared: %+v", got)
			}
			if cp, _ := s.TaskCheckpoint(ctx, tk.ID); string(cp) != `{"v":2}` {
				t.Errorf("checkpoint not replaced: %q", cp)
			}

			// Approve, run to done: the checkpoint goes, the bundle stays.
			if _, err := s.RequestResume(ctx, tk.ID, ResumeApprove, "use the v2 API", "lead"); err != nil {
				t.Fatal(err)
			}
			_, _ = s.ClaimTask(ctx, "r", "img", 0)
			if _, err := s.StartPublish(ctx, tk.ID, "dev", false); !errors.Is(err, ErrConflict) {
				t.Errorf("publish a running task: %v", err)
			}
			zero := 0
			if err := s.FinishTask(ctx, tk.ID, Finish{Status: TaskDone, ExitCode: &zero, Branch: "zenith/x", CommitSHA: "abc", Bundle: []byte("b")}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.TaskCheckpoint(ctx, tk.ID); !errors.Is(err, ErrNotFound) {
				t.Errorf("checkpoint kept after done: %v", err)
			}
			if b, err := s.TaskBundle(ctx, tk.ID); err != nil || string(b) != "b" {
				t.Errorf("TaskBundle = %q, %v", b, err)
			}

			// Publish: one at a time, retry after failure, not twice once done.
			p1, err := s.StartPublish(ctx, tk.ID, "dev", true)
			if err != nil || p1.PublishState != PublishRunning || !p1.PRDraft || p1.PublishedBy != "dev" {
				t.Fatalf("StartPublish = %+v, %v", p1, err)
			}
			if _, err := s.StartPublish(ctx, tk.ID, "dev", true); !errors.Is(err, ErrConflict) {
				t.Errorf("second publish while running: %v", err)
			}
			if err := s.FinishPublish(ctx, tk.ID, PublishOutcome{Error: "push refused"}); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetTask(ctx, tk.ID); got.PublishState != PublishFailed || got.PublishError != "push refused" {
				t.Errorf("after failed publish: %+v", got)
			}
			if _, err := s.StartPublish(ctx, tk.ID, "lead", false); err != nil {
				t.Errorf("retry after failure: %v", err)
			}
			if err := s.FinishPublish(ctx, tk.ID, PublishOutcome{URL: "https://gitlab.example.com/g/r/-/merge_requests/7", Number: 7}); err != nil {
				t.Fatal(err)
			}
			got, _ = s.GetTask(ctx, tk.ID)
			if got.PublishState != PublishDone || got.PRNumber != 7 || got.PRURL == "" || got.PublishedAt == nil || got.PublishedBy != "lead" || got.PublishError != "" {
				t.Errorf("after publish: %+v", got)
			}
			if _, err := s.StartPublish(ctx, tk.ID, "dev", false); !errors.Is(err, ErrConflict) {
				t.Errorf("publish twice: %v", err)
			}

			// A publish whose console stopped is failed.
			t2, _ := s.CreateTask(ctx, Task{HostID: h.ID, RepoPath: "g/r", BaseBranch: "main", Prompt: "p", CreatedBy: "dev"})
			_, _ = s.ClaimTask(ctx, "r", "img", 0)
			_ = s.FinishTask(ctx, t2.ID, Finish{Status: TaskDone, ExitCode: &zero, CommitSHA: "def", Bundle: []byte("b")})
			_, _ = s.StartPublish(ctx, t2.ID, "dev", false)
			setClock(base.Add(time.Hour))
			if n, err := s.FailStalePublishes(ctx, base.Add(30*time.Minute)); err != nil || n != 1 {
				t.Errorf("FailStalePublishes = %d, %v", n, err)
			}

			// Event numbering continues across invocations.
			if n, _ := s.LastEventSeq(ctx, t2.ID); n != 0 {
				t.Errorf("LastEventSeq empty = %d", n)
			}
			for _, seq := range []int{1, 2, 7} {
				_ = s.AddEvent(ctx, t2.ID, TaskEvent{Seq: seq, Type: "x", Data: json.RawMessage(`{}`)})
			}
			if n, _ := s.LastEventSeq(ctx, t2.ID); n != 7 {
				t.Errorf("LastEventSeq = %d", n)
			}
		})
	}
}

func TestTriggerContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
			setClock(base)
			h, _ := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GH", BaseURL: "https://github.com", TokenEnv: "T", WebhookSecretEnv: "WH"})
			if got, _ := s.GetHost(ctx, h.ID); got.WebhookSecretEnv != "WH" {
				t.Errorf("WebhookSecretEnv = %q", got.WebhookSecretEnv)
			}
			r, _ := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "Acme/Demo", DefaultBranch: "main"})
			if got, err := s.FindRepo(ctx, h.ID, "acme/demo"); err != nil || got.ID != r.ID {
				t.Errorf("FindRepo = %+v, %v", got, err)
			}
			if _, err := s.FindRepo(ctx, h.ID, "acme/other"); !errors.Is(err, ErrNotFound) {
				t.Errorf("FindRepo(other) = %v", err)
			}
			tk, _ := s.CreateTask(ctx, Task{RepoID: r.ID, HostID: h.ID, RepoPath: r.Path, BaseBranch: "main", Prompt: "p", CreatedBy: "github:octo",
				Source: SourceIssue, IssueNumber: 12, IssueURL: "https://github.com/Acme/Demo/issues/12", ProjectID: "987"})
			if got, _ := s.GetTask(ctx, tk.ID); got.Source != SourceIssue || got.IssueNumber != 12 || got.IssueURL == "" || got.ProjectID != "987" {
				t.Errorf("issue task = %+v", got)
			}
			for i, want := range []bool{true, false} {
				if ok, err := s.NewDelivery(ctx, h.ID, "d-1"); err != nil || ok != want {
					t.Errorf("NewDelivery #%d = %v, %v", i, ok, err)
				}
			}
			if ok, _ := s.NewDelivery(ctx, h.ID, "d-2"); !ok {
				t.Error("another delivery is new")
			}
			setClock(base.Add(48 * time.Hour))
			if n, err := s.DeleteDeliveriesBefore(ctx, base.Add(time.Hour)); err != nil || n != 2 {
				t.Errorf("DeleteDeliveriesBefore = %d, %v", n, err)
			}
			if ok, _ := s.NewDelivery(ctx, h.ID, "d-1"); !ok {
				t.Error("a forgotten delivery is new again")
			}
		})
	}
}

func TestModelsAndUsageContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
			setClock(base)
			p, err := s.PutModelProfile(ctx, ModelProfile{Name: "qwen", Provider: "bedrock", Model: "qwen.qwen3-coder-next", Region: "us-east-1", InputPrice: 0.5, OutputPrice: 1.8,
				CachedInputPrice: new(0.0), CacheWritePrice: new(0.625), CreatedBy: "boss"})
			if err != nil || p.CachedInputPrice == nil || *p.CachedInputPrice != 0 || p.CacheWritePrice == nil || *p.CacheWritePrice != 0.625 || p.Spec() != "bedrock:qwen.qwen3-coder-next" || !p.CreatedAt.Equal(base) {
				t.Fatalf("PutModelProfile = %+v, %v", p, err)
			}
			setClock(base.Add(time.Hour))
			p, _ = s.PutModelProfile(ctx, ModelProfile{Name: "qwen", Provider: "bedrock", Model: "qwen.qwen3-coder-next", Region: "us-west-2", CreatedBy: "other"})
			if p.CachedInputPrice != nil || p.CacheWritePrice != nil || p.Region != "us-west-2" || p.CreatedBy != "boss" || !p.CreatedAt.Equal(base) || !p.UpdatedAt.Equal(base.Add(time.Hour)) {
				t.Errorf("updated profile = %+v", p)
			}
			_, _ = s.PutModelProfile(ctx, ModelProfile{Name: "claude", Provider: "anthropic", Model: "claude-sonnet-5-5", APIKeyEnv: "ANTHROPIC_API_KEY", CreatedBy: "boss"})
			if list, _ := s.ListModelProfiles(ctx); len(list) != 2 || list[0].Name != "claude" {
				t.Errorf("ListModelProfiles = %+v", list)
			}
			if err := s.DeleteModelProfile(ctx, "claude"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetModelProfile(ctx, "claude"); !errors.Is(err, ErrNotFound) {
				t.Errorf("deleted profile: %v", err)
			}

			// Usage is replaced (zenith reports totals), and summed by repository.
			code := 0
			run := func(repo string, at time.Time, u *TaskUsage) string {
				setClock(at)
				tk, _ := s.CreateTask(ctx, Task{RepoPath: repo, BaseBranch: "main", Prompt: "p", CreatedBy: "dev"})
				_, _ = s.ClaimTask(ctx, "r", "img", 0)
				_ = s.FinishTask(ctx, tk.ID, Finish{Status: TaskDone, ExitCode: &code, Usage: u})
				return tk.ID
			}
			id := run("acme/api", base.Add(2*time.Hour), &TaskUsage{ModelSpec: "bedrock:q", InputTokens: 1000, OutputTokens: 100, CachedTokens: 600, ModelCalls: 4, CostUSD: 0.01})
			_ = s.FinishTask(ctx, id, Finish{Status: TaskDone, ExitCode: &code, Usage: &TaskUsage{ModelSpec: "bedrock:q", InputTokens: 3000, OutputTokens: 300, ModelCalls: 9, CostUSD: 0.03, ReviewTokens: 700, ReviewCostUSD: 0.01}})
			if got, _ := s.GetTask(ctx, id); got.InputTokens != 3000 || got.ModelCalls != 9 || got.CostUSD != 0.03 || got.ReviewTokens != 700 || got.ReviewCostUSD != 0.01 || got.ModelSpec != "bedrock:q" {
				t.Errorf("usage not replaced: %+v", got)
			}
			_ = s.FinishTask(ctx, id, Finish{Status: TaskDone, ExitCode: &code})
			if got, _ := s.GetTask(ctx, id); got.InputTokens != 3000 {
				t.Errorf("usage lost without a new one: %+v", got)
			}
			run("acme/web", base.Add(3*time.Hour), &TaskUsage{InputTokens: 500, OutputTokens: 50, CostUSD: 0.5})
			run("acme/web", base.Add(-48*time.Hour), &TaskUsage{InputTokens: 9999, OutputTokens: 1})

			since := base
			if n, err := s.TokensUsed(ctx, since, ""); err != nil || n != 3300+550 {
				t.Errorf("TokensUsed(all) = %d, %v", n, err)
			}
			if n, _ := s.TokensUsed(ctx, since, "acme/web"); n != 550 {
				t.Errorf("TokensUsed(web) = %d", n)
			}
			by, err := s.UsageByRepo(ctx, since)
			if err != nil || len(by) != 2 || by[0].RepoPath != "acme/web" || by[0].CostUSD != 0.5 || by[1].InputTokens != 3000 || by[1].ReviewTokens != 700 || by[1].ReviewCostUSD != 0.01 || by[0].ReviewTokens != 0 || by[1].Tasks != 1 {
				t.Errorf("UsageByRepo = %+v, %v", by, err)
			}
		})
	}
}

func TestScheduleContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
			setClock(base)
			h, _ := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GH", BaseURL: "https://github.com", TokenEnv: "T"})
			r, _ := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "acme/api", DefaultBranch: "main"})
			if _, err := s.CreateSchedule(ctx, Schedule{Name: "x", RepoID: "6f1c2e7a-0000-4000-8000-000000000000", Cron: "0 2 * * *"}); !errors.Is(err, ErrNotFound) {
				t.Errorf("schedule on a missing repo: %v", err)
			}
			at := base.Add(time.Hour)
			sc, err := s.CreateSchedule(ctx, Schedule{Name: "nightly sentinel", RepoID: r.ID, Cron: "0 2 * * *", Persona: "sentinel", Enabled: true, NextRunAt: &at, CreatedBy: "boss"})
			if err != nil || sc.ID == "" || !sc.Enabled {
				t.Fatalf("CreateSchedule = %+v, %v", sc, err)
			}
			next := func(Schedule) *time.Time { n := at.Add(24 * time.Hour); return &n }
			if got, err := s.ClaimDueSchedule(ctx, base, next); err != nil || got != nil {
				t.Errorf("claim before due = %+v, %v", got, err)
			}
			got, err := s.ClaimDueSchedule(ctx, at.Add(time.Minute), next)
			if err != nil || got == nil || got.ID != sc.ID || !got.NextRunAt.Equal(at.Add(24*time.Hour)) || got.LastRunAt == nil {
				t.Fatalf("claim when due = %+v, %v", got, err)
			}
			if again, _ := s.ClaimDueSchedule(ctx, at.Add(time.Minute), next); again != nil {
				t.Error("the same run was claimed twice")
			}
			tk, _ := s.CreateTask(ctx, Task{RepoPath: "acme/api", BaseBranch: "main", CreatedBy: "schedule:x"})
			if err := s.SetScheduleTask(ctx, sc.ID, tk.ID); err != nil {
				t.Fatal(err)
			}
			got2, _ := s.GetSchedule(ctx, sc.ID)
			if got2.LastTaskID != tk.ID {
				t.Errorf("LastTaskID = %q", got2.LastTaskID)
			}
			got2.Enabled, got2.Name = false, "renamed"
			if u, err := s.UpdateSchedule(ctx, got2); err != nil || u.Enabled || u.Name != "renamed" || u.LastTaskID != tk.ID {
				t.Errorf("UpdateSchedule = %+v, %v", u, err)
			}
			if c, _ := s.ClaimDueSchedule(ctx, at.Add(48*time.Hour), next); c != nil {
				t.Error("a disabled schedule was claimed")
			}
			if list, _ := s.ListSchedules(ctx); len(list) != 1 {
				t.Errorf("ListSchedules = %d", len(list))
			}
			// Removing the repository removes its schedules.
			_ = s.DeleteRepo(ctx, r.ID)
			if list, _ := s.ListSchedules(ctx); len(list) != 0 {
				t.Errorf("schedules of a removed repo: %d", len(list))
			}
		})
	}
}

func TestStatsContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			day1 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
			code := 0
			finish := func(start time.Time, runFor time.Duration, f Finish) string {
				setClock(start)
				tk, _ := s.CreateTask(ctx, Task{RepoPath: "a/b", BaseBranch: "main", Prompt: "p", CreatedBy: "dev"})
				_, _ = s.ClaimTask(ctx, "r", "img", 0)
				setClock(start.Add(runFor))
				f.ExitCode = &code
				_ = s.FinishTask(ctx, tk.ID, f)
				return tk.ID
			}
			id := finish(day1, 60*time.Second, Finish{Status: TaskDone, CommitSHA: "c", Bundle: []byte("b"), Usage: &TaskUsage{InputTokens: 100, OutputTokens: 10, CostUSD: 0.5}})
			_, _ = s.StartPublish(ctx, id, "dev", false)
			_ = s.FinishPublish(ctx, id, PublishOutcome{URL: "u", Number: 1})
			finish(day1.Add(time.Hour), 120*time.Second, Finish{Status: TaskFailed, Usage: &TaskUsage{InputTokens: 50}})
			finish(day1.Add(24*time.Hour), 30*time.Second, Finish{Status: TaskAwaitingApproval})
			finish(day1.Add(25*time.Hour), time.Second, Finish{Status: TaskError})
			setClock(day1.Add(26 * time.Hour))
			_, _ = s.CreateTask(ctx, Task{RepoPath: "a/b", BaseBranch: "main", Prompt: "p", CreatedBy: "dev"})

			days, err := s.DailyStats(ctx, day1.Add(-time.Hour))
			if err != nil || len(days) != 2 {
				t.Fatalf("DailyStats = %+v, %v", days, err)
			}
			d := days[0]
			if !d.Day.Equal(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)) || d.Tasks != 2 || d.Done != 1 || d.Failed != 1 || d.Published != 1 ||
				d.InputTokens != 150 || d.CostUSD != 0.5 || d.AvgSeconds < 89 || d.AvgSeconds > 91 {
				t.Errorf("day 1 = %+v", d)
			}
			if d := days[1]; d.Plans != 1 || d.Failed != 1 || d.Tasks != 2 {
				t.Errorf("day 2 = %+v", d)
			}
			counts, err := s.CountTasks(ctx)
			if err != nil || counts[TaskQueued] != 1 || counts[TaskDone] != 1 || counts[TaskError] != 1 {
				t.Errorf("CountTasks = %v, %v", counts, err)
			}
		})
	}
}

func TestAreaScanContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
			setClock(base)
			h, _ := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GH", BaseURL: "https://github.com", TokenEnv: "T"})
			r, _ := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "acme/api", DefaultBranch: "main"})
			sc, err := s.CreateSchedule(ctx, Schedule{Name: "scan", RepoID: r.ID, Cron: "@daily", Kind: KindScan, Personas: []string{"sentinel"}, Areas: []string{"a", "b"}, MaxTokens: 5000})
			if err != nil || sc.Kind != KindScan || !slices.Equal(sc.Personas, []string{"sentinel"}) || !slices.Equal(sc.Areas, []string{"a", "b"}) || sc.MaxTokens != 5000 {
				t.Fatalf("CreateSchedule = %+v, %v", sc, err)
			}
			other, err := s.CreateSchedule(ctx, Schedule{Name: "other", RepoID: r.ID, Cron: "@daily", Kind: KindScan})
			if err != nil {
				t.Fatal(err)
			}
			sc.Personas, sc.Areas, sc.MaxTokens = nil, []string{"a"}, 6000
			if u, err := s.UpdateSchedule(ctx, sc); err != nil || len(u.Personas) != 0 || len(u.Areas) != 1 || u.MaxTokens != 6000 || u.Kind != KindScan {
				t.Errorf("UpdateSchedule = %+v, %v", u, err)
			}

			task := Task{RepoID: r.ID, HostID: h.ID, RepoPath: r.Path, BaseBranch: "main", Kind: KindScan, MaxTokens: 6000, CreatedBy: "schedule:scan", Source: SourceSchedule}
			a := AreaScan{ScheduleID: sc.ID, Area: "a", State: "one"}
			only := func() AreaScan {
				t.Helper()
				l, err := s.ListAreaScans(ctx, sc.ID)
				if err != nil || len(l) != 1 {
					t.Fatalf("ListAreaScans = %+v, %v", l, err)
				}
				return l[0]
			}
			if err := s.SkipArea(ctx, AreaScan{ScheduleID: sc.ID, Area: "a", Missing: true}); err != nil {
				t.Fatal(err)
			}
			if got := only(); !got.Missing || got.CheckedAt == nil || !got.CheckedAt.Equal(base) || got.StartedAt != nil || got.TaskID != "" {
				t.Errorf("a missing area = %+v", got)
			}
			tk, err := s.StartAreaScan(ctx, a, task)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetTask(ctx, tk.ID); got.MaxTokens != 6000 || got.Kind != KindScan {
				t.Errorf("task = %+v", got)
			}
			if got, _ := s.GetSchedule(ctx, sc.ID); got.LastTaskID != tk.ID {
				t.Errorf("LastTaskID = %q", got.LastTaskID)
			}
			if got := only(); got.TaskID != tk.ID || got.State != "one" || got.Status != TaskQueued || got.Missing || got.CheckedAt != nil || got.StartedAt == nil || got.ScannedAt != nil {
				t.Errorf("started = %+v", got)
			}
			done := base.Add(time.Hour)
			setClock(done)
			_ = s.FinishTask(ctx, tk.ID, Finish{Status: TaskDone})
			if err := s.FinishAreaScan(ctx, tk.ID, TaskDone, 3, true); err != nil {
				t.Fatal(err)
			}
			if got := only(); got.Status != TaskDone || got.Found != 3 || !got.Covered || got.ScannedAt == nil || !got.ScannedAt.Equal(done) {
				t.Errorf("finished = %+v", got)
			}
			// A later scan that fails keeps when the area was last scanned.
			setClock(done.Add(time.Hour))
			second, _ := s.StartAreaScan(ctx, a, task)
			_ = s.FinishAreaScan(ctx, tk.ID, TaskDone, 9, true) // the first scan: too late
			_ = s.FinishTask(ctx, second.ID, Finish{Status: TaskError})
			_ = s.FinishAreaScan(ctx, second.ID, TaskError, 0, false)
			if _, err := s.DeleteTasksBefore(ctx, done.Add(48*time.Hour)); err != nil {
				t.Fatal(err)
			}
			if got := only(); got.Covered || got.Found != 0 || got.Status != TaskError || got.ScannedAt == nil || !got.ScannedAt.Equal(done) {
				t.Errorf("after a failed scan and retention = %+v", got)
			}

			if _, err := s.StartAreaScan(ctx, AreaScan{ScheduleID: "6f1c2e7a-0000-4000-8000-000000000000"}, task); !errors.Is(err, ErrNotFound) {
				t.Errorf("scan of a missing schedule: %v", err)
			}
			if l, _ := s.ListTasks(ctx, 10, 0); len(l) != 0 {
				t.Errorf("%d tasks were left behind", len(l))
			}
			_ = s.SkipArea(ctx, AreaScan{ScheduleID: other.ID, Area: "a"})
			if l, _ := s.ListAreaScans(ctx, ""); len(l) != 2 {
				t.Errorf("all schedules' scans = %+v", l)
			}
			_ = s.DeleteSchedule(ctx, sc.ID)
			if l, _ := s.ListAreaScans(ctx, ""); len(l) != 1 || l[0].ScheduleID != other.ID {
				t.Errorf("after removing the schedule = %+v", l)
			}
		})
	}
}

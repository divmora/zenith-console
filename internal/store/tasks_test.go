package store

import (
	"context"
	"encoding/json"
	"errors"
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

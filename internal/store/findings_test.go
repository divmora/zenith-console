package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
)

func found(fingerprint, title string, sev protocol.Severity, cat protocol.Category) protocol.Finding {
	return protocol.Finding{Fingerprint: fingerprint, Title: title, Category: cat, Severity: sev, Confidence: protocol.ConfidenceHigh,
		Path: "db/user.go", StartLine: 42, EndLine: 43, Evidence: "q := \"...\" + id", Description: "d", SuggestedFix: "s", HowToCheck: "h"}
}

type findingEnv struct {
	s        Store
	setClock func(time.Time)
	repo     Repo
	base     time.Time
}

func eachStore(t *testing.T, run func(t *testing.T, e findingEnv)) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
			setClock(base)
			h, err := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", TokenEnv: "T", CreatedBy: "a"})
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "acme/api", DefaultBranch: "main", CreatedBy: "a"})
			if err != nil {
				t.Fatal(err)
			}
			run(t, findingEnv{s, setClock, r, base})
		})
	}
}

func (e findingEnv) task(kind string) Task {
	return Task{RepoID: e.repo.ID, HostID: e.repo.HostID, RepoPath: e.repo.Path, BaseBranch: "main", Kind: kind, Prompt: "p", CreatedBy: "dev"}
}

func (e findingEnv) save(t *testing.T, at time.Time, fs ...protocol.Finding) int {
	t.Helper()
	n, err := e.s.SaveFindings(context.Background(), Scan{RepoID: e.repo.ID, Persona: "sentinel", BaseBranch: "main", BaseSHA: "abc", StartedAt: at}, fs)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e findingEnv) get(t *testing.T, id string) Finding {
	t.Helper()
	f, err := e.s.GetFinding(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (e findingEnv) only(t *testing.T) Finding {
	t.Helper()
	l, n, err := e.s.ListFindings(context.Background(), FindingFilter{})
	if err != nil || n != 1 || len(l) != 1 {
		t.Fatalf("findings = %+v, %d, %v; want one", l, n, err)
	}
	return l[0]
}

func TestFindingsListAndMerge(t *testing.T) {
	eachStore(t, func(t *testing.T, e findingEnv) {
		ctx := context.Background()
		scan, err := e.s.CreateTask(ctx, e.task(KindScan))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := e.s.GetTask(ctx, scan.ID); got.Kind != KindScan {
			t.Errorf("kind = %q", got.Kind)
		}
		if _, err := e.s.SaveFindings(ctx, Scan{RepoID: e.repo.ID, TaskID: scan.ID, Persona: "sentinel", BaseBranch: "main", BaseSHA: "abc", StartedAt: e.base},
			[]protocol.Finding{found("v1-a", "Low one", "low", "docs"), found("v1-b", "SQL injection\x00", "critical", "security")}); err != nil {
			t.Fatal(err)
		}
		e.setClock(e.base.Add(time.Hour))
		moved := found("v1-a", "Low one, again", "medium", "docs")
		moved.StartLine, moved.EndLine = 50, 51
		if n := e.save(t, e.base.Add(time.Hour), moved, found("v1-c", "Slow query", "low", "performance")); n != 1 {
			t.Errorf("new in the second scan = %d, want 1", n)
		}
		l, n, err := e.s.ListFindings(ctx, FindingFilter{})
		if err != nil || n != 3 {
			t.Fatalf("list = %d, %v", n, err)
		}
		if l[0].Title != "SQL injection\uFFFD" || l[0].ScanTaskID != scan.ID || l[0].RepoPath != "acme/api" || l[0].Persona != "sentinel" || l[0].BaseSHA != "abc" {
			t.Errorf("first = %+v", l[0])
		}
		if a := l[1]; a.Title != "Low one, again" || a.StartLine != 50 || a.Status != FindingOpen || !a.FirstSeenAt.Equal(e.base) || !a.LastSeenAt.Equal(e.base.Add(time.Hour)) {
			t.Errorf("merged = %+v", a)
		}
		for _, c := range []struct {
			f     FindingFilter
			total int
			page  int
		}{
			{FindingFilter{RepoID: e.repo.ID}, 3, 3},
			{FindingFilter{RepoID: "6f1c2e7a-0000-4000-8000-000000000000"}, 0, 0},
			{FindingFilter{RepoID: "nope"}, 0, 0},
			{FindingFilter{Severities: []string{"critical", "low"}}, 2, 2},
			{FindingFilter{Categories: []string{"docs"}}, 1, 1},
			{FindingFilter{Statuses: []string{FindingDismissed}}, 0, 0},
			{FindingFilter{Limit: 2}, 3, 2},
			{FindingFilter{Limit: 2, Offset: 2}, 3, 1},
			{FindingFilter{Offset: 9}, 3, 0},
		} {
			if l, n, err := e.s.ListFindings(ctx, c.f); err != nil || n != c.total || len(l) != c.page {
				t.Errorf("%+v: %d of %d, %v", c.f, len(l), n, err)
			}
		}
		if _, err := e.s.SaveFindings(ctx, Scan{RepoID: "6f1c2e7a-0000-4000-8000-000000000000", StartedAt: e.base}, []protocol.Finding{found("x", "x", "low", "bug")}); !errors.Is(err, ErrNotFound) {
			t.Errorf("save for a missing repository: %v", err)
		}
		if _, err := e.s.GetFinding(ctx, "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("get: %v", err)
		}
		if err := e.s.DeleteRepo(ctx, e.repo.ID); err != nil {
			t.Fatal(err)
		}
		if _, n, _ := e.s.ListFindings(ctx, FindingFilter{}); n != 0 {
			t.Errorf("%d findings of a removed repository", n)
		}
	})
}

func TestFindingFollowsTaskAndPullRequest(t *testing.T) {
	eachStore(t, func(t *testing.T, e findingEnv) {
		ctx := context.Background()
		check := func(id, want string) Finding {
			t.Helper()
			if err := e.s.SyncFindings(ctx); err != nil {
				t.Fatal(err)
			}
			f := e.get(t, id)
			if f.Status != want {
				t.Fatalf("status = %s, want %s (%+v)", f.Status, want, f)
			}
			return f
		}
		start := func(id string) Task {
			t.Helper()
			tk, err := e.s.StartFinding(ctx, id, e.task(""))
			if err != nil {
				t.Fatal(err)
			}
			if c, err := e.s.ClaimTask(ctx, "r", "img", 0); err != nil || c == nil || c.ID != tk.ID || c.FindingID != id {
				t.Fatalf("claimed %+v, %v", c, err)
			}
			return tk
		}
		finish := func(tk Task, f Finish) {
			t.Helper()
			if err := e.s.FinishTask(ctx, tk.ID, f); err != nil {
				t.Fatal(err)
			}
		}
		e.save(t, e.base, found("v1-a", "SQL injection", "high", "security"))
		id := e.only(t).ID

		// A task that changes nothing gives the finding back.
		for _, f := range []Finish{{Status: TaskFailed}, {Status: TaskDone}, {Status: TaskCancelled}} {
			tk := start(id)
			if got := check(id, FindingInProgress); got.TaskID != tk.ID || got.StartedBy != "dev" || got.StartedAt == nil {
				t.Errorf("started = %+v", got)
			}
			finish(tk, f)
			check(id, FindingOpen)
		}

		// Plan review and a finished change keep it in progress.
		tk := start(id)
		if _, err := e.s.StartFinding(ctx, id, e.task("")); !errors.Is(err, ErrConflict) {
			t.Errorf("second start: %v", err)
		}
		if _, err := e.s.DismissFinding(ctx, id, "dev", "no"); !errors.Is(err, ErrConflict) {
			t.Errorf("dismiss while running: %v", err)
		}
		if _, err := e.s.ReopenFinding(ctx, id); !errors.Is(err, ErrConflict) {
			t.Errorf("reopen while running: %v", err)
		}
		finish(tk, Finish{Status: TaskAwaitingApproval, Checkpoint: []byte("{}")})
		check(id, FindingInProgress)
		// Giving up on the plan, then approving it after all.
		if _, err := e.s.ReopenFinding(ctx, id); err != nil {
			t.Fatal(err)
		}
		check(id, FindingOpen)
		if _, err := e.s.RequestResume(ctx, tk.ID, ResumeApprove, "", "dev"); err != nil {
			t.Fatal(err)
		}
		check(id, FindingInProgress)
		if _, err := e.s.ClaimTask(ctx, "r", "img", 0); err != nil {
			t.Fatal(err)
		}
		finish(tk, Finish{Status: TaskDone, CommitSHA: "c1", Bundle: []byte("b")})
		check(id, FindingInProgress)
		if l, _ := e.s.ClaimPullRequestChecks(ctx, e.base.Add(time.Hour), 10); len(l) != 0 {
			t.Errorf("checks without a pull request: %+v", l)
		}

		// With a pull request it stays in progress, also after the task is gone.
		publish := func(tk Task, url string, n int) {
			t.Helper()
			if _, err := e.s.StartPublish(ctx, tk.ID, "dev", false); err != nil {
				t.Fatal(err)
			}
			if err := e.s.FinishPublish(ctx, tk.ID, PublishOutcome{URL: url, Number: n}); err != nil {
				t.Fatal(err)
			}
		}
		publish(tk, "https://h/pull/7", 7)
		if f := check(id, FindingInProgress); f.PRNumber != 7 || f.PRState != PROpen {
			t.Errorf("with a pull request = %+v", f)
		}
		now := e.base.Add(2 * time.Hour)
		e.setClock(now)
		if l, err := e.s.ClaimPullRequestChecks(ctx, now, 10); err != nil || len(l) != 1 || l[0].PRURL != "https://h/pull/7" || l[0].RepoPath != "acme/api" {
			t.Errorf("checks = %+v, %v", l, err)
		}
		if l, _ := e.s.ClaimPullRequestChecks(ctx, now, 10); len(l) != 0 {
			t.Errorf("checked twice: %+v", l)
		}
		if _, err := e.s.DeleteTasksBefore(ctx, now); err != nil {
			t.Fatal(err)
		}
		if f := check(id, FindingInProgress); f.TaskID != "" {
			t.Errorf("task link = %q", f.TaskID)
		}

		// Closed without a merge: open again, and the next one counts.
		if ok, err := e.s.ClosePullRequest(ctx, id, "https://h/pull/7", PRClosed, now); !ok || err != nil {
			t.Errorf("close = %v, %v", ok, err)
		}
		check(id, FindingOpen)
		tk = start(id)
		if f := e.get(t, id); f.PRURL != "" || f.PRState != "" {
			t.Errorf("old pull request kept: %+v", f)
		}
		finish(tk, Finish{Status: TaskDone, CommitSHA: "c2", Bundle: []byte("b")})
		publish(tk, "https://h/pull/8", 8)
		check(id, FindingInProgress)
		if ok, _ := e.s.ClosePullRequest(ctx, id, "https://h/pull/7", PRMerged, now); ok {
			t.Error("another pull request fixed the finding")
		}
		merged := now.Add(time.Minute)
		if ok, err := e.s.ClosePullRequest(ctx, id, "https://h/pull/8", PRMerged, merged); !ok || err != nil {
			t.Errorf("merge = %v, %v", ok, err)
		}
		if f := check(id, FindingFixed); f.FixedAt == nil || !f.FixedAt.Equal(merged) || f.PRState != PRMerged {
			t.Errorf("fixed = %+v", f)
		}

		// A scan that began before the merge says nothing about the fix.
		e.save(t, merged.Add(-time.Minute), found("v1-a", "SQL injection", "high", "security"))
		check(id, FindingFixed)
		if n := e.save(t, merged.Add(time.Minute), found("v1-a", "SQL injection", "high", "security")); n != 0 {
			t.Errorf("a finding that came back counts as new")
		}
		if f := check(id, FindingOpen); f.FixedAt != nil {
			t.Errorf("came back = %+v", f)
		}
	})
}

func TestDismissFinding(t *testing.T) {
	eachStore(t, func(t *testing.T, e findingEnv) {
		ctx := context.Background()
		e.save(t, e.base, found("v1-a", "SQL injection", "high", "security"))
		id := e.only(t).ID
		f, err := e.s.DismissFinding(ctx, id, "dev@example.com", "test data only")
		if err != nil || f.Status != FindingDismissed || f.DismissedBy != "dev@example.com" || f.DismissReason != "test data only" || !f.DismissedAt.Equal(e.base) {
			t.Errorf("dismissed = %+v, %v", f, err)
		}
		if _, err := e.s.DismissFinding(ctx, id, "x", "y"); !errors.Is(err, ErrConflict) {
			t.Errorf("dismiss twice: %v", err)
		}
		if _, err := e.s.StartFinding(ctx, id, e.task("")); !errors.Is(err, ErrConflict) {
			t.Errorf("start a dismissed finding: %v", err)
		}
		e.save(t, e.base.Add(time.Hour), found("v1-a", "SQL injection", "high", "security"))
		if f := e.get(t, id); f.Status != FindingDismissed {
			t.Errorf("a scan brought a dismissed finding back: %+v", f)
		}
		if f, err = e.s.ReopenFinding(ctx, id); err != nil || f.Status != FindingOpen || f.DismissedBy != "" || f.DismissedAt != nil {
			t.Errorf("reopened = %+v, %v", f, err)
		}
		if _, err := e.s.ReopenFinding(ctx, "6f1c2e7a-0000-4000-8000-000000000000"); !errors.Is(err, ErrNotFound) {
			t.Errorf("reopen a missing finding: %v", err)
		}
	})
}

func TestStartFindingOnce(t *testing.T) {
	eachStore(t, func(t *testing.T, e findingEnv) {
		e.save(t, e.base, found("v1-a", "SQL injection", "high", "security"))
		id := e.only(t).ID
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok := 0
		for range 8 {
			wg.Go(func() {
				if _, err := e.s.StartFinding(context.Background(), id, e.task("")); err == nil {
					mu.Lock()
					ok++
					mu.Unlock()
				} else if !errors.Is(err, ErrConflict) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if l, _ := e.s.ListTasks(context.Background(), 50, 0); ok != 1 || len(l) != 1 {
			t.Errorf("%d starts, %d tasks; want one", ok, len(l))
		}
	})
}

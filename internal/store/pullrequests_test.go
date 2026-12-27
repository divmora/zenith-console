package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
)

// opened returns a repository and a pull request that a task opened there.
func opened(t *testing.T, s Store, number int) (Repo, PullRequest) {
	t.Helper()
	ctx := context.Background()
	h, err := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", TokenEnv: "T", CreatedBy: "a"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "acme/api", DefaultBranch: "main", CreatedBy: "a"})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.CreateTask(ctx, Task{RepoID: r.ID, HostID: h.ID, RepoPath: r.Path, BaseBranch: "main", Prompt: "p", Model: "claude", CreatedBy: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, tk.ID, Finish{Status: TaskDone, Branch: "zenith/x", CommitSHA: "c1", Bundle: []byte("b")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartPublish(ctx, tk.ID, "dev", false); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishPublish(ctx, tk.ID, PublishOutcome{URL: "https://github.com/acme/api/pull/7", Number: number}); err != nil {
		t.Fatal(err)
	}
	p, err := s.FindPullRequest(ctx, r.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	if p.TaskID != tk.ID || p.Branch != "zenith/x" || p.BaseBranch != "main" || p.State != PROpen || p.Model != "claude" ||
		p.HostID != h.ID || p.RepoPath != "acme/api" || p.URL != "https://github.com/acme/api/pull/7" {
		t.Fatalf("pull request = %+v", p)
	}
	return r, p
}

func TestRevisePullRequest(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			repo, pr := opened(t, s, 7)
			if _, err := s.FindPullRequest(ctx, repo.ID, 8); !errors.Is(err, ErrNotFound) {
				t.Errorf("someone else's pull request: %v", err)
			}
			if _, err := s.StartRevise(ctx, "nope", Task{}, ReviseInput{}); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown pull request: %v", err)
			}
			in := ReviseInput{Comments: []ReviewComment{{Comment: protocol.Comment{ID: "1", Body: "why?\x00"}, Kind: "line", ReplyTo: "9"}},
				Logs: []CILog{{Name: "test", Text: "FAIL \xff"}}}
			setClock(base.Add(time.Second))
			first, err := s.StartRevise(ctx, pr.ID, Task{Source: SourceCI, CreatedBy: "zenith-console"}, in)
			if err != nil {
				t.Fatal(err)
			}
			setClock(base.Add(2 * time.Second))
			second, err := s.StartRevise(ctx, pr.ID, Task{Source: SourceReview, Model: "other", CreatedBy: "github:dev"}, ReviseInput{})
			if err != nil {
				t.Fatal(err)
			}
			setClock(base.Add(3 * time.Second))
			other, err := s.CreateTask(ctx, Task{RepoID: repo.ID, RepoPath: repo.Path, BaseBranch: "main", Prompt: "p", CreatedBy: "dev"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.GetTask(ctx, first.ID)
			if err != nil || got.Kind != KindRevise || got.PullRequestID != pr.ID || got.PRNumber != 7 || got.PRURL != pr.URL || got.Model != "claude" ||
				got.RepoID != repo.ID || got.HostID != repo.HostID || got.BaseBranch != "main" {
				t.Errorf("task = %+v, %v", got, err)
			}
			if second.Model != "other" {
				t.Errorf("model = %q", second.Model)
			}
			stored, err := s.TaskReviseInput(ctx, first.ID)
			if err != nil || len(stored.Comments) != 1 || stored.Comments[0].Body != "why?" || stored.Comments[0].ReplyTo != "9" || stored.Comments[0].ID != "1" ||
				len(stored.Logs) != 1 || stored.Logs[0].Text != "FAIL \uFFFD" {
				t.Errorf("input = %+v, %v", stored, err)
			}
			if _, err := s.TaskReviseInput(ctx, other.ID); !errors.Is(err, ErrNotFound) {
				t.Errorf("input of another task: %v", err)
			}

			// One at a time on a pull request; other tasks go on.
			claim := func(want string) {
				t.Helper()
				c, err := s.ClaimTask(ctx, "r", "img", 0)
				id := ""
				if c != nil {
					id = c.ID
				}
				if err != nil || id != want {
					t.Fatalf("claimed %q, want %q (%v)", id, want, err)
				}
			}
			claim(first.ID)
			claim(other.ID)
			claim("")
			if err := s.FinishTask(ctx, first.ID, Finish{Status: TaskDone, Branch: "zenith/x", CommitSHA: "c2", Bundle: []byte("b"), Publish: true}); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetTask(ctx, first.ID); got.PublishState != PublishRunning || got.PublishedBy != "zenith-console" {
				t.Errorf("finished = %+v", got)
			}
			claim("") // still publishing
			if err := s.FinishPublish(ctx, first.ID, PublishOutcome{URL: pr.URL, Number: 7}); err != nil {
				t.Fatal(err)
			}
			claim(second.ID)
			if p, _ := s.FindPullRequest(ctx, repo.ID, 7); p.TaskID != pr.TaskID || p.ID != pr.ID {
				t.Errorf("a revision replaced the pull request: %+v", p)
			}
			days, err := s.DailyStats(ctx, base.Add(-time.Hour))
			if err != nil || len(days) != 1 || days[0].Published != 1 {
				t.Errorf("stats = %+v, %v", days, err)
			}

			// The pull request outlives the task that opened it.
			if _, err := s.DeleteTasksBefore(ctx, base.Add(500*time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if p, err := s.GetPullRequest(ctx, pr.ID); err != nil || p.TaskID != "" {
				t.Errorf("after retention: %+v, %v", p, err)
			}
			if r, err := s.UpdateRepo(ctx, repo.ID, RepoSettings{FixCI: true}); err != nil || !r.FixCI || r.Path != repo.Path {
				t.Errorf("settings: %+v, %v", r, err)
			}
			if _, err := s.UpdateRepo(ctx, "nope", RepoSettings{}); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown repository: %v", err)
			}
			if err := s.DeleteRepo(ctx, repo.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetPullRequest(ctx, pr.ID); !errors.Is(err, ErrNotFound) {
				t.Errorf("after its repository was removed: %v", err)
			}
			if got, err := s.GetTask(ctx, second.ID); err != nil || got.PullRequestID != "" {
				t.Errorf("task after its repository was removed: %+v, %v", got, err)
			}
		})
	}
}

func TestCIFixes(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			repo, pr := opened(t, s, 7)
			claim := func(at time.Duration, want int) {
				t.Helper()
				setClock(base.Add(at))
				l, err := s.ClaimCIChecks(ctx, base.Add(at-5*time.Minute), 10)
				if err != nil || len(l) != want || want == 1 && (l[0].ID != pr.ID || l[0].RepoPath != repo.Path) {
					t.Fatalf("after %s: %+v, %v", at, l, err)
				}
			}
			claim(0, 0) // the option is off
			if _, err := s.UpdateRepo(ctx, repo.ID, RepoSettings{FixCI: true}); err != nil {
				t.Fatal(err)
			}
			claim(0, 1)
			claim(time.Minute, 0) // just checked
			tk, err := s.StartCIFix(ctx, pr, "sha1", Task{Source: SourceCI, CreatedBy: "x"}, ReviseInput{Logs: []CILog{{Name: "n", Text: "t"}}})
			if err != nil || tk.Kind != KindRevise {
				t.Fatalf("%+v, %v", tk, err)
			}
			got, _ := s.GetPullRequest(ctx, pr.ID)
			if got.CIAttempts != 1 || got.CIKey != "sha1" || got.CITaskID != tk.ID || got.CIStopped {
				t.Errorf("after the start: %+v", got)
			}
			for what, p := range map[string]PullRequest{"out of date": pr, "a task waits": got} {
				if _, err := s.StartCIFix(ctx, p, "sha1", Task{CreatedBy: "x"}, ReviseInput{}); !errors.Is(err, ErrConflict) {
					t.Errorf("%s: %v", what, err)
				}
			}
			claim(10*time.Minute, 0) // the task waits
			if _, err := s.RequestCancel(ctx, tk.ID, "dev"); err != nil {
				t.Fatal(err)
			}
			claim(10*time.Minute, 1)
			if err := s.StopCIFixes(ctx, pr.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.StartCIFix(ctx, got, "sha2", Task{CreatedBy: "x"}, ReviseInput{}); !errors.Is(err, ErrConflict) {
				t.Errorf("after stopping: %v", err)
			}
			if err := s.ResetCIFixes(ctx, pr.ID); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetPullRequest(ctx, pr.ID); got.CIAttempts != 0 || got.CIKey != "" || got.CITaskID != "" || got.CIStopped {
				t.Errorf("after the reset: %+v", got)
			}
			if err := s.SetPullRequestState(ctx, pr.ID, PRMerged); err != nil {
				t.Fatal(err)
			}
			claim(time.Hour, 0)
		})
	}
}

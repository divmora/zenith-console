package tasks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

// ciEnv is a runner with a fake GitHub whose pull request 12 has CI.
type ciEnv struct {
	*env
	pr store.PullRequest

	mu       sync.Mutex
	sha      string // the pull request's head
	state    string
	failing  bool // CI at sha
	onMain   bool // the job fails on main too
	noAnswer bool // comments fail
	comments []string
	run      executortest.Script // zenith's
	publish  executortest.Script
}

func ciSetup(t *testing.T) *ciEnv {
	e := &ciEnv{env: setup(t, nil, nil), sha: "sha0", state: "open", failing: true,
		run:     executortest.Script{Lines: [][]byte{resultEvent(1, "done", true)}, Diff: "d", Bundle: []byte("b")},
		publish: executortest.Script{Lines: [][]byte{[]byte(`{"url":"https://github.com/divmora/demo/pull/12","number":12}`)}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		conclusion := func(failing bool) string {
			if failing {
				return "failure"
			}
			return "success"
		}
		p := strings.TrimPrefix(r.URL.Path, "/repos/divmora/demo")
		switch {
		case p == "/pulls/12":
			_, _ = w.Write([]byte(`{"state":"` + e.state + `","head":{"sha":"` + e.sha + `"}}`))
		case p == "/actions/runs":
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":1,"name":"CI","workflow_id":3,"event":"push","status":"completed","conclusion":"` + conclusion(e.failing) + `"}]}`))
		case p == "/actions/workflows/3/runs":
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":2,"name":"CI","workflow_id":3,"event":"push","status":"completed","conclusion":"` + conclusion(e.onMain) + `"}]}`))
		case strings.HasSuffix(p, "/jobs"):
			_, _ = w.Write([]byte(`{"jobs":[{"id":5,"name":"test","conclusion":"failure"}]}`))
		case p == "/actions/jobs/5/logs":
			_, _ = w.Write([]byte("API_TOKEN=r9Fq2LmZx81KpQwe7Tn4\nghs_secrettoken\n--- FAIL: TestTotals\n"))
		case p == "/issues/12/comments":
			if e.noAnswer {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			e.comments = append(e.comments, in["body"])
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	e.host, _ = e.st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "GH", BaseURL: "https://gh.example.com", APIURL: srv.URL, TokenEnv: "GH_TOKEN"})
	e.repo, _ = e.st.CreateRepo(ctx, store.Repo{HostID: e.host.ID, Path: "divmora/demo", DefaultBranch: "main"})
	e.repo, _ = e.st.UpdateRepo(ctx, e.repo.ID, store.RepoSettings{FixCI: true})
	e.pr = e.pullRequest(t, 12)
	e.fake.Script = func(j executor.Job) executortest.Script {
		e.mu.Lock()
		defer e.mu.Unlock()
		if strings.HasSuffix(j.ID, "-publish") {
			return e.publish
		}
		return e.run
	}
	e.r.PublicURL = "https://zc.example.com"
	e.r.Cfg.PullRequestEvery = time.Hour // the tests check by hand
	e.r.init()
	return e
}

func (e *ciEnv) set(f func()) { e.mu.Lock(); defer e.mu.Unlock(); f() }

// check looks at the pull request's CI once and runs what that started.
func (e *ciEnv) check(t *testing.T) *store.Task {
	t.Helper()
	ctx := context.Background()
	pr, err := e.st.GetPullRequest(ctx, e.pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.r.checkCI(ctx, pr); err != nil {
		t.Logf("check: %v", err)
	}
	tk, err := e.st.ClaimTask(ctx, "r", "zenith:test", 0)
	if err != nil {
		t.Fatal(err)
	}
	if tk == nil {
		return nil
	}
	e.r.runTask(ctx, *tk)
	e.r.wg.Wait() // publishing
	got, err := e.st.GetTask(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &got
}

func (e *ciEnv) said() []string { e.mu.Lock(); defer e.mu.Unlock(); return e.comments }

func TestFixesFailingCI(t *testing.T) {
	e := ciSetup(t)
	tk := e.check(t)
	if tk == nil || tk.Source != store.SourceCI || tk.Status != store.TaskDone || tk.PublishState != store.PublishDone || tk.PRNumber != 12 {
		t.Fatalf("task = %+v", tk)
	}
	log := string(e.fake.CallsSeen()[0].Written["ci-1-ci-test.log"])
	if !strings.Contains(log, "FAIL: TestTotals") || strings.Contains(log, "r9Fq2LmZx81KpQwe7Tn4") || strings.Contains(log, "ghs_secrettoken") {
		t.Errorf("log = %q", log)
	}
	if got := e.check(t); got != nil {
		t.Errorf("a second fix before the first one's CI: %+v", got)
	}
	// The fix didn't help: one more, then a comment, once.
	e.set(func() { e.sha = "sha1" })
	if tk := e.check(t); tk == nil || tk.PublishState != store.PublishDone {
		t.Fatalf("second attempt = %+v", tk)
	}
	e.set(func() { e.sha, e.noAnswer = "sha2", true })
	e.check(t)
	e.set(func() { e.noAnswer = false }) // the comment is tried again
	for range 3 {
		if got := e.check(t); got != nil {
			t.Fatalf("a third attempt: %+v", got)
		}
	}
	if c := e.said(); len(c) != 1 || !strings.Contains(c[0], "tried 2 times") || !strings.Contains(c[0], "`CI / test`") || !strings.Contains(c[0], "https://zc.example.com/tasks/") {
		t.Errorf("comments = %q", c)
	}
	e.set(func() { e.sha = "sha3" })
	if e.check(t) != nil {
		t.Error("it went on after giving up")
	}
	// Passing CI starts over.
	e.set(func() { e.failing = false })
	e.check(t)
	e.set(func() { e.failing, e.sha = true, "sha4" })
	if e.check(t) == nil {
		t.Error("no fix for a new failure after CI passed")
	}
}

func TestCIFixWithNothingToChange(t *testing.T) {
	e := ciSetup(t)
	e.set(func() {
		e.run = executortest.Script{Lines: [][]byte{ev(1, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "done", "summary": "The test is flaky, cc @octocat"}})}}
	})
	e.check(t)
	for range 2 {
		if e.check(t) != nil {
			t.Error("tried again")
		}
	}
	if c := e.said(); len(c) != 1 || !strings.Contains(c[0], "found nothing to change") || !strings.Contains(c[0], "flaky") || strings.Contains(c[0], "@octocat") {
		t.Errorf("comments = %q", c)
	}
}

func TestCIFixThatFails(t *testing.T) {
	e := ciSetup(t)
	e.set(func() { e.publish = executortest.Script{ExitCode: 2, Logs: "zenith: lines that look like credentials"} })
	for range 2 {
		if tk := e.check(t); tk == nil || tk.PublishState != store.PublishFailed {
			t.Fatalf("attempt = %+v", tk)
		}
	}
	for range 2 {
		if e.check(t) != nil {
			t.Error("over the limit")
		}
	}
	if c := e.said(); len(c) != 1 || !strings.Contains(c[0], "could not be pushed") {
		t.Errorf("comments = %q", c)
	}
}

func TestCINotFixed(t *testing.T) {
	for name, change := range map[string]func(*ciEnv){
		"passes":           func(e *ciEnv) { e.failing = false },
		"fails on main":    func(e *ciEnv) { e.onMain = true },
		"merged meanwhile": func(e *ciEnv) { e.state = "closed" },
	} {
		t.Run(name, func(t *testing.T) {
			e := ciSetup(t)
			e.set(func() { change(e) })
			if tk := e.check(t); tk != nil || len(e.said()) > 0 {
				t.Errorf("task %+v, comments %q", tk, e.said())
			}
			if pr, _ := e.st.GetPullRequest(context.Background(), e.pr.ID); (pr.State == store.PROpen) != (e.state == "open") {
				t.Errorf("state = %s", pr.State)
			}
		})
	}
	t.Run("stopped by a person", func(t *testing.T) {
		e := ciSetup(t)
		ctx := context.Background()
		if err := e.r.checkCI(ctx, e.pr); err != nil {
			t.Fatal(err)
		}
		l, _ := e.st.ListTasks(ctx, 1, 0)
		if _, err := e.st.RequestCancel(ctx, l[0].ID, "dev"); err != nil || l[0].Source != store.SourceCI {
			t.Fatal(err, l[0])
		}
		if e.check(t) != nil {
			t.Error("started again")
		}
	})
}

// The loop, with the option on and off.
func TestCILoopNeedsTheOption(t *testing.T) {
	for _, on := range []bool{true, false} {
		e := ciSetup(t)
		if _, err := e.st.UpdateRepo(context.Background(), e.repo.ID, store.RepoSettings{FixCI: on}); err != nil {
			t.Fatal(err)
		}
		e.r.checkAllCI(context.Background())
		if tk, _ := e.st.ClaimTask(context.Background(), "r", "i", 0); (tk != nil) != on {
			t.Errorf("option %v: task %+v", on, tk)
		}
	}
}

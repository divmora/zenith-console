package tasks

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	r    *Runner
	st   *store.Memory
	fake *executortest.Fake
	repo store.Repo
	host store.Host
}

func setup(t *testing.T, lic *license.Manager, vars map[string]string) *env {
	t.Helper()
	st := store.NewMemory()
	ctx := context.Background()
	h, _ := st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com/", TokenEnv: "GH_TOKEN"})
	repo, _ := st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "divmora/demo", DefaultBranch: "main"})
	if vars == nil {
		vars = map[string]string{"GH_TOKEN": "ghs_secrettoken", "AWS_REGION": "us-east-1"}
	}
	fake := &executortest.Fake{}
	r := &Runner{Store: st, Exec: fake, Lic: lic, Log: quiet, Getenv: func(k string) string { return vars[k] },
		Cfg: Config{Image: "zenith:test", DefaultModel: "bedrock:m1", PassEnv: []string{"AWS_REGION", "AWS_PROFILE"},
			TaskTimeout: time.Minute, CloneDepth: 7, Poll: 20 * time.Millisecond, HeartbeatEvery: 20 * time.Millisecond}}
	return &env{r: r, st: st, fake: fake, repo: repo, host: h}
}

func (e *env) task(t *testing.T, mod func(*store.Task)) store.Task {
	t.Helper()
	tk := store.Task{RepoID: e.repo.ID, HostID: e.host.ID, RepoPath: e.repo.Path, BaseBranch: "main", Prompt: "Add a README", CreatedBy: "dev"}
	if mod != nil {
		mod(&tk)
	}
	tk, err := e.st.CreateTask(context.Background(), tk)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// start runs the runner until the test ends.
func (e *env) start(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.r.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (e *env) wait(t *testing.T, id string, ok func(store.Task) bool) store.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tk, err := e.st.GetTask(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if ok(tk) {
			return tk
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never reached the state: %+v", tk)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func finished(tk store.Task) bool { return store.Finished(tk.Status) }

func ev(seq int, typ string, extra map[string]any) []byte {
	m := map[string]any{"v": 1, "seq": seq, "type": typ}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

func resultEvent(seq int, status string, commit bool) []byte {
	res := map[string]any{"v": 1, "status": status, "task": "Add a README", "model": "bedrock:m1", "steps": 3,
		"usage": map[string]any{"input_tokens": 100, "output_tokens": 20, "model_calls": 3}, "limits": map[string]any{}}
	if commit {
		res["branch"], res["base_sha"], res["commit_sha"] = "zenith/add-readme", "1111111", "2222222"
	}
	if status != "done" {
		res["error"] = "the agent gave up"
	}
	return ev(seq, "task_finished", map[string]any{"result": res})
}

func TestTaskRunsToDone(t *testing.T) {
	e := setup(t, nil, nil)
	e.fake.Default = executortest.Script{
		Lines: [][]byte{ev(1, "task_started", nil), []byte("not json"), ev(2, "tool_call", map[string]any{"tool": map[string]any{"name": "write_file"}}),
			resultEvent(3, "done", true)},
		Diff: "diff --git a/README.md b/README.md\n", Bundle: []byte("bundle-bytes"),
	}
	tk := e.task(t, nil)
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskDone || got.Branch != "zenith/add-readme" || got.CommitSHA != "2222222" || !got.HasDiff || !got.HasBundle ||
		got.ExitCode == nil || *got.ExitCode != 0 || got.Image != "zenith:test" {
		t.Errorf("task = %+v", got)
	}
	evs, _ := e.st.ListEvents(context.Background(), tk.ID, 0, 10)
	if len(evs) != 3 || evs[2].Type != "task_finished" {
		t.Errorf("events = %+v", evs)
	}
	jobs := e.fake.JobsSeen()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d", len(jobs))
	}
	j := jobs[0]
	wantHeader := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:ghs_secrettoken"))
	if j.CloneURL != "https://github.com/divmora/demo.git" || j.AuthHeader != wantHeader || j.BaseBranch != "main" || j.Image != "zenith:test" {
		t.Errorf("job = %+v", j)
	}
	call := e.fake.CallsSeen()[0]
	if len(call.Env) != 1 || call.Env["AWS_REGION"] != "us-east-1" {
		t.Errorf("env = %v (unset variables must not be passed, the token never)", call.Env)
	}
	args := strings.Join(call.Args, " ")
	for _, want := range []string{"run ", "--events - ", "--task Add a README", "--model bedrock:m1", "--result /tmp/zenith-result.json"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q lack %q", args, want)
		}
	}
	if strings.Contains(args, "ghs_secrettoken") {
		t.Error("the host token reached zenith's arguments")
	}
	if e.fake.ClosedCount() != 1 {
		t.Errorf("sandbox closed %d times", e.fake.ClosedCount())
	}
}

func TestAgentFailure(t *testing.T) {
	e := setup(t, nil, nil)
	e.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, "failed", false)}, ExitCode: 30}
	tk := e.task(t, func(tk *store.Task) { tk.Persona, tk.Prompt, tk.Model = "sentinel", "", "anthropic:claude" })
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskFailed || got.Error != "the agent gave up" || *got.ExitCode != 30 || got.HasDiff {
		t.Errorf("task = %+v", got)
	}
	args := strings.Join(e.fake.CallsSeen()[0].Args, " ")
	if !strings.Contains(args, "--persona sentinel") || strings.Contains(args, "--task") || !strings.Contains(args, "--model anthropic:claude") {
		t.Errorf("args = %q", args)
	}
}

func TestSandboxFailures(t *testing.T) {
	tests := map[string]struct {
		script executortest.Script
		vars   map[string]string
		want   string
	}{
		"no result":   {executortest.Script{ExitCode: 1, Logs: "progress\nzenith: no model configured\n"}, nil, "no model configured"},
		"clone fails": {executortest.Script{PrepareErr: &executor.RunError{Step: "clone", Message: "repository not found"}}, nil, "repository not found"},
		"run error":   {executortest.Script{RunErr: errors.New("docker: daemon not running")}, nil, "daemon not running"},
		"no token":    {executortest.Script{}, map[string]string{}, "set GH_TOKEN"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := setup(t, nil, tt.vars)
			e.fake.Default = tt.script
			tk := e.task(t, nil)
			e.start(t)
			got := e.wait(t, tk.ID, finished)
			if got.Status != store.TaskError || !strings.Contains(got.Error, tt.want) {
				t.Errorf("task = %s %q, want error with %q", got.Status, got.Error, tt.want)
			}
		})
	}
}

func TestCancelRunningTask(t *testing.T) {
	e := setup(t, nil, nil)
	started := make(chan struct{})
	e.fake.Default = executortest.Script{Lines: [][]byte{ev(1, "task_started", nil)}, Block: true, Started: started}
	tk := e.task(t, nil)
	e.start(t)
	<-started
	if _, err := e.st.RequestCancel(context.Background(), tk.ID, "boss"); err != nil {
		t.Fatal(err)
	}
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskCancelled || got.CancelledBy != "boss" {
		t.Errorf("task = %+v", got)
	}
	if e.fake.ClosedCount() != 1 {
		t.Error("the sandbox was not closed")
	}
}

func TestTimeout(t *testing.T) {
	e := setup(t, nil, nil)
	e.r.Cfg.TaskTimeout = 100 * time.Millisecond
	e.fake.Default = executortest.Script{Block: true}
	tk := e.task(t, nil)
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskError || !strings.Contains(got.Error, "timed out") {
		t.Errorf("task = %+v", got)
	}
}

func TestFreeCoreRunsOneTaskAtATime(t *testing.T) {
	e := setup(t, nil, nil)
	release := make(chan struct{})
	// The first task blocks until released; it holds the only slot.
	first := e.task(t, nil)
	second := e.task(t, nil)
	e.fake.Script = func(job executor.Job) executortest.Script {
		if job.ID == first.ID {
			<-release
		}
		return executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}
	}
	e.start(t)
	e.wait(t, first.ID, func(tk store.Task) bool { return tk.Status == store.TaskRunning })
	time.Sleep(100 * time.Millisecond)
	if got, _ := e.st.GetTask(context.Background(), second.ID); got.Status != store.TaskQueued {
		t.Errorf("second task ran beside the first on the free core: %s", got.Status)
	}
	close(release)
	e.wait(t, second.ID, finished)
}

func TestLimit(t *testing.T) {
	ent, _ := licensetest.Plan(t, "enterprise")
	for _, tt := range []struct {
		lic  *license.Manager
		max  int
		want int
	}{{nil, 0, 1}, {nil, 5, 1}, {ent, 0, 0}, {ent, 3, 3}} {
		r := &Runner{Lic: tt.lic, Cfg: Config{MaxConcurrency: tt.max}}
		if got := r.Limit(); got != tt.want {
			t.Errorf("Limit(licensed=%v, max=%d) = %d, want %d", tt.lic != nil, tt.max, got, tt.want)
		}
	}
}

func TestHub(t *testing.T) {
	h := NewHub()
	w := h.Wait("a")
	other := h.Wait("b")
	h.Notify("a")
	select {
	case <-w:
	case <-time.After(time.Second):
		t.Fatal("waiter not woken")
	}
	select {
	case <-other:
		t.Fatal("wrong task woken")
	default:
	}
}

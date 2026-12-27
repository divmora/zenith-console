package tasks

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
)

// TestDockerPlanApprovePublish runs C2 end to end against Docker and the
// real zenith image, with nothing leaving this machine:
//
//   - the code host is git's own smart-HTTP server (git http-backend) over
//     TLS on loopback, serving a bare repository; a test image built on the
//     zenith image trusts its certificate;
//   - the GitHub API is a fake on loopback that records the pull request;
//   - the model is a scripted OpenAI-compatible fake: it proposes a plan,
//     then (after approval) writes a file, finishes and reviews the change.
//
// It checks the plan stops the task, approval resumes it from the stored
// checkpoint in a new sandbox, and publishing pushes the commit to the
// remote and opens the pull request. Then the pull request's CI fails, and the
// console pushes a fix to it. Needs Docker and git:
// ZENITH_CONSOLE_TEST_DOCKER=1 (and optionally ZENITH_CONSOLE_TEST_IMAGE).
func TestDockerPlanApprovePublish(t *testing.T) {
	if os.Getenv("ZENITH_CONSOLE_TEST_DOCKER") == "" {
		t.Skip("set ZENITH_CONSOLE_TEST_DOCKER=1 to run against Docker")
	}
	base := os.Getenv("ZENITH_CONSOLE_TEST_IMAGE")
	if base == "" {
		base = "ghcr.io/divmora/zenith:0.5.0"
	}
	ctx := context.Background()
	dir := t.TempDir()
	gitRun := func(d string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = d
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// The remote: acme/demo.git with one commit on main.
	root := filepath.Join(dir, "srv")
	bare := filepath.Join(root, "acme", "demo.git")
	work := filepath.Join(dir, "work")
	gitRun(dir, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	gitRun(bare, "config", "http.receivepack", "true")
	gitRun(dir, "init", "--quiet", "--initial-branch=main", work)
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(work, "add", ".")
	gitRun(work, "commit", "--quiet", "-m", "initial")
	gitRun(work, "push", "--quiet", bare, "main")
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	gitSrv := httptest.NewUnstartedServer(&cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
	})
	gitSrv.Listener, _ = net.Listen("tcp", "127.0.0.1:0")
	gitSrv.StartTLS()
	defer gitSrv.Close()

	// A test image that trusts the git server's certificate.
	ctxDir := filepath.Join(dir, "img")
	_ = os.MkdirAll(ctxDir, 0o755)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: gitSrv.Certificate().Raw})
	_ = os.WriteFile(filepath.Join(ctxDir, "test-ca.crt"), certPEM, 0o644)
	_ = os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM "+base+"\nUSER root\nCOPY test-ca.crt /usr/local/share/ca-certificates/test-ca.crt\nRUN update-ca-certificates >/dev/null\nUSER 10001\n"), 0o644)
	image := "zenith-console-e2e:" + fmt.Sprint(time.Now().UnixNano())
	if out, err := exec.Command("docker", "build", "-q", "-t", image, ctxDir).CombinedOutput(); err != nil {
		t.Fatalf("build test image: %v\n%s", err, out)
	}
	defer func() { _ = exec.Command("docker", "rmi", "-f", image).Run() }()

	// The fake GitHub API.
	var apiMu sync.Mutex
	var created map[string]any
	api := http.NewServeMux()
	api.HandleFunc("GET /repos/acme/demo", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"default_branch":"main"}`))
	})
	api.HandleFunc("GET /repos/acme/demo/branches/{b}", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	head := "" // the pull request's, once it is open
	pull := func() string {
		if created == nil {
			return ""
		}
		out, err := exec.Command("git", "--git-dir", bare, "rev-parse", fmt.Sprint("refs/heads/", created["head"])).Output()
		if err != nil {
			t.Errorf("the pull request's branch: %v", err)
		}
		head = strings.TrimSpace(string(out))
		return fmt.Sprintf(`{"number":42,"html_url":"https://github.example/acme/demo/pull/42","state":"open","draft":false,"head":{"sha":%q},"base":{"ref":"main"}}`, head)
	}
	api.HandleFunc("GET /repos/acme/demo/pulls", func(w http.ResponseWriter, r *http.Request) {
		apiMu.Lock()
		defer apiMu.Unlock()
		_, _ = w.Write([]byte("[" + pull() + "]"))
	})
	// Its CI fails on the first commit and passes on the next.
	api.HandleFunc("GET /repos/acme/demo/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		apiMu.Lock()
		defer apiMu.Unlock()
		_, _ = w.Write([]byte(pull()))
	})
	firstHead := ""
	api.HandleFunc("GET /repos/acme/demo/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		apiMu.Lock()
		defer apiMu.Unlock()
		if firstHead == "" {
			firstHead = head
		}
		conclusion := "success"
		if r.URL.Query().Get("head_sha") == firstHead {
			conclusion = "failure"
		}
		_, _ = fmt.Fprintf(w, `{"workflow_runs":[{"id":1,"name":"CI","workflow_id":3,"event":"push","status":"completed","conclusion":%q}]}`, conclusion)
	})
	api.HandleFunc("GET /repos/acme/demo/actions/runs/1/jobs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jobs":[{"id":5,"name":"spelling","conclusion":"failure"}]}`))
	})
	api.HandleFunc("GET /repos/acme/demo/actions/workflows/3/runs", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"workflow_runs":[]}`)) })
	api.HandleFunc("GET /repos/acme/demo/actions/jobs/5/logs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("HELLO.md:1: greetings start with a capital letter\n"))
	})
	api.HandleFunc("POST /repos/acme/demo/pulls", func(w http.ResponseWriter, r *http.Request) {
		apiMu.Lock()
		_ = json.NewDecoder(r.Body).Decode(&created)
		apiMu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number":42,"html_url":"https://github.example/acme/demo/pull/42","draft":false}`))
	})
	apiSrv := httptest.NewServer(api)
	defer apiSrv.Close()

	// The fake model: plan, then write, then finish, then review the change.
	model := &scriptedModel{turns: []toolTurn{
		{"propose_plan", `{"plan":"1. Add HELLO.md with a greeting.\n2. Nothing to test."}`},
		{"run_command", `{"command":"cat dep.txt ~/kept; echo \"env:$APP_ENV:$API_KEY:$SETUP_ONLY:\""}`},
		{"write_file", `{"path":"HELLO.md","content":"hello from the plan\n"}`},
		{"finish", `{"summary":"Added HELLO.md as planned.","success":true}`},
		{"submit_review", `{"remarks":[],"performance_claim":"none","trade_off":"none"}`},
		// The fix for CI.
		{"write_file", `{"path":"HELLO.md","content":"Hello from the plan\n"}`},
		{"finish", `{"summary":"Capitalised the greeting.","success":true}`},
		{"submit_review", `{"remarks":[],"performance_claim":"none","trade_off":"none"}`},
	}}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	modelSrv := &http.Server{Handler: model, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = modelSrv.Serve(ln) }()
	defer func() { _ = modelSrv.Close() }()

	st := store.NewMemory()
	h, _ := st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "local", BaseURL: gitSrv.URL, APIURL: apiSrv.URL, TokenEnv: "GH_TOKEN"})
	repo, _ := st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "acme/demo", DefaultBranch: "main"})
	// The model is a profile: the console passes its key (from a variable
	// named in the profile) and endpoint into the sandbox under the
	// provider's own variables, where zenith reads them.
	vars := map[string]string{"GH_TOKEN": "local-test-token-123", "ZENITH_MODEL_KEY_FAKE": "model-key-456",
		"ZENITH_REPO_SECRET_API": "repo-secret-789", "ZENITH_REPO_SECRET_SETUP": "setup-secret-789"}
	// The setup script runs once: the plan's sandbox keeps its work for the others.
	if _, err := st.SetRepoEnvironment(ctx, repo.ID, store.RepoEnvironment{SetupScript: "echo \"with $SETUP_ONLY\"; echo dep-file > dep.txt; echo home-file > ~/kept",
		Variables: []store.RepoVariable{{Name: "APP_ENV", Value: "ci"}, {Name: "API_KEY", SecretEnv: "ZENITH_REPO_SECRET_API", Agent: true}, {Name: "SETUP_ONLY", SecretEnv: "ZENITH_REPO_SECRET_SETUP"}}}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = (&executor.Docker{}).DropCache(context.Background(), repo.ID) }()
	getenv := func(k string) string { return vars[k] }
	ms := &models.Service{Store: st, Getenv: getenv}
	if _, err := st.PutModelProfile(ctx, store.ModelProfile{Name: "fake", Provider: "openai-compatible", Model: "fake",
		APIKeyEnv: "ZENITH_MODEL_KEY_FAKE", BaseURL: "http://" + ln.Addr().String() + "/v1", InputPrice: 1000, OutputPrice: 2000, CachedInputPrice: new(100.0)}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: st, Exec: &executor.Docker{Network: "host", CPUs: "1", Memory: "1g", PIDs: 512}, Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Getenv: getenv, Models: ms,
		Cfg: Config{Image: image, CloneDepth: 1, TaskTimeout: 10 * time.Minute, Poll: 200 * time.Millisecond, PullRequestEvery: time.Second}}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { r.Run(rctx); close(done) }()
	defer func() { cancel(); <-done }()

	wait := func(id string, ok func(store.Task) bool) store.Task {
		t.Helper()
		deadline := time.Now().Add(8 * time.Minute)
		for {
			got, _ := st.GetTask(ctx, id)
			if ok(got) {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("task stuck: %+v", got)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	tk, _ := st.CreateTask(ctx, store.Task{RepoID: repo.ID, HostID: h.ID, RepoPath: repo.Path, BaseBranch: "main", Prompt: "Add HELLO.md", ApprovePlan: true, CreatedBy: "dev"})
	r.Wake()
	got := wait(tk.ID, func(x store.Task) bool { return store.Finished(x.Status) })
	if got.Status != store.TaskAwaitingApproval || !got.HasCheckpoint {
		t.Fatalf("after planning: %s %q", got.Status, got.Error)
	}
	var res struct {
		Plan string `json:"plan"`
	}
	_ = json.Unmarshal(got.Result, &res)
	if !strings.Contains(res.Plan, "HELLO.md") {
		t.Errorf("plan = %q", res.Plan)
	}

	// While the plan waits, main moves on by more than the clone's depth:
	// resuming and publishing need the plan's base commit all the same.
	for i := range 12 {
		gitRun(work, "commit", "--quiet", "--allow-empty", "-m", fmt.Sprintf("later %d", i))
	}
	gitRun(work, "push", "--quiet", bare, "main")

	if _, err := st.RequestResume(ctx, tk.ID, store.ResumeApprove, "", "lead"); err != nil {
		t.Fatal(err)
	}
	r.Wake()
	got = wait(tk.ID, func(x store.Task) bool { return store.Finished(x.Status) })
	if got.Status != store.TaskDone || got.CommitSHA == "" || !got.HasBundle {
		t.Fatalf("after approval: %s %q", got.Status, got.Error)
	}
	// Five model calls (one is the review) of 100 in (60 cached) / 10 out at $1000 ($100) / $2000
	// per million, over both runs.
	if got.ModelCalls != 5 || got.InputTokens != 500 || got.OutputTokens != 50 || got.ModelSpec != "openai-compatible:fake" || got.CostUSD < 0.329 || got.CostUSD > 0.331 {
		t.Errorf("usage = calls %d, in %d, out %d, spec %q, cost %v", got.ModelCalls, got.InputTokens, got.OutputTokens, got.ModelSpec, got.CostUSD)
	}
	diff, _ := st.TaskDiff(ctx, tk.ID)
	if !strings.Contains(diff, "+hello from the plan") || strings.Contains(diff, "dep.txt") {
		t.Errorf("diff = %q", diff)
	}
	evs, _ := st.ListEvents(ctx, tk.ID, 0, 1000)
	all := ""
	for i, e := range evs {
		all += string(e.Data) + "\n"
		if e.Seq != i+1 {
			t.Fatalf("event %d has seq %d: the second run's events must follow the first's", i, e.Seq)
		}
		if strings.Contains(string(e.Data), "local-test-token-123") || strings.Contains(string(e.Data), "model-key-456") || strings.Contains(string(e.Data), "-secret-789") {
			t.Errorf("event %d carries a secret", e.Seq)
		}
	}

	// The first sandbox ran the script, the second found its work, and the
	// agent got the variables meant for it.
	for _, want := range []string{`"state":"done"`, `with [REDACTED]`, `"state":"cached"`, `dep-file\nhome-file\nenv:ci:[REDACTED]::`} {
		if !strings.Contains(all, want) {
			t.Errorf("no %s in the events:\n%s", want, all)
		}
	}

	started, err := st.StartPublish(ctx, tk.ID, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	r.Publish(started, PublishOptions{By: "dev", Title: "Add HELLO.md"})
	got = wait(tk.ID, func(x store.Task) bool { return x.PublishState != store.PublishRunning })
	if got.PublishState != store.PublishDone || got.PRNumber != 42 {
		t.Fatalf("publish: %s %q", got.PublishState, got.PublishError)
	}
	apiMu.Lock()
	if created["head"] != got.Branch || created["base"] != "main" || created["title"] != "Add HELLO.md" ||
		!strings.Contains(fmt.Sprint(created["body"]), "has no open remarks") {
		t.Errorf("pull request = %v", created)
	}
	apiMu.Unlock()
	out, err := exec.Command("git", "--git-dir", bare, "rev-parse", "refs/heads/"+got.Branch).Output()
	if err != nil || strings.TrimSpace(string(out)) != got.CommitSHA {
		t.Errorf("remote branch %s = %q, want %s (%v)", got.Branch, out, got.CommitSHA, err)
	}
	if out, _ := exec.Command("docker", "volume", "ls", "-q", "--filter", "label=zenith-console.task").Output(); strings.Contains(string(out), tk.ID) {
		t.Errorf("volumes left: %s", out)
	}

	// CI fails on the pull request: the console adds a commit to it.
	if _, err := st.UpdateRepo(ctx, repo.ID, store.RepoSettings{FixCI: true}); err != nil {
		t.Fatal(err)
	}
	var fix store.Task
	for deadline := time.Now().Add(time.Minute); fix.Kind != store.KindRevise; time.Sleep(200 * time.Millisecond) {
		if l, _ := st.ListTasks(ctx, 1, 0); len(l) > 0 {
			fix = l[0]
		}
		if time.Now().After(deadline) {
			t.Fatal("no task for the failing CI")
		}
	}
	fix = wait(fix.ID, func(x store.Task) bool { return store.Finished(x.Status) && x.PublishState != store.PublishRunning })
	if fix.Status != store.TaskDone || fix.PublishState != store.PublishDone || fix.PRNumber != 42 || fix.Branch != got.Branch {
		t.Fatalf("CI fix: %s %q, publish %s %q", fix.Status, fix.Error, fix.PublishState, fix.PublishError)
	}
	out, err = exec.Command("git", "--git-dir", bare, "log", "--format=%H", "-2", "refs/heads/"+got.Branch).Output()
	if want := fix.CommitSHA + "\n" + got.CommitSHA; err != nil || strings.TrimSpace(string(out)) != want {
		t.Errorf("the branch has %q, want %q (%v)", out, want, err)
	}
	if diff, _ := st.TaskDiff(ctx, fix.ID); !strings.Contains(diff, "+Hello from the plan") {
		t.Errorf("CI fix diff = %q", diff)
	}
	pr, _ := st.FindPullRequest(ctx, repo.ID, 42)
	for deadline := time.Now().Add(time.Minute); pr.CIAttempts > 0; time.Sleep(200 * time.Millisecond) {
		pr, _ = st.GetPullRequest(ctx, pr.ID)
		if time.Now().After(deadline) {
			t.Fatal("passing CI did not reset the attempts")
		}
	}
}

type toolTurn struct{ name, args string }

// scriptedModel answers each chat call with the next tool call (streamed).
type scriptedModel struct {
	mu    sync.Mutex
	turns []toolTurn
	n     int
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	turn := m.turns[min(m.n, len(m.turns)-1)]
	m.n++
	n := m.n
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	chunk(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0,
		"delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", n),
			"type": "function", "function": map[string]any{"name": turn.name, "arguments": turn.args}}}}, "finish_reason": nil}}})
	chunk(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
	chunk(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110,
		"prompt_tokens_details": map[string]any{"cached_tokens": 60}}})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

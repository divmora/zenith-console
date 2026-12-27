package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

// withRunner adds a task runner with a fake executor, running until the
// test ends.
func (e *env) withRunner(t *testing.T, script executortest.Script, configure ...func(*tasks.Runner)) *executortest.Fake {
	t.Helper()
	vars := map[string]string{"GH_TOKEN": "ghs_token", "GL_TOKEN": "glpat"}
	fake := &executortest.Fake{Default: script}
	r := &tasks.Runner{Store: e.st, Exec: fake, Lic: e.srv.License, Log: quiet, Getenv: func(k string) string { return vars[k] },
		Cfg: tasks.Config{Image: "zenith:test", TaskTimeout: time.Minute, Poll: 20 * time.Millisecond, HeartbeatEvery: 20 * time.Millisecond}}
	e.srv.Tasks = r
	e.srv.Getenv = func(k string) string { return vars[k] }
	for _, c := range configure {
		c(r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return fake
}

func (e *env) addRepo(t *testing.T) (store.Host, store.Repo) {
	t.Helper()
	var h store.Host
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]string{"platform": "github", "name": "GitHub", "base_url": "https://github.com", "token_env": "GH_TOKEN"}, &h); code != http.StatusCreated {
		t.Fatalf("create host: %d", code)
	}
	var r store.Repo
	if code := e.do(t, "POST", "/api/v1/repos", map[string]string{"host_id": h.ID, "path": "divmora/demo.git"}, &r); code != http.StatusCreated {
		t.Fatalf("create repo: %d", code)
	}
	if r.Path != "divmora/demo" || r.DefaultBranch != "main" {
		t.Errorf("repo = %+v", r)
	}
	return h, r
}

func TestHostsAndRepos(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{})
	e.signIn(t, "boss@example.com")
	h, r := e.addRepo(t)

	for _, bad := range []map[string]string{
		{"platform": "bitbucket", "name": "x", "base_url": "https://x.example.com", "token_env": "GH_TOKEN"},
		{"platform": "github", "name": "x", "base_url": "http://x.example.com", "token_env": "GH_TOKEN"},
		{"platform": "github", "name": "x", "base_url": "https://x.example.com", "token_env": "ZENITH_CONSOLE_SECRET"},
		{"platform": "github", "name": "x", "base_url": "https://x.example.com", "token_env": "UNSET_TOKEN"},
	} {
		if code := e.do(t, "POST", "/api/v1/hosts", bad, nil); code != http.StatusBadRequest {
			t.Errorf("host %v: %d", bad, code)
		}
	}
	// The free core allows one code host.
	var out map[string]string
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]string{"platform": "gitlab", "name": "GitLab", "base_url": "https://gitlab.com", "token_env": "GL_TOKEN"}, &out); code != http.StatusPaymentRequired || out["feature"] != "hosts" {
		t.Errorf("second host on the free core: %d %v", code, out)
	}
	for _, bad := range []map[string]string{{"host_id": h.ID, "path": "noslash"}, {"host_id": h.ID, "path": "a/../b"}, {"host_id": h.ID, "path": "a/b", "default_branch": "-x"}} {
		if code := e.do(t, "POST", "/api/v1/repos", bad, nil); code != http.StatusBadRequest {
			t.Errorf("repo %v: %d", bad, code)
		}
	}
	if code := e.do(t, "POST", "/api/v1/repos", map[string]string{"host_id": h.ID, "path": "divmora/demo"}, nil); code != http.StatusConflict {
		t.Errorf("duplicate repo: %d", code)
	}
	var hosts []map[string]any
	e.do(t, "GET", "/api/v1/hosts", nil, &hosts)
	if len(hosts) != 1 || hosts[0]["token_set"] != true {
		t.Errorf("hosts = %v", hosts)
	}
	if code := e.do(t, "DELETE", "/api/v1/hosts/"+h.ID, nil, nil); code != http.StatusConflict {
		t.Errorf("delete host with repos: %d", code)
	}
	var changed store.Repo
	if code := e.do(t, "PATCH", "/api/v1/repos/"+r.ID, map[string]any{"fix_ci": true}, &changed); code != http.StatusOK || !changed.FixCI || changed.Path != r.Path {
		t.Errorf("repository settings: %d %+v", code, changed)
	}
	if code := e.do(t, "PATCH", "/api/v1/repos/"+r.ID, map[string]any{}, &changed); code != http.StatusOK || !changed.FixCI {
		t.Errorf("a setting left out must stay: %d %+v", code, changed)
	}
	if code := e.do(t, "PATCH", "/api/v1/repos/"+r.ID, map[string]any{"path": "a/b"}, nil); code != http.StatusBadRequest {
		t.Errorf("only settings can change: %d", code)
	}
	if code := e.do(t, "DELETE", "/api/v1/repos/"+r.ID, nil, nil); code != http.StatusNoContent {
		t.Errorf("delete repo: %d", code)
	}
	if code := e.do(t, "DELETE", "/api/v1/hosts/"+h.ID, nil, nil); code != http.StatusNoContent {
		t.Errorf("delete host: %d", code)
	}
}

func TestMembersCannotManageRepos(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{})
	e.signIn(t, "dev@example.com")
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]string{"platform": "github"}, nil); code != http.StatusForbidden {
		t.Errorf("member creates host: %d", code)
	}
	if code := e.do(t, "GET", "/api/v1/repos", nil, nil); code != 200 {
		t.Errorf("member lists repos: %d", code)
	}
}

func resultLine(seq int) []byte {
	b, _ := json.Marshal(map[string]any{"v": 1, "seq": seq, "type": "task_finished", "result": map[string]any{
		"v": 1, "status": "done", "task": "t", "model": "m", "steps": 1, "usage": map[string]any{}, "limits": map[string]any{},
		"branch": "zenith/t", "base_sha": "1111111", "commit_sha": "2222222"}})
	return b
}

func TestTaskLifecycle(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{
		Lines: [][]byte{[]byte(`{"v":1,"seq":1,"type":"task_started"}`), []byte(`{"v":1,"seq":2,"type":"assistant_text","text":"Looking around"}`), resultLine(3)},
		Diff:  "diff --git a/a b/a\n+hello\n", Bundle: []byte("b"),
	})
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)

	for _, bad := range []map[string]string{
		{"repo_id": repo.ID},
		{"repo_id": repo.ID, "task": "x", "persona": "Not Valid"},
		{"repo_id": repo.ID, "task": "x", "model": "no-colon"},
		{"repo_id": repo.ID, "task": "x", "base_branch": "a..b"},
		{"repo_id": "missing", "task": "x"},
		{"repo_id": repo.ID, "task": strings.Repeat("x", maxTaskChars+1)},
	} {
		if code := e.do(t, "POST", "/api/v1/tasks", bad, nil); code != http.StatusBadRequest {
			t.Errorf("task %v: %d", bad, code)
		}
	}
	var tk store.Task
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]string{"repo_id": repo.ID, "task": "Add a greeting"}, &tk); code != http.StatusCreated {
		t.Fatalf("create task: %d", code)
	}
	if tk.Status != store.TaskQueued || tk.BaseBranch != "main" || tk.CreatedBy != "boss@example.com" {
		t.Errorf("new task = %+v", tk)
	}

	// The event stream replays everything and ends when the task does.
	req, _ := http.NewRequest("GET", e.app.URL+"/api/v1/tasks/"+tk.ID+"/events", nil)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	var ids, kinds []string
	sc := bufio.NewScanner(resp.Body)
	kind := "message"
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			ids = append(ids, strings.TrimPrefix(line, "id: "))
		case strings.HasPrefix(line, "event: "):
			kind = strings.TrimPrefix(line, "event: ")
		case line == "":
			kinds = append(kinds, kind)
			kind = "message"
		}
	}
	if strings.Join(ids, ",") != "1,2,3" || kinds[len(kinds)-1] != "end" || kinds[0] != "task" {
		t.Errorf("stream ids=%v kinds=%v", ids, kinds)
	}

	var got store.Task
	e.do(t, "GET", "/api/v1/tasks/"+tk.ID, nil, &got)
	if got.Status != store.TaskDone || !got.HasDiff || len(got.Result) == 0 {
		t.Errorf("task = %+v", got)
	}
	resp2, err := e.client.Get(e.app.URL + "/api/v1/tasks/" + tk.ID + "/diff")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != 200 || !strings.Contains(string(b), "+hello") || !strings.HasPrefix(resp2.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("diff: %d %q", resp2.StatusCode, b)
	}
	var list []store.Task
	e.do(t, "GET", "/api/v1/tasks?limit=10", nil, &list)
	if len(list) != 1 || list[0].Result != nil {
		t.Errorf("list = %+v", list)
	}
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/cancel", nil, nil); code != http.StatusConflict {
		t.Errorf("cancel finished task: %d", code)
	}
	// A replay after the last event sends only the end.
	resp3, err := e.client.Get(e.app.URL + "/api/v1/tasks/" + tk.ID + "/events?after=3")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if strings.Contains(string(b), "id: ") || !strings.Contains(string(b), "event: end") {
		t.Errorf("replay after 3: %q", b)
	}
}

func TestCancelPermissions(t *testing.T) {
	e := setup(t)
	started := make(chan struct{})
	e.withRunner(t, executortest.Script{Block: true, Started: started})
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)

	// A member's task: another member may not cancel it, an admin may.
	e.signIn(t, "dev@example.com")
	var tk store.Task
	e.do(t, "POST", "/api/v1/tasks", map[string]string{"repo_id": repo.ID, "task": "x"}, &tk)
	<-started
	e.signIn(t, "boss@example.com")
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/cancel", nil, nil); code != 200 {
		t.Errorf("admin cancels: %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := e.st.GetTask(context.Background(), tk.ID)
		if got.Status == store.TaskCancelled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task not cancelled: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOnlyAuthorOrAdminCancels(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	ctx := context.Background()
	tk, _ := e.st.CreateTask(ctx, store.Task{RepoPath: "a/b", BaseBranch: "main", Prompt: "x", CreatedBy: "someone@example.com"})
	e.signIn(t, "dev@example.com")
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/cancel", nil, nil); code != http.StatusForbidden {
		t.Errorf("member cancels another's task: %d", code)
	}
	mine, _ := e.st.CreateTask(ctx, store.Task{RepoPath: "a/b", BaseBranch: "main", Prompt: "x", CreatedBy: "dev@example.com"})
	var got store.Task
	if code := e.do(t, "POST", "/api/v1/tasks/"+mine.ID+"/cancel", nil, &got); code != 200 || got.Status != store.TaskCancelled {
		t.Errorf("author cancels queued task: %d %+v", code, got)
	}
}

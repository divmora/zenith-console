package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func (e *env) waitTask(t *testing.T, id string, ok func(store.Task) bool) store.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := e.st.GetTask(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if ok(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never reached the state: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func line(v map[string]any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func finishedWith(seq int, res map[string]any) []byte {
	base := map[string]any{"v": 1, "task": "t", "model": "m", "steps": 1, "usage": map[string]any{}, "limits": map[string]any{}}
	for k, v := range res {
		base[k] = v
	}
	return line(map[string]any{"v": 1, "seq": seq, "type": "task_finished", "result": base})
}

func TestPlanApprovalAPI(t *testing.T) {
	e := setup(t)
	calls := 0
	fake := e.withRunner(t, executortest.Script{})
	fake.Script = func(j executor.Job) executortest.Script {
		calls++
		if calls == 1 {
			return executortest.Script{ExitCode: 10, Lines: [][]byte{finishedWith(1, map[string]any{"status": "awaiting_approval", "plan": "1. Do it"})},
				Files: map[string][]byte{"checkpoint.json": []byte(`{"v":1,"base_sha":"abc1234","plan":"1. Do it"}`)}}
		}
		return executortest.Script{Lines: [][]byte{finishedWith(1, map[string]any{"status": "done", "branch": "zenith/t", "base_sha": "abc1234", "commit_sha": "def5678"})},
			Diff: "d", Bundle: []byte("b")}
	}
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)

	e.signIn(t, "dev@example.com")
	var tk store.Task
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x", "approve_plan": true}, &tk); code != http.StatusCreated || !tk.ApprovePlan {
		t.Fatalf("create: %d %+v", code, tk)
	}
	e.waitTask(t, tk.ID, func(x store.Task) bool { return x.Status == store.TaskAwaitingApproval })

	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/feedback", map[string]string{"feedback": "  "}, nil); code != http.StatusBadRequest {
		t.Errorf("empty feedback: %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/publish", nil, nil); code != http.StatusConflict {
		t.Errorf("publish a plan: %d", code)
	}

	// Another member may not decide on it.
	other, _ := e.st.CreateTask(context.Background(), store.Task{RepoPath: "a/b", BaseBranch: "main", Prompt: "x", CreatedBy: "someone@example.com"})
	if code := e.do(t, "POST", "/api/v1/tasks/"+other.ID+"/approve", nil, nil); code != http.StatusForbidden {
		t.Errorf("approve someone else's task: %d", code)
	}

	var got store.Task
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/approve", map[string]string{"note": "use v2"}, &got); code != 200 || got.Status != store.TaskQueued || got.ResumeAction != store.ResumeApprove {
		t.Fatalf("approve: %d %+v", code, got)
	}
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/approve", nil, nil); code != http.StatusConflict {
		t.Errorf("approve twice: %d", code)
	}
	e.waitTask(t, tk.ID, func(x store.Task) bool { return x.Status == store.TaskDone })
	if args := strings.Join(fake.CallsSeen()[1].Args, " "); !strings.Contains(args, "--approve --events") || !strings.Contains(args, "--note use v2") {
		t.Errorf("resume args = %q", args)
	}
}

func TestPublishAPI(t *testing.T) {
	e := setup(t)
	fake := e.withRunner(t, executortest.Script{})
	secrets := false
	fake.Script = func(j executor.Job) executortest.Script {
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{Lines: [][]byte{[]byte(`{"url":"https://github.com/divmora/demo/pull/3","number":3,"draft":false}`)}}
		}
		res := map[string]any{"status": "done", "branch": "zenith/t", "base_sha": "abc1234", "commit_sha": "def5678"}
		if secrets {
			res["secret_findings"] = []any{map[string]any{"path": "a.env", "line": 1, "rule": "aws"}}
		}
		return executortest.Script{Lines: [][]byte{finishedWith(1, res)}, Diff: "d", Bundle: []byte("b")}
	}
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)

	e.signIn(t, "dev@example.com")
	var tk store.Task
	e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x"}, &tk)
	e.waitTask(t, tk.ID, func(x store.Task) bool { return x.Status == store.TaskDone })
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/publish", map[string]any{"title": "two\nlines"}, nil); code != http.StatusBadRequest {
		t.Errorf("two-line title: %d", code)
	}
	var got store.Task
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/publish", map[string]any{"title": "Add x"}, &got); code != http.StatusAccepted || got.PublishState != store.PublishRunning {
		t.Fatalf("publish: %d %+v", code, got)
	}
	got = e.waitTask(t, tk.ID, func(x store.Task) bool { return x.PublishState == store.PublishDone })
	if got.PRURL != "https://github.com/divmora/demo/pull/3" || got.PublishedBy != "dev@example.com" {
		t.Errorf("published = %+v", got)
	}
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk.ID+"/publish", nil, nil); code != http.StatusConflict {
		t.Errorf("publish twice: %d", code)
	}

	// Lines that look like credentials need an explicit, privileged override.
	secrets = true
	var tk2 store.Task
	e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "y"}, &tk2)
	e.waitTask(t, tk2.ID, func(x store.Task) bool { return x.Status == store.TaskDone })
	var out map[string]string
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk2.ID+"/publish", nil, &out); code != http.StatusConflict || out["reason"] != "secrets" {
		t.Errorf("publish with secrets: %d %v", code, out)
	}
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk2.ID+"/publish", map[string]any{"allow_secrets": true}, nil); code != http.StatusForbidden {
		t.Errorf("member overrides secrets: %d", code)
	}
	e.signIn(t, "boss@example.com")
	if code := e.do(t, "POST", "/api/v1/tasks/"+tk2.ID+"/publish", map[string]any{"allow_secrets": true}, nil); code != http.StatusAccepted {
		t.Errorf("admin overrides secrets: %d", code)
	}
	e.waitTask(t, tk2.ID, func(x store.Task) bool { return x.PublishState == store.PublishDone })
	if args := strings.Join(fake.CallsSeen()[len(fake.CallsSeen())-1].Args, " "); !strings.Contains(args, "--allow-secrets") {
		t.Errorf("publish args = %q", args)
	}
}

func TestHostAPIURL(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{})
	e.signIn(t, "boss@example.com")
	for url, want := range map[string]int{"ftp://x": 400, "http://example.com/api": 400, "http://127.0.0.1:9000": 201} {
		code := e.do(t, "POST", "/api/v1/hosts", map[string]string{"platform": "gitlab", "name": "GL", "base_url": "https://gitlab.example.com", "api_url": url, "token_env": "GL_TOKEN"}, nil)
		if code != want {
			t.Errorf("api_url %q: %d, want %d", url, code, want)
		}
	}
}

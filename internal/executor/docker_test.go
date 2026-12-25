package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeModel is an OpenAI-compatible chat endpoint that scripts the agent:
// write a file, then finish. It streams, as zenith asks it to.
type fakeModel struct {
	mu    sync.Mutex
	calls int
	hang  chan struct{} // when set, every call waits for it (cancel tests)
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	f.calls++
	n := f.calls
	hang := f.hang
	f.mu.Unlock()
	if hang != nil {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
		return
	}
	name, args := "write_file", `{"path":"HELLO.md","content":"hello from zenith-console\n"}`
	if n > 1 {
		name, args = "finish", `{"summary":"Added HELLO.md.","success":true}`
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	chunk(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0,
		"delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", n),
			"type": "function", "function": map[string]any{"name": name, "arguments": args}}}}, "finish_reason": nil}}})
	chunk(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
	chunk(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110}})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

// TestDockerRunsZenith runs the real zenith image end to end: clone a
// public repository, run the agent against the fake model, read the diff
// and the bundle, remove everything. It needs Docker and network access:
// set ZENITH_CONSOLE_TEST_DOCKER=1 (and optionally ZENITH_CONSOLE_TEST_IMAGE).
func TestDockerRunsZenith(t *testing.T) {
	if os.Getenv("ZENITH_CONSOLE_TEST_DOCKER") == "" {
		t.Skip("set ZENITH_CONSOLE_TEST_DOCKER=1 to run against Docker")
	}
	image := os.Getenv("ZENITH_CONSOLE_TEST_IMAGE")
	if image == "" {
		image = "ghcr.io/divmora/zenith:0.4.2"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{}
	srv := &http.Server{Handler: model, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	d := &Docker{Network: "host", CPUs: "1", Memory: "1g", PIDs: 512}
	job := Job{
		ID:         fmt.Sprintf("it-%d", time.Now().UnixNano()),
		Image:      image,
		CloneURL:   "https://github.com/octocat/Hello-World.git",
		BaseBranch: "master",
	}
	args := []string{"run", "--events", "-", "--events-level", "full", "--result", "/tmp/zenith-result.json",
		"--timeout", "5m", "--task", "Add HELLO.md", "--model", "openai-compatible:fake"}
	env := map[string]string{"OPENAI_COMPATIBLE_BASE_URL": "http://" + ln.Addr().String() + "/v1", "OPENAI_COMPATIBLE_API_KEY": "fake-model-key-123"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	sb, err := d.Prepare(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	volume := sb.(*dockerSandbox).volume
	defer func() { _ = sb.Close(context.Background()) }()

	var lines [][]byte
	// Files and git in the sandbox, next to the repository.
	if err := sb.WriteFile(ctx, "note.txt", []byte("kept outside the repo")); err != nil {
		t.Fatal(err)
	}
	if b, err := sb.ReadFile(ctx, "note.txt", 100); err != nil || string(b) != "kept outside the repo" {
		t.Errorf("ReadFile = %q, %v", b, err)
	}
	if _, err := sb.ReadFile(ctx, "note.txt", 5); err == nil {
		t.Error("ReadFile over the limit must fail")
	}
	if out, err := sb.Git(ctx, "status", "--porcelain"); err != nil || out != "" {
		t.Errorf("git status = %q, %v (files outside the repo must not show)", out, err)
	}
	if _, err := sb.Git(ctx, "-c", "core.sshCommand=x", "status"); err == nil {
		t.Error("git -c must be refused")
	}
	code, logs, err := sb.Run(ctx, args, env, func(l []byte) { lines = append(lines, l) })
	if err != nil {
		t.Fatalf("run: %v\n%s", err, logs)
	}
	var res struct {
		Status    string `json:"status"`
		Branch    string `json:"branch"`
		BaseSHA   string `json:"base_sha"`
		CommitSHA string `json:"commit_sha"`
	}
	for _, l := range lines {
		var e struct {
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(l, &e) == nil && e.Type == "task_finished" {
			_ = json.Unmarshal(e.Result, &res)
		}
	}
	t.Logf("exit %d, %d events, result %+v", code, len(lines), res)
	if code != 0 || res.Status != "done" || res.CommitSHA == "" || res.Branch == "" {
		t.Fatalf("zenith did not finish: exit %d, result %+v\n%s", code, res, logs)
	}
	for _, l := range lines {
		if bytes.Contains(l, []byte("fake-model-key-123")) {
			t.Error("an event carries the model key")
		}
	}

	diff, truncated, err := sb.Diff(ctx, res.BaseSHA, res.CommitSHA, 1<<20)
	if err != nil || truncated || !strings.Contains(diff, "+hello from zenith-console") {
		t.Errorf("diff = %q, %v, %v", diff, truncated, err)
	}
	bundle, err := sb.Bundle(ctx, res.Branch, res.BaseSHA, 1<<20)
	if err != nil || !bytes.HasPrefix(bundle, []byte("# v")) {
		t.Errorf("bundle = %q…, %v", bundle[:min(len(bundle), 20)], err)
	}
	if _, err := sb.Bundle(ctx, res.Branch, res.BaseSHA, 10); err == nil {
		t.Error("a bundle over the limit must fail")
	}

	// The token-less clone left no credentials, and Close removes the volume.
	if err := sb.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("docker", "volume", "inspect", volume).CombinedOutput(); err == nil {
		t.Errorf("volume %s still exists: %s", volume, out)
	}
}

// TestDockerCancel checks that cancelling a running task removes its
// container promptly (ZENITH_CONSOLE_TEST_DOCKER=1).
func TestDockerCancel(t *testing.T) {
	if os.Getenv("ZENITH_CONSOLE_TEST_DOCKER") == "" {
		t.Skip("set ZENITH_CONSOLE_TEST_DOCKER=1 to run against Docker")
	}
	image := os.Getenv("ZENITH_CONSOLE_TEST_IMAGE")
	if image == "" {
		image = "ghcr.io/divmora/zenith:0.4.2"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hang := make(chan struct{})
	srv := &http.Server{Handler: &fakeModel{hang: hang}, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { close(hang); _ = srv.Close() })

	d := &Docker{Network: "host"}
	job := Job{ID: fmt.Sprintf("it-cancel-%d", time.Now().UnixNano()), Image: image, CloneURL: "https://github.com/octocat/Hello-World.git", BaseBranch: "master"}
	args := []string{"run", "--events", "-", "--result", "/tmp/r.json", "--task", "x", "--model", "openai-compatible:fake"}
	env := map[string]string{"OPENAI_COMPATIBLE_BASE_URL": "http://" + ln.Addr().String() + "/v1"}
	sb, err := d.Prepare(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Close(context.Background()) }()
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		_, _, err := sb.Run(ctx, args, env, func([]byte) {
			select {
			case started <- struct{}{}:
			default:
			}
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Minute):
		t.Fatal("zenith never started")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run should return the context error")
		}
	case <-time.After(time.Minute):
		t.Fatal("Run did not return after cancel")
	}
	name := sb.(*dockerSandbox).name
	if out, _ := exec.Command("docker", "ps", "-q", "--filter", "name=^"+name+"$").Output(); len(bytes.TrimSpace(out)) > 0 {
		t.Errorf("container %s still running", name)
	}
}

// TestCloneExtraEnv checks with a stand-in docker CLI that ExtraEnv reaches
// the clone container by name only, and that a proxy password in it is kept
// out of the clone's error.
func TestCloneExtraEnv(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := `#!/bin/sh
[ "$1" = run ] || exit 0
echo "$@" > '` + dir + `/args'
echo "$HTTPS_PROXY" > '` + dir + `/proxy'
echo "fatal: Invalid proxy URL '$HTTPS_PROXY'" >&2
exit 128
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	proxy := "http://user:proxy-password@proxy:3128"
	d := &Docker{Binary: bin, ExtraEnv: map[string]string{"HTTPS_PROXY": proxy}}
	_, err := d.Prepare(context.Background(), Job{ID: "x", Image: "zenith:test", CloneURL: "https://github.com/acme/demo.git", BaseBranch: "main"})
	if err == nil || !strings.Contains(err.Error(), "Invalid proxy URL") || strings.Contains(err.Error(), "proxy-password") {
		t.Errorf("Prepare = %v", err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(args), "-e HTTPS_PROXY ") || strings.Contains(string(args), "proxy-password") {
		t.Errorf("docker arguments = %q", args)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "proxy")); strings.TrimSpace(string(got)) != proxy {
		t.Errorf("HTTPS_PROXY = %q", got)
	}
}

func TestPrepareRejectsUnsafeBranch(t *testing.T) {
	d := &Docker{Binary: "/nonexistent/docker"}
	if _, err := d.Prepare(context.Background(), Job{ID: "x", BaseBranch: "--upload-pack=evil"}); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Errorf("Prepare = %v", err)
	}
}

func TestSafeName(t *testing.T) {
	for name, ok := range map[string]bool{"checkpoint.json": true, "task.bundle": true, "repo": false, "../x": false, ".hidden": false, "a/b": false, "": false} {
		if (SafeName(name) == nil) != ok {
			t.Errorf("SafeName(%q) ok = %v", name, !ok)
		}
	}
}

func TestLimitWriterAndTail(t *testing.T) {
	w := &limitWriter{n: 5}
	_, _ = w.Write([]byte("abc"))
	_, _ = w.Write([]byte("defg"))
	if w.buf.String() != "abcde" || !w.truncated {
		t.Errorf("limitWriter = %q %v", w.buf.String(), w.truncated)
	}
	f := &limitWriter{n: 2, failAt: true}
	if _, err := f.Write([]byte("abc")); err == nil {
		t.Error("failAt writer must fail")
	}
	tl := newTail(4)
	_, _ = tl.Write([]byte("hello world"))
	if tl.String() != "orld" {
		t.Errorf("tail = %q", tl.String())
	}
	if lastLine("a\n\nb\n  \n") != "b" || redact("token abcdefgh1234 here", "abcdefgh1234") != "token [redacted] here" {
		t.Error("lastLine / redact")
	}
}

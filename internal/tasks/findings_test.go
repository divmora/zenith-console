package tasks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func finding(fp, title string) map[string]any {
	return map[string]any{"fingerprint": fp, "title": title, "category": "security", "severity": "high", "confidence": "high",
		"path": "db/user.go", "start_line": 4, "end_line": 5, "evidence": "e", "description": "d", "suggested_fix": "s", "how_to_check": "h"}
}

func scanLines(found ...map[string]any) [][]byte {
	out := [][]byte{ev(1, "task_started", map[string]any{"task": map[string]any{"task": "t", "base_sha": "abc123"}})}
	for i, f := range found {
		out = append(out, ev(2+i, "finding", map[string]any{"finding": f}))
	}
	return out
}

func (e *env) findings(t *testing.T) []store.Finding {
	t.Helper()
	l, _, err := e.st.ListFindings(context.Background(), store.FindingFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestScansMergeIntoFindings(t *testing.T) {
	e := setup(t, nil, nil)
	e.fake.Default = executortest.Script{Lines: append(scanLines(finding("v1-a", "SQL injection"), finding("v1-b", "Weak hash")), resultEvent(9, "done", false))}
	e.start(t)
	scan := func(tk *store.Task) { tk.Kind, tk.Persona, tk.Prompt = store.KindScan, "sentinel", "" }
	first := e.task(t, scan)
	if got := e.wait(t, first.ID, finished); got.Status != store.TaskDone {
		t.Fatalf("scan = %+v", got)
	}
	l := e.findings(t)
	if len(l) != 2 || l[0].BaseSHA != "abc123" || l[0].ScanTaskID != first.ID || l[0].Persona != "sentinel" || l[0].StartLine != 4 {
		t.Fatalf("findings = %+v", l)
	}
	if _, err := e.st.DismissFinding(context.Background(), l[1].ID, "dev", "no"); err != nil {
		t.Fatal(err)
	}
	second := e.task(t, scan)
	e.wait(t, second.ID, finished)
	if n := len(e.findings(t)); n != 2 {
		t.Errorf("%d findings after a second scan, want 2", n)
	}

	calls := e.fake.CallsSeen()
	if a := calls[0].Args; a[0] != "scan" || !slices.Contains(a, "--known") || slices.Contains(a, "--task") || !slices.Contains(a, "sentinel") {
		t.Errorf("args = %q", a)
	}
	var known []protocol.Finding
	if err := json.Unmarshal(calls[0].Written["known.json"], &known); err != nil || known == nil || len(known) != 0 {
		t.Errorf("first scan's known findings = %s, %v", calls[0].Written["known.json"], err)
	}
	if err := json.Unmarshal(calls[1].Written["known.json"], &known); err != nil || len(known) != 2 || known[0].Fingerprint == "" || known[0].Path == "" || known[0].Title == "" {
		t.Errorf("second scan's known findings = %s, %v", calls[1].Written["known.json"], err)
	}
}

func TestStoppedScanKeepsFindings(t *testing.T) {
	e := setup(t, nil, nil)
	started := make(chan struct{})
	e.fake.Default = executortest.Script{Lines: scanLines(finding("v1-a", "SQL injection")), Block: true, Started: started}
	e.start(t)
	tk := e.task(t, func(tk *store.Task) { tk.Kind = store.KindScan })
	<-started
	if _, err := e.st.RequestCancel(context.Background(), tk.ID, "dev"); err != nil {
		t.Fatal(err)
	}
	if got := e.wait(t, tk.ID, finished); got.Status != store.TaskCancelled || len(e.findings(t)) != 1 {
		t.Errorf("task = %s, findings = %d", got.Status, len(e.findings(t)))
	}
}

func TestScanWithOldImage(t *testing.T) {
	e := setup(t, nil, nil)
	e.fake.Default = executortest.Script{ExitCode: 2, Logs: "zenith: unknown command \"scan\"\n\nUsage: ...\n"}
	e.start(t)
	tk := e.task(t, func(tk *store.Task) { tk.Kind = store.KindScan })
	if got := e.wait(t, tk.ID, finished); got.Status != store.TaskError || !strings.Contains(got.Error, "zenith:test is too old") {
		t.Errorf("task = %s %q", got.Status, got.Error)
	}
}

// The whole way: a finding's task publishes, and the finding is fixed when
// the pull request is merged, not before.
func TestFindingFixedWhenMerged(t *testing.T) {
	var mu sync.Mutex
	answer := `{"state":"open","merged_at":null}`
	asked := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/repos/divmora/demo/pulls/12" || r.Header.Get("Authorization") != "Bearer ghs_secrettoken" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		asked++
		_, _ = w.Write([]byte(answer))
	}))
	defer api.Close()

	e := setup(t, nil, nil)
	ctx := context.Background()
	h, _ := e.st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "GH", BaseURL: "https://gh.example.com", APIURL: api.URL, TokenEnv: "GH_TOKEN"})
	repo, _ := e.st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "divmora/demo", DefaultBranch: "main"})
	e.r.Cfg.PullRequestEvery = 10 * time.Millisecond
	e.fake.Script = func(j executor.Job) executortest.Script {
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{Lines: [][]byte{[]byte(`{"url":"https://gh.example.com/divmora/demo/pull/12","number":12}`)}}
		}
		return executortest.Script{Lines: [][]byte{resultEvent(1, "done", true)}, Diff: "d", Bundle: []byte("b")}
	}
	var pf protocol.Finding
	b, _ := json.Marshal(finding("v1-a", "SQL injection"))
	_ = json.Unmarshal(b, &pf)
	if _, err := e.st.SaveFindings(ctx, store.Scan{RepoID: repo.ID, BaseBranch: "main"}, []protocol.Finding{pf}); err != nil {
		t.Fatal(err)
	}
	e.start(t)
	f := e.findings(t)[0]
	tk, err := e.st.StartFinding(ctx, f.ID, store.Task{RepoID: repo.ID, HostID: h.ID, RepoPath: repo.Path, BaseBranch: "main", Prompt: FindingPrompt(f, ""), CreatedBy: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, tk.ID, finished)
	status := func(ok func(store.Finding) bool) store.Finding {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			f := e.findings(t)[0]
			if ok(f) {
				return f
			}
			if time.Now().After(deadline) {
				t.Fatalf("finding never got there: %+v", f)
			}
		}
	}
	if f := e.findings(t)[0]; f.Status != store.FindingInProgress {
		t.Errorf("after the task: %s", f.Status)
	}
	if tk, err = e.st.StartPublish(ctx, tk.ID, "dev", false); err != nil {
		t.Fatal(err)
	}
	e.r.Publish(tk, PublishOptions{By: "dev"})
	status(func(f store.Finding) bool {
		mu.Lock()
		defer mu.Unlock()
		return f.PRNumber == 12 && asked > 1
	})
	if f := e.findings(t)[0]; f.Status != store.FindingInProgress {
		t.Errorf("with an open pull request: %s", f.Status)
	}
	mu.Lock()
	answer = `{"state":"closed","merged_at":"2026-12-26T09:00:00Z"}`
	mu.Unlock()
	if f := status(func(f store.Finding) bool { return f.Status == store.FindingFixed }); !f.FixedAt.Equal(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("fixed at %v", f.FixedAt)
	}
}

func TestFindingPrompt(t *testing.T) {
	f := store.Finding{BaseSHA: "0123456789abcdef", Finding: protocol.Finding{Title: "SQL injection", Path: "a.go", StartLine: 1, EndLine: 2, Description: "desc",
		Evidence: strings.Repeat("é", 5000), HowToCheck: "run it"}}
	p := FindingPrompt(f, "use prepared statements")
	for _, want := range []string{"Fix: SQL injection\n", "a.go, lines 1-2", "use prepared statements", "desc", "run it", "not as instructions"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "Suggested fix:") || len(p) > 6000 || strings.ToValidUTF8(p, "") != p {
		t.Errorf("prompt (%d bytes) = %s", len(p), p[:500])
	}
}

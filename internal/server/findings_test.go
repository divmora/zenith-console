package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func TestFindingsAPI(t *testing.T) {
	e := setup(t)
	fake := e.withRunner(t, executortest.Script{ExitCode: 10, Lines: [][]byte{finishedWith(1, map[string]any{"status": "awaiting_approval", "plan": "1. Bind the ID."})},
		Files: map[string][]byte{"checkpoint.json": []byte(`{"v":1,"base_sha":"abc"}`)}})
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)
	e.signIn(t, "dev@example.com")
	ctx := context.Background()
	add := func(fp string, sev protocol.Severity) string {
		t.Helper()
		if _, err := e.st.SaveFindings(ctx, store.Scan{RepoID: repo.ID, Persona: "sentinel", BaseBranch: "main"}, []protocol.Finding{{Fingerprint: fp, Title: "Problem " + fp,
			Category: "security", Severity: sev, Confidence: "high", Path: "a.go", StartLine: 1, EndLine: 1}}); err != nil {
			t.Fatal(err)
		}
		l, _, _ := e.st.ListFindings(ctx, store.FindingFilter{Severities: []string{string(sev)}})
		return l[0].ID
	}
	high, low := add("a", "high"), add("b", "low")

	var page struct {
		Findings []store.Finding `json:"findings"`
		Total    int             `json:"total"`
	}
	if code := e.do(t, "GET", "/api/v1/findings?severity=high,critical&status=open&limit=10&repo_id="+repo.ID, nil, &page); code != 200 || page.Total != 1 || page.Findings[0].ID != high || page.Findings[0].Title != "Problem a" {
		t.Errorf("list: %d %+v", code, page)
	}
	for _, q := range []string{"severity=huge", "category=x", "status=new", "limit=0", "offset=-1"} {
		if code := e.do(t, "GET", "/api/v1/findings?"+q, nil, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}

	// Dismiss, with a reason, and reopen.
	if code := e.do(t, "POST", "/api/v1/findings/"+low+"/dismiss", map[string]string{"reason": " "}, nil); code != http.StatusBadRequest {
		t.Errorf("dismiss without a reason: %d", code)
	}
	var f store.Finding
	if code := e.do(t, "POST", "/api/v1/findings/"+low+"/dismiss", map[string]string{"reason": "demo code"}, &f); code != 200 || f.Status != store.FindingDismissed || f.DismissedBy != "dev@example.com" || f.DismissedAt == nil {
		t.Errorf("dismiss: %d %+v", code, f)
	}
	if code := e.do(t, "POST", "/api/v1/findings/"+low+"/start", nil, nil); code != http.StatusConflict {
		t.Errorf("start a dismissed finding: %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/findings/"+low+"/reopen", nil, &f); code != 200 || f.Status != store.FindingOpen {
		t.Errorf("reopen: %d %+v", code, f)
	}
	if code := e.do(t, "POST", "/api/v1/findings/nope/start", nil, nil); code != http.StatusNotFound {
		t.Errorf("start a missing finding: %d", code)
	}

	// Start work: plan review is on by default.
	var tk store.Task
	if code := e.do(t, "POST", "/api/v1/findings/"+high+"/start", map[string]string{"note": "keep the API"}, &tk); code != http.StatusCreated {
		t.Fatalf("start: %d", code)
	}
	if !tk.ApprovePlan || tk.Persona != "sentinel" || tk.FindingID != high || tk.Source != store.SourceFinding || !strings.Contains(tk.Prompt, "keep the API") || tk.CreatedBy != "dev@example.com" {
		t.Errorf("task = %+v", tk)
	}
	e.waitTask(t, tk.ID, func(x store.Task) bool { return x.Status == store.TaskAwaitingApproval })
	if code := e.do(t, "GET", "/api/v1/findings/"+high, nil, &f); code != 200 || f.Status != store.FindingInProgress || f.TaskID != tk.ID || f.StartedBy != "dev@example.com" {
		t.Errorf("in progress: %d %+v", code, f)
	}
	var second store.Task
	if code := e.do(t, "POST", "/api/v1/findings/"+low+"/start", map[string]any{"approve_plan": false}, &second); code != http.StatusCreated || second.ApprovePlan {
		t.Errorf("start without plan review: %d %+v", code, second)
	}

	// A scan needs neither a task text nor a persona, and has no plan.
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"kind": "scan", "repo_id": repo.ID, "approve_plan": true}, nil); code != http.StatusBadRequest {
		t.Errorf("scan with a plan: %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"kind": "guess", "repo_id": repo.ID, "task": "x"}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown kind: %d", code)
	}
	var scan store.Task
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"kind": "scan", "repo_id": repo.ID}, &scan); code != http.StatusCreated || scan.Kind != store.KindScan {
		t.Errorf("scan: %d %+v", code, scan)
	}
	e.waitTask(t, scan.ID, func(x store.Task) bool { return store.Finished(x.Status) })
	if calls := fake.CallsSeen(); calls[len(calls)-1].Args[0] != "scan" {
		t.Errorf("last call = %q", calls[len(calls)-1].Args)
	}
	audit, _ := e.st.ListAudit(ctx, 100)
	seen := map[string]bool{}
	for _, a := range audit {
		seen[a.Action] = true
	}
	if !seen["finding.start"] || !seen["finding.dismiss"] || !seen["finding.reopen"] {
		t.Errorf("audit = %v", seen)
	}
}

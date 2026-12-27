package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

func TestParseCommand(t *testing.T) {
	for in, want := range map[string]struct {
		text    string
		plan    bool
		persona string
		ok      bool
	}{
		"/zenith fix the flaky test":             {"fix the flaky test", false, "", true},
		"/zenith plan add caching\nwith a TTL":   {"add caching\nwith a TTL", true, "", true},
		"/zenith sentinel":                       {"", false, "sentinel", true},
		"/zenith plan probe cover the parser":    {"cover the parser", true, "probe", true},
		"  /zenith\n  please look at this":       {"please look at this", false, "", true},
		"/zenithx do it":                         {"", false, "", false},
		"hello /zenith do it":                    {"", false, "", false},
		"/zenith planning the migration is hard": {"planning the migration is hard", false, "", true},
	} {
		text, plan, persona, ok := parseCommand(in)
		if text != want.text || plan != want.plan || persona != want.persona || ok != want.ok {
			t.Errorf("parseCommand(%q) = %q %v %q %v", in, text, plan, persona, ok)
		}
	}
}

// fakeHostAPI records issue comments and answers GitLab membership checks.
type fakeHostAPI struct {
	mu       sync.Mutex
	comments []string
	paths    []string
	access   int
}

func (f *fakeHostAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(r.URL.Path, "/members/all/") {
		_, _ = w.Write([]byte(`{"access_level":` + itoa(f.access) + `}`))
		return
	}
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.comments = append(f.comments, in["body"])
	f.paths = append(f.paths, r.URL.EscapedPath())
	w.WriteHeader(http.StatusCreated)
}

func (f *fakeHostAPI) seen() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.comments...), append([]string(nil), f.paths...)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

type hookEnv struct {
	*env
	api  *fakeHostAPI
	host store.Host
	fake *executortest.Fake
}

func setupHooks(t *testing.T, platform string) *hookEnv {
	t.Helper()
	e := setup(t)
	vars := map[string]string{"GH_TOKEN": "ghs_token", "GL_TOKEN": "glpat", "HOOK_SECRET": "a-webhook-secret-123"}
	getenv := func(k string) string { return vars[k] }
	fake := e.withRunner(t, executortest.Script{Lines: [][]byte{finishedWith(1, map[string]any{"status": "done", "summary": "Fixed it, thanks @octocat.",
		"branch": "zenith/fix", "base_sha": "abc1234", "commit_sha": "def5678", "verified": true})}, Diff: "d", Bundle: []byte("b")},
		func(r *tasks.Runner) { r.PublicURL, r.Getenv = "https://zenith.example.com", getenv })
	api := &fakeHostAPI{access: 30}
	apiSrv := httptest.NewServer(api)
	t.Cleanup(apiSrv.Close)
	e.srv.PublicURL = "https://zenith.example.com"
	e.srv.Getenv = getenv
	tokenEnv := map[string]string{"github": "GH_TOKEN", "gitlab": "GL_TOKEN"}[platform]
	h, _ := e.st.CreateHost(context.Background(), store.Host{Platform: platform, Name: platform, BaseURL: "https://" + platform + ".example.com",
		APIURL: apiSrv.URL, TokenEnv: tokenEnv, WebhookSecretEnv: "HOOK_SECRET"})
	path := map[string]string{"github": "acme/demo", "gitlab": "group/demo"}[platform]
	_, _ = e.st.CreateRepo(context.Background(), store.Repo{HostID: h.ID, Path: path, DefaultBranch: "main"})
	return &hookEnv{env: e, api: api, host: h, fake: fake}
}

func (h *hookEnv) post(t *testing.T, headers map[string]string, payload any) (int, map[string]string) {
	t.Helper()
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", h.app.URL+"/webhooks/"+h.host.ID, bytes.NewReader(body))
	for k, v := range headers {
		if v == "SIGN" {
			m := hmac.New(sha256.New, []byte("a-webhook-secret-123"))
			m.Write(body)
			v = "sha256=" + hex.EncodeToString(m.Sum(nil))
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]string
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

func ghIssue(number int, pr bool) map[string]any {
	i := map[string]any{"number": number, "title": "Crash on empty cart", "body": "Steps: open the cart.", "html_url": "https://github.com/acme/demo/issues/7"}
	if pr {
		i["pull_request"] = map[string]any{"url": "x"}
	}
	return i
}

func TestGitHubLabelStartsTaskAndReports(t *testing.T) {
	h := setupHooks(t, "github")
	payload := map[string]any{"action": "labeled", "label": map[string]any{"name": "Zenith"}, "issue": ghIssue(7, false),
		"repository": map[string]any{"full_name": "acme/demo"}, "sender": map[string]any{"login": "octocat", "type": "User"}}

	if code, _ := h.post(t, map[string]string{"X-GitHub-Event": "issues", "X-Hub-Signature-256": "sha256=00"}, payload); code != http.StatusUnauthorized {
		t.Errorf("bad signature: %d", code)
	}
	code, out := h.post(t, map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "d-1", "X-Hub-Signature-256": "SIGN"}, payload)
	if code != http.StatusAccepted || out["task"] == "" {
		t.Fatalf("label: %d %v", code, out)
	}
	if code, out := h.post(t, map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "d-1", "X-Hub-Signature-256": "SIGN"}, payload); code != 200 || out["status"] != "already handled" {
		t.Errorf("redelivery: %d %v", code, out)
	}
	tk := h.waitTask(t, out["task"], func(x store.Task) bool { return x.Status == store.TaskDone })
	if tk.Source != store.SourceIssue || tk.IssueNumber != 7 || tk.CreatedBy != "github:octocat" || !strings.HasPrefix(tk.Prompt, "Resolve Issue #7: Crash on empty cart") {
		t.Errorf("task = %+v", tk)
	}
	// Two comments: started, finished; mentions in the agent's summary are neutralised.
	deadline := time.Now().Add(5 * time.Second)
	var comments, paths []string
	for time.Now().Before(deadline) {
		if comments, paths = h.api.seen(); len(comments) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(comments) != 2 || paths[0] != "/repos/acme/demo/issues/7/comments" {
		t.Fatalf("comments = %q at %q", comments, paths)
	}
	if !strings.Contains(comments[0], "https://zenith.example.com/tasks/"+tk.ID) || !strings.Contains(comments[1], "zenith/fix") ||
		!strings.Contains(comments[1], "checks passed") || strings.Contains(comments[1], "@octocat") {
		t.Errorf("comments = %q", comments)
	}
}

func TestGitHubCommentRules(t *testing.T) {
	h := setupHooks(t, "github")
	comment := func(body, assoc, userType string, pr bool) map[string]any {
		return map[string]any{"action": "created", "issue": ghIssue(8, pr), "repository": map[string]any{"full_name": "acme/demo"},
			"comment": map[string]any{"body": body, "author_association": assoc, "user": map[string]any{"login": "dev", "type": userType}}}
	}
	hdr := map[string]string{"X-GitHub-Event": "issue_comment", "X-Hub-Signature-256": "SIGN"}
	for name, p := range map[string]map[string]any{
		"not a command": comment("looks good", "MEMBER", "User", false),
		"outsider":      comment("/zenith fix it", "NONE", "User", false),
		"contributor":   comment("/zenith fix it", "CONTRIBUTOR", "User", false),
		"bot":           comment("/zenith fix it", "MEMBER", "Bot", false),
		"pull request":  comment("/zenith fix it", "MEMBER", "User", true),
	} {
		if code, out := h.post(t, hdr, p); code != 200 || !strings.HasPrefix(out["status"], "ignored") {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	other := comment("/zenith fix it", "MEMBER", "User", false)
	other["repository"] = map[string]any{"full_name": "acme/other"}
	if code, out := h.post(t, hdr, other); code != 200 || !strings.Contains(out["status"], "not allowed") {
		t.Errorf("repo not allowed: %d %v", code, out)
	}
	code, out := h.post(t, hdr, comment("/zenith plan sentinel check the webhook handlers", "COLLABORATOR", "User", false))
	if code != http.StatusAccepted {
		t.Fatalf("command: %d %v", code, out)
	}
	tk, _ := h.st.GetTask(context.Background(), out["task"])
	if !tk.ApprovePlan || tk.Persona != "sentinel" || !strings.HasPrefix(tk.Prompt, "check the webhook handlers\n\nThis was asked in a comment on Issue #8") {
		t.Errorf("task = %+v", tk)
	}
}

func TestGitLabHooks(t *testing.T) {
	h := setupHooks(t, "gitlab")
	project := map[string]any{"id": 42, "path_with_namespace": "group/demo"}
	issue := map[string]any{"iid": 3, "title": "Slow search", "description": "It takes 4s.", "url": "https://gitlab.example.com/group/demo/-/issues/3"}
	note := map[string]any{"object_kind": "note", "user": map[string]any{"id": 9, "username": "dev"}, "project": project, "issue": issue,
		"object_attributes": map[string]any{"note": "/zenith speed up search", "noteable_type": "Issue"}}
	if code, _ := h.post(t, map[string]string{"X-Gitlab-Event": "Note Hook", "X-Gitlab-Token": "wrong"}, note); code != http.StatusUnauthorized {
		t.Errorf("bad token: %d", code)
	}
	hdr := map[string]string{"X-Gitlab-Event": "Note Hook", "X-Gitlab-Token": "a-webhook-secret-123"}
	h.api.mu.Lock()
	h.api.access = 20 // reporter
	h.api.mu.Unlock()
	if code, out := h.post(t, hdr, note); code != 200 || !strings.Contains(out["status"], "developer") {
		t.Errorf("reporter comment: %d %v", code, out)
	}
	h.api.mu.Lock()
	h.api.access = 30
	h.api.mu.Unlock()
	code, out := h.post(t, hdr, note)
	if code != http.StatusAccepted {
		t.Fatalf("developer comment: %d %v", code, out)
	}
	tk, _ := h.st.GetTask(context.Background(), out["task"])
	if tk.CreatedBy != "gitlab:dev" || tk.IssueNumber != 3 || tk.ProjectID != "42" {
		t.Errorf("task = %+v", tk)
	}

	label := func(prev, cur []string, action string) map[string]any {
		ls := func(names []string) []any {
			out := []any{}
			for _, n := range names {
				out = append(out, map[string]any{"title": n})
			}
			return out
		}
		return map[string]any{"object_kind": "issue", "user": map[string]any{"id": 9, "username": "lead"}, "project": project,
			"object_attributes": map[string]any{"iid": 4, "title": "Add CSV export", "description": "", "url": "u", "action": action},
			"changes":           map[string]any{"labels": map[string]any{"previous": ls(prev), "current": ls(cur)}}}
	}
	ihdr := map[string]string{"X-Gitlab-Event": "Issue Hook", "X-Gitlab-Token": "a-webhook-secret-123"}
	if code, out := h.post(t, ihdr, label([]string{"zenith"}, []string{"zenith", "bug"}, "update")); code != 200 || out["status"] != "ignored" {
		t.Errorf("label already there: %d %v", code, out)
	}
	if code, out := h.post(t, ihdr, label([]string{"bug"}, []string{"bug", "zenith"}, "update")); code != http.StatusAccepted {
		t.Errorf("label added: %d %v", code, out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, paths := h.api.seen(); len(paths) > 0 {
			if paths[0] != "/projects/42/issues/3/notes" {
				t.Errorf("GitLab note path = %s", paths[0])
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("no GitLab note was posted")
}

func TestWebhookNeedsSecret(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{})
	h, _ := e.st.CreateHost(context.Background(), store.Host{Platform: "github", Name: "gh", BaseURL: "https://github.com", TokenEnv: "GH_TOKEN"})
	resp, err := http.Post(e.app.URL+"/webhooks/"+h.ID, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("host without a webhook: %d", resp.StatusCode)
	}
}

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

type created struct {
	tokenView
	Token string `json:"token"`
}

func (e *env) newToken(t *testing.T, body map[string]any) created {
	t.Helper()
	if body["expires_in_days"] == nil {
		body["expires_in_days"] = 30
	}
	var c created
	if code := e.do(t, "POST", "/api/v1/tokens", body, &c); code != http.StatusCreated || !strings.HasPrefix(c.Token, "zct_") {
		t.Fatalf("create token %v: %d %+v", body, code, c)
	}
	return c
}

// call is a request as curl would send it: a token, no cookie, no CSRF token.
func (e *env) call(t *testing.T, token, method, path string, body, out any) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.app.URL+path, r)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (e *env) secondRepo(t *testing.T, h store.Host) store.Repo {
	t.Helper()
	r, err := e.st.CreateRepo(context.Background(), store.Repo{HostID: h.ID, Path: "divmora/other", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTokenCreatesTaskAndReadsResult(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{Lines: [][]byte{[]byte(`{"v":1,"seq":1,"type":"task_started"}`), resultLine(2)}, Diff: "diff --git a/a b/a\n+hello\n", Bundle: []byte("b")})
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)
	tok := e.newToken(t, map[string]any{"name": "nightly", "scopes": []string{"read", "tasks:create"}})

	var tk store.Task
	if code := e.call(t, tok.Token, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "Do it"}, &tk); code != http.StatusCreated || tk.CreatedBy != "boss@example.com" {
		t.Fatalf("create task: %d %+v", code, tk)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !store.Finished(tk.Status) {
		if time.Now().After(deadline) {
			t.Fatalf("not finished: %+v", tk)
		}
		time.Sleep(20 * time.Millisecond)
		if code := e.call(t, tok.Token, "GET", "/api/v1/tasks/"+tk.ID, nil, &tk); code != 200 {
			t.Fatalf("read task: %d", code)
		}
	}
	if tk.Status != store.TaskDone || len(tk.Result) == 0 {
		t.Errorf("task = %+v", tk)
	}
	if code := e.call(t, tok.Token, "GET", "/api/v1/tasks/"+tk.ID+"/diff", nil, nil); code != 200 {
		t.Errorf("diff: %d", code)
	}

	l, _ := e.st.ListAudit(context.Background(), 1)
	if l[0].Action != "task.create" || l[0].Actor != "boss@example.com" || l[0].Details["api_token"] != "nightly" {
		t.Errorf("audit = %+v", l[0])
	}
	var list []tokenView
	e.do(t, "GET", "/api/v1/tokens", nil, &list)
	if len(list) != 1 || list[0].LastUsedAt == nil || !list[0].Mine {
		t.Errorf("tokens = %+v", list)
	}
}

func TestTokenScopes(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepoDirect(t)
	tk, err := e.st.CreateTask(context.Background(), store.Task{RepoID: repo.ID, RepoPath: repo.Path, BaseBranch: "main", CreatedBy: "boss@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	// Every route a token may use, with the one scope that opens it. With it
	// the answer may be an error about the task's state, but not 401 or 403.
	routes := map[string]string{
		"GET /api/v1/me": "read", "GET /api/v1/repos": "read", "GET /api/v1/models": "read", "GET /api/v1/tasks": "read",
		"GET /api/v1/tasks/" + tk.ID: "read", "GET /api/v1/tasks/" + tk.ID + "/diff": "read",
		"GET /api/v1/findings": "read", "GET /api/v1/findings/x": "read", "POST /api/v1/findings/x/start": "tasks:create",
		"POST /api/v1/tasks": "tasks:create", "POST /api/v1/tasks/" + tk.ID + "/approve": "tasks:approve",
		"POST /api/v1/tasks/" + tk.ID + "/feedback": "tasks:approve", "POST /api/v1/tasks/" + tk.ID + "/publish": "tasks:publish",
		"POST /api/v1/tasks/" + tk.ID + "/cancel": "tasks:create",
	}
	for _, scope := range store.Scopes {
		tok := e.newToken(t, map[string]any{"name": "t", "scopes": []string{scope}})
		for route, need := range routes {
			method, path, _ := strings.Cut(route, " ")
			code := e.call(t, tok.Token, method, path, nil, nil)
			if refused := code == http.StatusForbidden || code == http.StatusUnauthorized; refused != (need != scope) {
				t.Errorf("%s with %s: %d", route, scope, code)
			}
		}
	}
	// Settings, and the tokens themselves, stay out of reach even for an
	// admin's token with every scope.
	all := e.newToken(t, map[string]any{"name": "all", "scopes": store.Scopes})
	for _, route := range []string{
		"GET /api/v1/tokens", "POST /api/v1/tokens", "DELETE /api/v1/tokens/" + all.ID, "GET /api/v1/hosts", "POST /api/v1/hosts", "POST /api/v1/repos",
		"PATCH /api/v1/repos/" + repo.ID, "DELETE /api/v1/repos/" + repo.ID, "PUT /api/v1/license", "GET /api/v1/audit", "PUT /api/v1/models",
		"GET /api/v1/repos/" + repo.ID + "/environment", "PUT /api/v1/repos/" + repo.ID + "/environment", "GET /api/v1/usage", "GET /api/v1/metrics",
		"GET /api/v1/schedules", "POST /api/v1/schedules", "POST /api/v1/findings/x/dismiss",
	} {
		method, path, _ := strings.Cut(route, " ")
		if code := e.call(t, all.Token, method, path, nil, nil); code != http.StatusForbidden {
			t.Errorf("%s with a token: %d", route, code)
		}
	}
	if code := e.call(t, all.Token, "GET", "/metrics", nil, nil); code == 200 {
		t.Error("an API token opened /metrics")
	}
}

// addRepoDirect adds a repository without a runner's environment.
func (e *env) addRepoDirect(t *testing.T) (store.Host, store.Repo) {
	t.Helper()
	ctx := context.Background()
	h, err := e.st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", TokenEnv: "GH_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "divmora/demo", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	return h, r
}

func TestTokenRepositories(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	h, repo := e.addRepoDirect(t)
	other := e.secondRepo(t, h)
	ctx := context.Background()
	ids := map[string]string{}
	for _, r := range []store.Repo{repo, other} {
		tk, err := e.st.CreateTask(ctx, store.Task{RepoID: r.ID, RepoPath: r.Path, BaseBranch: "main", CreatedBy: "boss@example.com"})
		if err != nil {
			t.Fatal(err)
		}
		ids[r.ID] = tk.ID
	}
	tok := e.newToken(t, map[string]any{"name": "one", "scopes": store.Scopes, "repo_ids": []string{repo.ID}}).Token

	var repos []store.Repo
	e.call(t, tok, "GET", "/api/v1/repos", nil, &repos)
	var list []store.Task
	e.call(t, tok, "GET", "/api/v1/tasks", nil, &list)
	if len(repos) != 1 || repos[0].ID != repo.ID || len(list) != 1 || list[0].RepoID != repo.ID {
		t.Errorf("repos = %+v, tasks = %+v", repos, list)
	}
	if code := e.call(t, tok, "GET", "/api/v1/tasks/"+ids[repo.ID], nil, nil); code != 200 {
		t.Errorf("task of its repository: %d", code)
	}
	for _, p := range []string{"GET ", "GET /diff", "GET /events", "POST /cancel", "POST /approve", "POST /publish"} {
		method, sub, _ := strings.Cut(p, " ")
		if code := e.call(t, tok, method, "/api/v1/tasks/"+ids[other.ID]+sub, nil, nil); code != http.StatusNotFound {
			t.Errorf("%s on a task of another repository: %d", p, code)
		}
	}
	if code := e.call(t, tok, "POST", "/api/v1/tasks", map[string]any{"repo_id": other.ID, "task": "x"}, nil); code != http.StatusBadRequest {
		t.Errorf("create in another repository: %d", code)
	}

	// Removing the repository must not turn the limit into "all".
	if err := e.st.DeleteRepo(ctx, repo.ID); err != nil {
		t.Fatal(err)
	}
	e.call(t, tok, "GET", "/api/v1/repos", nil, &repos)
	e.call(t, tok, "GET", "/api/v1/tasks", nil, &list)
	if len(repos) != 0 || len(list) != 0 {
		t.Errorf("after the repository was removed: %+v %+v", repos, list)
	}
	if code := e.call(t, tok, "GET", "/api/v1/tasks/"+ids[repo.ID], nil, nil); code != http.StatusNotFound {
		t.Errorf("task of a removed repository: %d", code)
	}
}

func TestTokenRole(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepoDirect(t)
	bosses, err := e.st.CreateTask(context.Background(), store.Task{RepoID: repo.ID, RepoPath: repo.Path, BaseBranch: "main", CreatedBy: "boss@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	service := e.newToken(t, map[string]any{"name": "ci", "service": true, "scopes": store.Scopes}).Token
	e.signIn(t, "dev@example.com")
	member := e.newToken(t, map[string]any{"name": "mine", "scopes": store.Scopes})
	if code := e.do(t, "POST", "/api/v1/tokens", map[string]any{"name": "x", "service": true, "scopes": []string{"read"}, "expires_in_days": 1}, nil); code != http.StatusForbidden {
		t.Errorf("a member made a service token: %d", code)
	}
	for who, tok := range map[string]string{"member": member.Token, "service": service} {
		for _, action := range []string{"cancel", "approve", "publish"} {
			if code := e.call(t, tok, "POST", "/api/v1/tasks/"+bosses.ID+"/"+action, nil, nil); code != http.StatusForbidden {
				t.Errorf("%s token: %s someone else's task: %d", who, action, code)
			}
		}
	}
	var tk store.Task
	e.call(t, service, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x"}, &tk)
	if tk.CreatedBy != "service:ci" {
		t.Errorf("service task = %+v", tk)
	}
	if code := e.call(t, service, "POST", "/api/v1/tasks/"+tk.ID+"/cancel", nil, nil); code != 200 {
		t.Errorf("a service token cancels its own task: %d", code)
	}

	// Members see and revoke only their own tokens; admins all.
	var list []tokenView
	e.do(t, "GET", "/api/v1/tokens", nil, &list)
	if len(list) != 1 || list[0].ID != member.ID {
		t.Errorf("member sees %+v", list)
	}
	e.signIn(t, "boss@example.com")
	e.do(t, "GET", "/api/v1/tokens", nil, &list)
	if len(list) != 2 {
		t.Errorf("admin sees %+v", list)
	}
	if code := e.do(t, "DELETE", "/api/v1/tokens/"+member.ID, nil, nil); code != http.StatusNoContent {
		t.Errorf("admin revokes: %d", code)
	}
	if code := e.call(t, member.Token, "GET", "/api/v1/me", nil, nil); code != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", code)
	}
}

func TestTokenOfAdminCannotPublishSecrets(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{})
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)
	tk, err := e.st.CreateTask(context.Background(), store.Task{RepoID: repo.ID, RepoPath: repo.Path, BaseBranch: "main", CreatedBy: "boss@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	tok := e.newToken(t, map[string]any{"name": "p", "scopes": []string{"tasks:publish"}}).Token
	if code := e.call(t, tok, "POST", "/api/v1/tasks/"+tk.ID+"/publish", map[string]any{"allow_secrets": true}, nil); code != http.StatusForbidden {
		t.Errorf("allow_secrets with a token: %d", code)
	}
}

func TestTokenEndsOpenStream(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepoDirect(t)
	tk, _ := e.st.CreateTask(context.Background(), store.Task{RepoID: repo.ID, RepoPath: repo.Path, BaseBranch: "main"})
	tok := e.newToken(t, map[string]any{"name": "s", "scopes": []string{"read"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.app.URL+"/api/v1/tasks/"+tk.ID+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	rd := bufio.NewReader(resp.Body)
	if _, err := rd.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	e.do(t, "DELETE", "/api/v1/tokens/"+tok.ID, nil, nil)
	if _, err := io.Copy(io.Discard, rd); err != nil {
		t.Errorf("the stream of a revoked token went on: %v", err)
	}
}

func TestTokenInput(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	for name, change := range map[string]map[string]any{
		"no name": {"name": ""}, "email as name": {"name": "boss@example.com"}, "no scopes": {"scopes": []string{}}, "unknown scope": {"scopes": []string{"admin"}},
		"no expiry": {"expires_in_days": 0}, "too long": {"expires_in_days": 366}, "unknown repo": {"repo_ids": []string{"nope"}}, "empty repos": {"repo_ids": []string{}},
	} {
		body := map[string]any{"name": "ok", "scopes": []string{"read"}, "expires_in_days": 1}
		for k, v := range change {
			body[k] = v
		}
		if code := e.do(t, "POST", "/api/v1/tokens", body, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
}

func TestTokenExpiresAndFollowsItsOwner(t *testing.T) {
	e := setup(t)
	lic, _ := licensetest.Plan(t, "enterprise")
	cfg := &config.Config{PublicURL: e.app.URL, Secret: []byte(strings.Repeat("k", 32)), SessionTTL: time.Hour, OIDC: config.OIDC{
		Issuer: e.idp.URL(), ClientID: "zc", GroupsClaim: "groups", RequireEmailVerified: true, AdminGroups: []string{"ops"}, MemberGroups: []string{"eng"}}}
	a, err := auth.New(context.Background(), cfg, e.st, lic, quiet)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.Auth, e.srv.License = a, lic
	e.app.Config.Handler = e.srv.Handler()
	signIn := func(groups ...any) int {
		e.idp.As(map[string]any{"sub": "s1", "email": "x@example.com", "email_verified": true, "groups": groups})
		resp, err := e.client.Get(e.app.URL + "/auth/login")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		var me meView
		code := e.do(t, "GET", "/api/v1/me", nil, &me)
		e.csrf = me.CSRF
		return code
	}
	if code := signIn("ops"); code != 200 {
		t.Fatalf("sign-in: %d", code)
	}
	tok := e.newToken(t, map[string]any{"name": "x", "scopes": []string{"read"}, "expires_in_days": 1}).Token
	role := func() (int, string) {
		var me meView
		code := e.call(t, tok, "GET", "/api/v1/me", nil, &me)
		return code, me.Role
	}
	if code, r := role(); code != 200 || r != auth.RoleAdmin {
		t.Errorf("admin's token: %d %s", code, r)
	}
	signIn("eng")
	if code, r := role(); code != 200 || r != auth.RoleMember {
		t.Errorf("after the owner became a member: %d %s", code, r)
	}
	// The licence with the group rules ends, then comes back.
	_ = lic.Install("", "")
	if code, _ := role(); code != http.StatusUnauthorized {
		t.Errorf("without the licence: %d", code)
	}
	lic, _ = licensetest.Plan(t, "enterprise")
	if a, err = auth.New(context.Background(), cfg, e.st, lic, quiet); err != nil {
		t.Fatal(err)
	}
	e.srv.Auth, e.srv.License = a, lic
	e.app.Config.Handler = e.srv.Handler()
	if code, _ := role(); code != 200 {
		t.Errorf("with the licence again: %d", code)
	}
	// A refused sign-in counts too.
	signIn("nobody")
	if code, _ := role(); code != http.StatusUnauthorized {
		t.Errorf("after the owner lost access: %d", code)
	}
	signIn("eng")
	if code, _ := role(); code != 200 {
		t.Errorf("after the owner is back: %d", code)
	}
	e.st.SetClock(func() time.Time { return time.Now().Add(25 * time.Hour) })
	if code, _ := role(); code != http.StatusUnauthorized {
		t.Errorf("expired token: %d", code)
	}
}

func TestOnlyOwnBearerTokensCount(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	for header, want := range map[string]int{"Bearer eyJhbGciOi.from.a-proxy": 200, "Basic eDp5": 200, "Bearer zct_wrong": 401} {
		req, _ := http.NewRequest("GET", e.app.URL+"/api/v1/me", nil)
		req.Header.Set("Authorization", header)
		resp, err := e.client.Do(req) // with the session cookie
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", header, resp.StatusCode, want)
		}
	}
}

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/store"
)

// reviewAPI is a code host with one pull request: it answers GETs from a map
// (by path) and records the rest.
type reviewAPI struct {
	mu      sync.Mutex
	answers map[string]string
	posted  []string
}

func (f *reviewAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != "GET" {
		b, _ := io.ReadAll(r.Body)
		f.posted = append(f.posted, r.URL.Path+" "+string(b))
		w.WriteHeader(http.StatusCreated)
		return
	}
	if a, ok := f.answers[r.URL.Path]; ok {
		_, _ = io.WriteString(w, a)
		return
	}
	http.NotFound(w, r)
}

func (f *reviewAPI) set(path, answer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[path] = answer
}

type reviewEnv struct {
	*hookEnv
	api  *reviewAPI
	repo store.Repo
}

// setupReviews has pull request 12, opened by the console, on a host of
// platform. Tasks stay queued.
func setupReviews(t *testing.T, platform string) *reviewEnv {
	t.Helper()
	h := setupHooks(t, platform)
	api := &reviewAPI{answers: map[string]string{}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	h.srv.ReviewWait = time.Hour
	h.host, _ = h.st.CreateHost(ctx, store.Host{Platform: platform, Name: platform + " 2", BaseURL: "https://" + platform + ".example.com",
		APIURL: srv.URL, TokenEnv: map[string]string{"github": "GH_TOKEN", "gitlab": "GL_TOKEN"}[platform], WebhookSecretEnv: "HOOK_SECRET"})
	path := map[string]string{"github": "acme/demo", "gitlab": "group/demo"}[platform]
	repo, _ := h.st.CreateRepo(ctx, store.Repo{HostID: h.host.ID, Path: path, DefaultBranch: "main"})
	tk, _ := h.st.CreateTask(ctx, store.Task{RepoID: repo.ID, HostID: h.host.ID, RepoPath: path, BaseBranch: "main", Prompt: "p"})
	h.waitTask(t, tk.ID, func(x store.Task) bool { return x.Status == store.TaskDone })
	if _, err := h.st.StartPublish(ctx, tk.ID, "dev", false); err != nil {
		t.Fatal(err)
	}
	_ = h.st.FinishPublish(ctx, tk.ID, store.PublishOutcome{URL: "https://example.com/12", Number: 12})
	return &reviewEnv{hookEnv: h, api: api, repo: repo}
}

func (e *reviewEnv) comments(t *testing.T, taskID string) []store.ReviewComment {
	t.Helper()
	in, err := e.st.TaskReviseInput(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return in.Comments
}

func ids(cs []store.ReviewComment) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return strings.Join(out, " ")
}

const gitHubComments = "/repos/acme/demo/pulls/12/comments"

func (e *reviewEnv) github(t *testing.T, event string, extra map[string]any) (int, map[string]string) {
	t.Helper()
	p := map[string]any{"repository": map[string]any{"full_name": "acme/demo"}, "pull_request": map[string]any{"number": 12, "state": "open"}}
	for k, v := range extra {
		p[k] = v
	}
	return e.post(t, map[string]string{"X-GitHub-Event": event, "X-Hub-Signature-256": "SIGN"}, p)
}

func ghReview(id int, state, body, login, kind string) map[string]any {
	return map[string]any{"action": "submitted", "review": map[string]any{"id": id, "state": state, "body": body, "user": map[string]any{"login": login, "type": kind}}}
}

func TestGitHubReviewIsOneTask(t *testing.T) {
	e := setupReviews(t, "github")
	e.api.set("/repos/acme/demo/collaborators/dev/permission", `{"permission":"write"}`)
	list, _ := json.Marshal([]map[string]any{ // newest first, as GitHub sends them
		{"id": 23, "pull_request_review_id": 5, "path": "b.go", "line": 9, "side": "RIGHT", "diff_hunk": "@@ b", "body": "/zenith rename this", "user": map[string]any{"login": "dev"}},
		{"id": 22, "pull_request_review_id": 5, "path": "a.go", "line": 3, "body": "just a thought", "user": map[string]any{"login": "dev"}},
		{"id": 21, "pull_request_review_id": 5, "in_reply_to_id": 10, "path": "a.go", "body": "/zenith", "user": map[string]any{"login": "dev"}},
		{"id": 11, "pull_request_review_id": 4, "path": "a.go", "body": "/zenith from another review", "user": map[string]any{"login": "dev"}},
		{"id": 10, "pull_request_review_id": 3, "path": "a.go", "body": "This leaks the file handle.", "user": map[string]any{"login": "review-bot[bot]"}},
	})
	e.api.set(gitHubComments, string(list))

	// The comment's own event comes first and lacks the review's text.
	code, out := e.github(t, "pull_request_review_comment", map[string]any{"action": "created",
		"comment": map[string]any{"id": 23, "pull_request_review_id": 5, "body": "/zenith rename this", "user": map[string]any{"login": "dev", "type": "User"}}})
	if code != http.StatusAccepted {
		t.Fatalf("comment: %d %v", code, out)
	}
	task := out["task"]
	if code, out = e.github(t, "pull_request_review", ghReview(5, "changes_requested", "/zenith also update the docs", "dev", "User")); code != http.StatusAccepted || out["task"] != task {
		t.Fatalf("review: %d %v; want it to join %s", code, out, task)
	}
	if code, out = e.github(t, "pull_request_review", ghReview(5, "changes_requested", "/zenith also update the docs", "dev", "User")); code != http.StatusOK || out["status"] != "already handled" {
		t.Errorf("again: %d %v", code, out)
	}
	cs := e.comments(t, task)
	if ids(cs) != "21 23 review-5" {
		t.Fatalf("comments = %s", ids(cs))
	}
	if c := cs[0]; c.ReplyTo != "10" || c.Kind != store.CommentThread || !strings.Contains(c.Body, "review-bot[bot] wrote:\nThis leaks the file handle.") || strings.Contains(c.Body, "/zenith") {
		t.Errorf("reply = %+v", c)
	}
	if c := cs[1]; c.ReplyTo != "23" || c.Path != "b.go" || c.Line != 9 || c.DiffHunk != "@@ b" || c.Body != "rename this" || c.Author != "dev" {
		t.Errorf("comment = %+v", c)
	}
	if c := cs[2]; c.Kind != store.CommentGeneral || c.Body != "also update the docs" {
		t.Errorf("summary = %+v", c)
	}
	tk, _ := e.st.GetTask(context.Background(), task)
	if tk.Kind != store.KindRevise || tk.PRNumber != 12 || tk.CreatedBy != "github:dev" || tk.StartAfter == nil {
		t.Errorf("task = %+v", tk)
	}
}

func TestGitHubReviewRules(t *testing.T) {
	e := setupReviews(t, "github")
	e.api.set("/repos/acme/demo/collaborators/dev/permission", `{"permission":"admin"}`)
	e.api.set("/repos/acme/demo/collaborators/reader/permission", `{"permission":"read"}`)
	e.api.set(gitHubComments, `[]`)
	comment := func(id int, body, login, kind string) map[string]any {
		return map[string]any{"action": "created", "comment": map[string]any{"id": id, "body": body, "user": map[string]any{"login": login, "type": kind}},
			"issue": map[string]any{"number": 12, "state": "open", "pull_request": map[string]any{"url": "x"}}}
	}
	with := func(p map[string]any, k string, v any) map[string]any { p[k] = v; return p }
	for name, c := range map[string]struct {
		event   string
		payload map[string]any
		why     string
	}{
		"not a command":        {"issue_comment", comment(1, "looks good", "dev", "User"), "nothing asks"},
		"empty command":        {"issue_comment", comment(1, "/zenith", "dev", "User"), "nothing asks"},
		"read access":          {"issue_comment", comment(1, "/zenith fix", "reader", "User"), "write access"},
		"no access":            {"issue_comment", comment(1, "/zenith fix", "stranger", "User"), "write access"},
		"bot":                  {"issue_comment", comment(1, "/zenith fix", "dev", "Bot"), "bots"},
		"bot review":           {"pull_request_review", ghReview(5, "commented", "/zenith fix", "dev", "Bot"), "bots"},
		"someone else's":       {"issue_comment", with(comment(1, "/zenith fix", "dev", "User"), "issue", map[string]any{"number": 13, "state": "open", "pull_request": map[string]any{}}), "not a pull request this console opened"},
		"merged":               {"issue_comment", with(comment(1, "/zenith fix", "dev", "User"), "issue", map[string]any{"number": 12, "state": "closed", "pull_request": map[string]any{}}), "not open"},
		"approval":             {"pull_request_review", ghReview(5, "approved", "Nice", "dev", "User"), "nothing asks"},
		"edited":               {"issue_comment", with(comment(1, "/zenith fix", "dev", "User"), "action", "edited"), ""},
		"dismissed":            {"pull_request_review", with(ghReview(5, "commented", "/zenith fix", "dev", "User"), "action", "dismissed"), ""},
		"unallowed repository": {"issue_comment", with(comment(1, "/zenith fix", "dev", "User"), "repository", map[string]any{"full_name": "acme/other"}), "not allowed"},
	} {
		if code, out := e.github(t, c.event, c.payload); code != 200 || !strings.HasPrefix(out["status"], "ignored") || !strings.Contains(out["status"], c.why) {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	code, out := e.github(t, "issue_comment", comment(7, "/zenith plan the rollout", "dev", "User"))
	if code != http.StatusAccepted {
		t.Fatalf("comment: %d %v", code, out)
	}
	if cs := e.comments(t, out["task"]); ids(cs) != "comment-7" || cs[0].Body != "plan the rollout" || cs[0].Kind != store.CommentGeneral {
		t.Errorf("comments = %+v", cs)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.api.mu.Lock()
		posted := slices.Clone(e.api.posted)
		e.api.mu.Unlock()
		if len(posted) > 0 {
			if posted[0] != `/repos/acme/demo/issues/comments/7/reactions {"content":"eyes"}` {
				t.Errorf("posted = %q", posted)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no reaction")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEveryReviewComment(t *testing.T) {
	e := setupReviews(t, "github")
	_, _ = e.st.UpdateRepo(context.Background(), e.repo.ID, store.RepoSettings{AllReviewComments: true})
	e.api.set("/repos/acme/demo/collaborators/dev/permission", `{"permission":"write"}`)
	e.api.set(gitHubComments, `[{"id":33,"pull_request_review_id":6,"in_reply_to_id":30,"body":"thanks!"},{"id":32,"pull_request_review_id":5,"path":"a.go","body":"typo"},
		{"id":31,"pull_request_review_id":5,"in_reply_to_id":30,"body":"I agree"},{"id":30,"pull_request_review_id":4,"path":"a.go","body":"?"}]`)
	if code, out := e.github(t, "pull_request_review", ghReview(6, "commented", "", "dev", "User")); code != 200 || !strings.Contains(out["status"], "nothing asks") {
		t.Errorf("a reply without the command: %d %v", code, out)
	}
	code, out := e.github(t, "pull_request_review", ghReview(5, "changes_requested", "Please split the function.", "dev", "User"))
	if code != http.StatusAccepted {
		t.Fatalf("review: %d %v", code, out)
	}
	if got := ids(e.comments(t, out["task"])); got != "review-5 32" {
		t.Errorf("comments = %s", got)
	}
}

func TestGitLabReview(t *testing.T) {
	e := setupReviews(t, "gitlab")
	e.api.set("/projects/42/members/all/9", `{"access_level":30}`)
	e.api.set("/projects/42/members/all/8", `{"access_level":20}`)
	e.api.set("/projects/42/members/all/7", `{"access_level":40}`)
	e.api.set("/users/9", `{"bot":false}`)
	e.api.set("/users/7", `{"bot":true}`)
	e.api.set("/projects/42/merge_requests/12/discussions/d1", `{"notes":[{"id":50,"body":"Slow query","author":{"username":"lead"}},{"id":51,"body":"/zenith add an index","author":{"username":"dev"}}]}`)
	e.api.set("/projects/42/merge_requests/12/discussions/d2", `{"notes":[{"id":52,"body":"/zenith rename","author":{"username":"dev"}}]}`)
	send := func(user int, note map[string]any, state string) (int, map[string]string) {
		n := map[string]any{"noteable_type": "MergeRequest", "action": "create", "system": false}
		for k, v := range note {
			n[k] = v
		}
		return e.post(t, map[string]string{"X-Gitlab-Event": "Note Hook", "X-Gitlab-Token": "a-webhook-secret-123"}, map[string]any{
			"user": map[string]any{"id": user, "username": "dev"}, "project": map[string]any{"id": 42, "path_with_namespace": "group/demo"},
			"object_attributes": n, "merge_request": map[string]any{"iid": 12, "state": state}})
	}
	plain := map[string]any{"id": 53, "note": "/zenith add a test", "discussion_id": "d3", "type": nil}
	for name, c := range map[string]struct {
		user  int
		note  map[string]any
		state string
	}{
		"reporter": {8, plain, "opened"}, "bot": {7, plain, "opened"}, "merged": {9, plain, "merged"},
		"edited":   {9, map[string]any{"id": 53, "note": "/zenith x", "action": "update"}, "opened"},
		"internal": {9, map[string]any{"id": 53, "note": "/zenith x", "internal": true}, "opened"},
		"chat":     {9, map[string]any{"id": 53, "note": "nice"}, "opened"},
	} {
		if code, out := send(c.user, c.note, c.state); code != 200 || !strings.HasPrefix(out["status"], "ignored") {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	pos := map[string]any{"new_path": "q.sql", "old_path": "q.sql", "new_line": 4}
	task := ""
	for _, n := range []map[string]any{
		{"id": 51, "note": "/zenith add an index", "discussion_id": "d1", "type": "DiffNote", "position": pos},
		{"id": 52, "note": "/zenith rename", "discussion_id": "d2", "type": "DiffNote", "position": pos}, plain,
	} {
		code, out := send(9, n, "opened")
		if code != http.StatusAccepted || task != "" && out["task"] != task {
			t.Fatalf("note %v: %d %v; want one task for the review", n["id"], code, out)
		}
		task = out["task"]
	}
	cs := e.comments(t, task)
	if ids(cs) != "51 52 comment-53" {
		t.Fatalf("comments = %s", ids(cs))
	}
	if c := cs[0]; c.ReplyTo != "d1" || c.Path != "q.sql" || c.Line != 4 || !strings.HasPrefix(c.Body, "add an index\n\n") || !strings.Contains(c.Body, "lead wrote:\nSlow query") {
		t.Errorf("reply = %+v", c)
	}
	if cs[1].Body != "rename" || cs[2].Kind != store.CommentGeneral {
		t.Errorf("comments = %+v", cs)
	}
}

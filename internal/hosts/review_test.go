package hosts

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/divmora/zenith-console/internal/store"
)

// recorder answers GETs from a map and records every other call.
type recorder struct {
	answers map[string]string // path and query → JSON
	calls   []string          // "METHOD path body"
}

func (f *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		a, ok := f.answers[r.URL.RequestURI()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, a)
		return
	}
	b, _ := io.ReadAll(r.Body)
	f.calls = append(f.calls, r.Method+" "+r.URL.EscapedPath()+" "+string(b))
	w.WriteHeader(http.StatusCreated)
}

func start(t *testing.T, answers map[string]string) (*recorder, Issue, Issue) {
	t.Helper()
	f := &recorder{answers: answers}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, Issue{Host: store.Host{Platform: "github", APIURL: srv.URL}, RepoPath: "acme/demo", Number: 7},
		Issue{Host: store.Host{Platform: "gitlab", APIURL: srv.URL}, RepoPath: "group/demo", ProjectID: "42", Number: 7}
}

func TestPullComments(t *testing.T) {
	full := make([]map[string]any, 100)
	for i := range full {
		full[i] = map[string]any{"id": 1000 - i, "body": "x"}
	}
	first, _ := json.Marshal(full)
	q := "/repos/acme/demo/pulls/7/comments?sort=created&direction=desc&per_page=100&page="
	_, gh, _ := start(t, map[string]string{q + "1": string(first),
		q + "2": `[{"id":5,"pull_request_review_id":50,"in_reply_to_id":4,"path":"a.go","line":null,"side":"RIGHT","diff_hunk":"@@","body":"b","user":{"login":"dev"}},
			{"id":4,"path":"a.go","line":9,"side":"LEFT","body":"old line"},{"id":3,"path":"a.go","line":9,"side":"RIGHT","body":"new line"}]`})
	got, err := New().PullComments(context.Background(), "tok", gh)
	if err != nil || len(got) != 103 {
		t.Fatalf("%d comments, %v", len(got), err)
	}
	if want := (DiffComment{ID: 5, ReviewID: 50, InReplyTo: 4, Author: "dev", Path: "a.go", DiffHunk: "@@", Body: "b"}); got[100] != want {
		t.Errorf("comment = %+v", got[100])
	}
	if got[101].Line != 0 || got[102].Line != 9 {
		t.Errorf("lines = %d, %d; one of the old version is not a line of the file", got[101].Line, got[102].Line)
	}
}

func TestDiscussionSkipsSystemNotes(t *testing.T) {
	_, _, gl := start(t, map[string]string{"/projects/42/merge_requests/7/discussions/abc": `{"notes":[
		{"id":1,"body":"slow","author":{"username":"lead"}},{"id":2,"system":true,"body":"changed this line"},{"id":3,"body":"/zenith","author":{"username":"dev"}}]}`})
	got, err := New().Discussion(context.Background(), "tok", gl, "abc")
	if err != nil || len(got) != 2 || got[0].Author != "lead" || got[1].ID != 3 {
		t.Errorf("notes = %+v, %v", got, err)
	}
}

func TestReplyAndAcknowledge(t *testing.T) {
	f, gh, gl := start(t, nil)
	ctx, c := context.Background(), New()
	for _, err := range []error{
		c.Reply(ctx, "tok", gh, "12", "Done, @dev"), c.Reply(ctx, "tok", gl, "abc", "/merge"),
		c.Acknowledge(ctx, "tok", gh, "12", true), c.Acknowledge(ctx, "tok", gh, "13", false), c.Acknowledge(ctx, "tok", gl, "14", true),
	} {
		if err != nil {
			t.Error(err)
		}
	}
	want := []string{
		"POST /repos/acme/demo/pulls/7/comments/12/replies " + fmt.Sprintf(`{"body":"Done, @%sdev"}`, zwsp),
		`POST /projects/42/merge_requests/7/discussions/abc/notes {"body":"\\/merge"}`,
		`POST /repos/acme/demo/pulls/comments/12/reactions {"content":"eyes"}`,
		`POST /repos/acme/demo/issues/comments/13/reactions {"content":"eyes"}`,
		`POST /projects/42/merge_requests/7/notes/14/award_emoji {"name":"eyes"}`,
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(f.calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestWriteAccess(t *testing.T) {
	_, gh, gl := start(t, map[string]string{
		"/repos/acme/demo/collaborators/admin/permission":  `{"permission":"admin"}`,
		"/repos/acme/demo/collaborators/dev/permission":    `{"permission":"write"}`,
		"/repos/acme/demo/collaborators/triage/permission": `{"permission":"read","role_name":"triage"}`,
		"/users/1": `{"bot":true}`, "/users/2": `{"username":"dev"}`,
	})
	ctx := context.Background()
	for login, want := range map[string]bool{"admin": true, "dev": true, "triage": false, "stranger": false} {
		if got, err := New().GitHubCanWrite(ctx, "tok", gh.Host, gh.RepoPath, login); got != want || err != nil {
			t.Errorf("%s: %v %v", login, got, err)
		}
	}
	for id, want := range map[int64]bool{1: true, 2: false} {
		if got, err := New().GitLabBot(ctx, "tok", gl.Host, id); got != want || err != nil {
			t.Errorf("user %d: bot %v %v", id, got, err)
		}
	}
}

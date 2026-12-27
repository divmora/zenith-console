package hosts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/store"
)

func TestAPIBase(t *testing.T) {
	for _, tt := range []struct {
		h    store.Host
		want string
	}{
		{store.Host{Platform: "github", BaseURL: "https://github.com"}, "https://api.github.com"},
		{store.Host{Platform: "github", BaseURL: "https://ghe.example.com/"}, "https://ghe.example.com/api/v3"},
		{store.Host{Platform: "gitlab", BaseURL: "https://gitlab.com"}, "https://gitlab.com/api/v4"},
		{store.Host{Platform: "gitlab", BaseURL: "https://gl.example.com", APIURL: "https://api.gl.example.com/v4/"}, "https://api.gl.example.com/v4"},
	} {
		if got := APIBase(tt.h); got != tt.want {
			t.Errorf("APIBase(%+v) = %q, want %q", tt.h, got, tt.want)
		}
	}
}

func TestComment(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		gotBody = in["body"]
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	c := New()
	gh := store.Host{Platform: "github", BaseURL: "https://github.com", APIURL: srv.URL}
	if err := c.Comment(context.Background(), "tok", Issue{Host: gh, RepoPath: "acme/demo", Number: 7}, "Done, cc @octocat\n/close"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/repos/acme/demo/issues/7/comments" || gotAuth != "Bearer tok" {
		t.Errorf("GitHub call: %s %s", gotPath, gotAuth)
	}
	if strings.Contains(gotBody, "@octocat") || strings.Contains(gotBody, "\n/close") {
		t.Errorf("body not sanitised: %q", gotBody)
	}
	gl := store.Host{Platform: "gitlab", BaseURL: "https://gitlab.example.com", APIURL: srv.URL}
	if err := c.Comment(context.Background(), "tok", Issue{Host: gl, RepoPath: "g/sub/p", Number: 3}, "x"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/projects/g%2Fsub%2Fp/issues/3/notes" {
		t.Errorf("GitLab path = %s", gotPath)
	}
	if err := c.Comment(context.Background(), "tok", Issue{Host: gl, ProjectID: "42", RepoPath: "g/p", Number: 3}, "x"); err != nil || gotPath != "/projects/42/issues/3/notes" {
		t.Errorf("GitLab by ID: %s %v", gotPath, err)
	}
	if err := c.Comment(context.Background(), "tok", Issue{Host: gl, RepoPath: "g/p", Number: 3, PullRequest: true}, "x"); err != nil || gotPath != "/projects/g%2Fp/merge_requests/3/notes" {
		t.Errorf("GitLab merge request: %s %v", gotPath, err)
	}
	if err := c.Comment(context.Background(), "tok", Issue{Host: gh, RepoPath: "acme/demo", Number: 7, PullRequest: true}, "x"); err != nil || gotPath != "/repos/acme/demo/issues/7/comments" {
		t.Errorf("GitHub pull request: %s %v", gotPath, err)
	}
}

func TestGitLabAccessAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/42/members/all/7":
			_, _ = w.Write([]byte(`{"access_level":30}`))
		case "/redirect":
			http.Redirect(w, r, "https://evil.example.com/", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New()
	h := store.Host{Platform: "gitlab", BaseURL: "https://gl", APIURL: srv.URL}
	if lvl, err := c.GitLabAccess(context.Background(), "tok", h, "42", 7); err != nil || lvl != GitLabDeveloper {
		t.Errorf("member = %d, %v", lvl, err)
	}
	if lvl, err := c.GitLabAccess(context.Background(), "tok", h, "42", 8); err != nil || lvl != 0 {
		t.Errorf("non-member = %d, %v", lvl, err)
	}
	if err := c.do(context.Background(), "GET", srv.URL+"/redirect", "tok", nil, nil); err == nil {
		t.Error("a redirect must not be followed")
	}
}

func TestPullRequest(t *testing.T) {
	merged := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		platform, path, body, state string
		at                          time.Time
	}{
		{"github", "/repos/acme/api/pulls/7", `{"state":"open","merged_at":null}`, store.PROpen, time.Time{}},
		{"github", "/repos/acme/api/pulls/7", `{"state":"closed","merged_at":null}`, store.PRClosed, time.Time{}},
		{"github", "/repos/acme/api/pulls/7", `{"state":"closed","merged_at":"2026-12-26T09:00:00Z"}`, store.PRMerged, merged},
		{"gitlab", "/projects/acme%2Fapi/merge_requests/7", `{"state":"opened"}`, store.PROpen, time.Time{}},
		{"gitlab", "/projects/acme%2Fapi/merge_requests/7", `{"state":"locked"}`, store.PROpen, time.Time{}},
		{"gitlab", "/projects/acme%2Fapi/merge_requests/7", `{"state":"merged","merged_at":"2026-12-26T09:00:00Z"}`, store.PRMerged, merged},
		{"gitlab", "/projects/acme%2Fapi/merge_requests/7", `{"state":"closed"}`, store.PRClosed, time.Time{}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.EscapedPath() != c.path {
				t.Errorf("%s %s, want GET %s", r.Method, r.URL.EscapedPath(), c.path)
			}
			_, _ = w.Write([]byte(c.body))
		}))
		pr, err := New().PullRequest(context.Background(), "tok", store.Host{Platform: c.platform, APIURL: srv.URL}, "acme/api", 7)
		srv.Close()
		if err != nil || pr.State != c.state || !pr.MergedAt.Equal(c.at) {
			t.Errorf("%s %s: %+v, %v", c.platform, c.body, pr, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	if _, err := New().PullRequest(context.Background(), "tok", store.Host{Platform: "github", APIURL: srv.URL}, "acme/api", 7); err == nil {
		t.Error("an answer without a state counts as open")
	}
}

func TestLastCommit(t *testing.T) {
	for _, c := range []struct{ platform, area, uri, body, want string }{
		{"github", "", "/repos/acme/api/commits?per_page=1&sha=release%2F1", `[{"sha":"abc"}]`, "abc"},
		{"github", "src/a b", "/repos/acme/api/commits?path=src%2Fa+b&per_page=1&sha=release%2F1", `[{"sha":"abc"}]`, "abc"},
		{"github", "gone", "/repos/acme/api/commits?path=gone&per_page=1&sha=release%2F1", `[]`, ""},
		{"gitlab", "src", "/projects/acme%2Fapi/repository/commits?path=src&per_page=1&ref_name=release%2F1", `[{"id":"def"}]`, "def"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.RequestURI != c.uri {
				t.Errorf("asked %s, want %s", r.RequestURI, c.uri)
			}
			_, _ = w.Write([]byte(c.body))
		}))
		got, err := New().LastCommit(context.Background(), "tok", store.Host{Platform: c.platform, APIURL: srv.URL}, "acme/api", "release/1", c.area)
		srv.Close()
		if err != nil || got != c.want {
			t.Errorf("%s %q = %q, %v", c.platform, c.area, got, err)
		}
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := New().LastCommit(context.Background(), "tok", store.Host{Platform: "github", APIURL: srv.URL}, "acme/api", "main", ""); err == nil {
		t.Error("a missing repository looks like an empty one")
	}
}

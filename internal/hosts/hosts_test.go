package hosts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

package hosts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/divmora/zenith-console/internal/store"
)

// api serves answers by path and query, and fails the test on others.
func api(t *testing.T, answers map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := answers[r.URL.RequestURI()]
		if !ok || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("unexpected request %s", r.URL.RequestURI())
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(a))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func names(jobs []CIJob) string {
	var out []string
	for _, j := range jobs {
		out = append(out, j.Name)
	}
	return strings.Join(out, ", ")
}

func TestGitHubCI(t *testing.T) {
	const runs = "/repos/acme/api/actions/runs?per_page=100&head_sha=abc"
	run := func(id, wf, event, status, conclusion string) string {
		return `{"id":` + id + `,"name":"CI` + wf + `","workflow_id":` + wf + `,"event":"` + event + `","status":"` + status + `","conclusion":"` + conclusion + `"}`
	}
	jobs := `{"jobs":[{"id":5,"name":"test","conclusion":"failure"},{"id":6,"name":"lint","conclusion":"success"},{"id":7,"name":"e2e","conclusion":"timed_out"}]}`
	for name, c := range map[string]struct {
		runs   []string
		state  CIState
		failed string
	}{
		"nothing ran":        {nil, CINone, ""},
		"passed":             {[]string{run("1", "1", "push", "completed", "success")}, CIPassed, ""},
		"another still runs": {[]string{run("1", "1", "push", "completed", "failure"), run("2", "2", "push", "in_progress", "")}, CIPending, ""},
		"failed":             {[]string{run("1", "1", "push", "completed", "success"), run("2", "2", "pull_request", "completed", "failure")}, CIFailed, "CI2 / test, CI2 / e2e"},
		"failed for both events": {[]string{run("1", "2", "push", "completed", "failure"), run("2", "2", "pull_request", "completed", "failure")},
			CIFailed, "CI2 / test, CI2 / e2e"},
		"newer run passed": {[]string{run("9", "1", "push", "completed", "success"), run("1", "1", "push", "completed", "failure")}, CIPassed, ""},
		"not about the change, or waiting for a person": {[]string{run("1", "1", "pull_request_target", "completed", "failure"), run("2", "3", "push", "waiting", "")}, CINone, ""},
	} {
		t.Run(name, func(t *testing.T) {
			srv := api(t, map[string]string{runs: `{"workflow_runs":[` + strings.Join(c.runs, ",") + `]}`,
				"/repos/acme/api/actions/runs/1/jobs?filter=latest&per_page=100": jobs, "/repos/acme/api/actions/runs/2/jobs?filter=latest&per_page=100": jobs})
			ci, err := New().CI(context.Background(), "tok", store.Host{Platform: "github", APIURL: srv.URL}, "acme/api", PullRequest{HeadSHA: "abc"})
			if err != nil || ci.State != c.state || names(ci.Failed) != c.failed || c.state != CINone && ci.Key != "abc" {
				t.Errorf("CI = %+v, %v", ci, err)
			}
		})
	}
}

func TestGitLabCI(t *testing.T) {
	for name, c := range map[string]struct {
		mr     string
		state  CIState
		failed string
	}{
		"none":             {`{"state":"opened","sha":"abc","head_pipeline":null}`, CINone, ""},
		"passed":           {`{"state":"opened","sha":"abc","head_pipeline":{"id":3,"sha":"abc","status":"success"}}`, CIPassed, ""},
		"running":          {`{"state":"opened","sha":"abc","head_pipeline":{"id":3,"sha":"abc","status":"running"}}`, CIPending, ""},
		"failed":           {`{"state":"opened","sha":"abc","head_pipeline":{"id":3,"sha":"abc","status":"failed"}}`, CIFailed, "test"},
		"of an old commit": {`{"state":"opened","sha":"abc","head_pipeline":{"id":3,"sha":"old","status":"failed"}}`, CIPending, ""},
		"merged result": {`{"state":"opened","sha":"abc","head_pipeline":{"id":3,"sha":"m","ref":"refs/merge-requests/7/merge","status":"failed"}}`,
			CIFailed, "test"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := api(t, map[string]string{"/projects/acme%2Fapi/merge_requests/7": c.mr,
				"/projects/acme%2Fapi/pipelines/3/jobs?scope[]=failed&per_page=100": `[{"id":5,"name":"test"},{"id":6,"name":"audit","allow_failure":true}]`})
			h := store.Host{Platform: "gitlab", APIURL: srv.URL}
			pr, err := New().PullRequest(context.Background(), "tok", h, "acme/api", 7)
			if err != nil {
				t.Fatal(err)
			}
			ci, err := New().CI(context.Background(), "tok", h, "acme/api", pr)
			if err != nil || ci.State != c.state || names(ci.Failed) != c.failed || c.state != CINone && ci.Key != "3" {
				t.Errorf("CI = %+v, %v", ci, err)
			}
		})
	}
}

func TestOnlyHere(t *testing.T) {
	srv := api(t, map[string]string{
		"/repos/acme/api/actions/workflows/1/runs?status=completed&per_page=20&branch=main": `{"workflow_runs":[
			{"id":10,"name":"CI","workflow_id":1,"event":"pull_request","conclusion":"success"},
			{"id":11,"name":"CI","workflow_id":1,"event":"push","conclusion":"cancelled"},
			{"id":12,"name":"CI","workflow_id":1,"event":"push","conclusion":"failure"}]}`,
		"/repos/acme/api/actions/runs/12/jobs?filter=latest&per_page=100":                   `{"jobs":[{"id":1,"name":"links","conclusion":"failure"}]}`,
		"/repos/acme/api/actions/workflows/2/runs?status=completed&per_page=20&branch=main": `{"workflow_runs":[]}`,
		"/projects/acme%2Fapi/pipelines?order_by=id&sort=desc&per_page=20&ref=main":         `[{"id":4,"status":"running"},{"id":3,"status":"failed"},{"id":2,"status":"success"}]`,
		"/projects/acme%2Fapi/pipelines/3/jobs?scope[]=failed&per_page=100":                 `[{"id":9,"name":"links"}]`,
	})
	got, err := New().OnlyHere(context.Background(), "tok", store.Host{Platform: "github", APIURL: srv.URL}, "acme/api", "main",
		[]CIJob{{ID: 1, Name: "CI / links", workflowID: 1}, {ID: 2, Name: "CI / test", workflowID: 1}, {ID: 3, Name: "Docs / links", workflowID: 2}})
	if err != nil || names(got) != "CI / test, Docs / links" {
		t.Errorf("GitHub: %v, %v", got, err)
	}
	got, err = New().OnlyHere(context.Background(), "tok", store.Host{Platform: "gitlab", APIURL: srv.URL}, "acme/api", "main", []CIJob{{Name: "links"}, {Name: "test"}})
	if err != nil || names(got) != "test" {
		t.Errorf("GitLab: %v, %v", got, err)
	}
}

func TestJobLog(t *testing.T) {
	storage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.Query().Get("sig") != "s" {
			t.Errorf("storage request: %v %s", r.Header, r.URL)
		}
		_, _ = w.Write([]byte("\uFEFF2026-12-27T05:00:00.1234567Z --- FAIL: TestTotals\n2026-12-27T05:00:01.1234567Z exit 1\n"))
	}))
	defer storage.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/repos/acme/api/actions/jobs/5/logs":
			http.Redirect(w, r, storage.URL+"/log?sig=s", http.StatusFound)
		case "/repos/acme/api/actions/jobs/6/logs":
			http.Redirect(w, r, "http://evil.example.com/", http.StatusFound)
		case "/projects/acme%2Fapi/jobs/5/trace":
			_, _ = w.Write([]byte("boom\n"))
		default:
			http.Error(w, "Must have admin rights", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	c := New()
	c.HTTP.Transport = storage.Client().Transport
	gh, gl := store.Host{Platform: "github", APIURL: srv.URL}, store.Host{Platform: "gitlab", APIURL: srv.URL}
	if s, err := c.JobLog(context.Background(), "tok", gh, "acme/api", CIJob{ID: 5}); err != nil || s != "--- FAIL: TestTotals\nexit 1\n" {
		t.Errorf("GitHub log = %q, %v", s, err)
	}
	if _, err := c.JobLog(context.Background(), "tok", gh, "acme/api", CIJob{ID: 6}); err == nil {
		t.Error("a log over plain http was followed")
	}
	if _, err := c.JobLog(context.Background(), "tok", gh, "acme/api", CIJob{ID: 7}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("no permission: %v", err)
	}
	if s, err := c.JobLog(context.Background(), "tok", gl, "acme/api", CIJob{ID: 5}); err != nil || s != "boom\n" {
		t.Errorf("GitLab log = %q, %v", s, err)
	}
}

func TestHeadAndTail(t *testing.T) {
	long := "first\n" + strings.Repeat("secret=0123456789\n", 20000) + "last\n"
	got, err := headAndTail(strings.NewReader(long), 100, 1000)
	if err != nil || len(got) > 1200 || !strings.HasPrefix(got, "first\n") || !strings.HasSuffix(got, "last\n") || !strings.Contains(got, "cut here") {
		t.Errorf("%d bytes, %v", len(got), err)
	}
	for _, l := range strings.Split(strings.TrimSpace(got), "\n") {
		if l != "secret=0123456789" && l != "first" && l != "last" && !strings.Contains(l, "cut here") {
			t.Errorf("half a line: %q", l)
		}
	}
	if got, err := headAndTail(strings.NewReader("short\nlog"), 3, 1000); err != nil || got != "short\nlog" {
		t.Errorf("short = %q, %v", got, err)
	}
}

func TestJobNames(t *testing.T) {
	if got := JobNames([]CIJob{{Name: "CI / te`st\n# x"}, {}}); got != "- `CI / te'st # x`\n- `job`\n" {
		t.Errorf("%q", got)
	}
}

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

func TestEnvironmentAPI(t *testing.T) {
	const secret = "npm-secret-value"
	e := setup(t)
	getenv := func(k string) string {
		return map[string]string{"GH_TOKEN": "ghs_token", "ZENITH_REPO_SECRET_NPM": secret}[k]
	}
	fake := e.withRunner(t, executortest.Script{Setup: executor.SetupResult{Output: "using " + secret + "\n"}},
		func(r *tasks.Runner) { r.Getenv, e.srv.Getenv = getenv, getenv })
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)
	base := "/api/v1/repos/" + repo.ID

	raw := func(path string) string {
		t.Helper()
		resp, err := e.client.Get(e.app.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if got := strings.TrimSpace(raw(base + "/environment")); got != `{"image":"","setup_script":"","variables":[]}` {
		t.Errorf("empty = %s", got)
	}

	var images sandboxImages
	if code := e.do(t, "PUT", "/api/v1/sandbox-images", map[string]any{"images": []string{" zenith-php:1 ", "zenith-php:1", "ghcr.io/acme/zenith-java:21"}}, &images); code != 200 || len(images.Images) != 2 || images.Default != "zenith:test" {
		t.Errorf("images: %d %+v", code, images)
	}
	if code := e.do(t, "PUT", "/api/v1/sandbox-images", map[string]any{"images": []string{"--privileged"}}, nil); code != http.StatusBadRequest {
		t.Errorf("a flag as an image: %d", code)
	}

	put := map[string]any{"image": "zenith-php:1", "setup_script": "npm ci\r\nmake\r\n", "variables": []map[string]any{
		{"name": "APP_ENV", "value": "plain-value-1"}, {"name": "NPM_TOKEN", "secret_env": "ZENITH_REPO_SECRET_NPM", "agent": true}}}
	var got struct {
		SetupScript string `json:"setup_script"`
		Variables   []struct {
			Name      string `json:"name"`
			Agent     bool   `json:"agent"`
			SecretSet *bool  `json:"secret_set"`
		} `json:"variables"`
	}
	if code := e.do(t, "PUT", base+"/environment", put, &got); code != 200 || got.SetupScript != "npm ci\nmake\n" || len(got.Variables) != 2 ||
		got.Variables[0].SecretSet != nil || got.Variables[1].SecretSet == nil || !*got.Variables[1].SecretSet || !got.Variables[1].Agent {
		t.Errorf("save: %d %+v", code, got)
	}
	var msg struct {
		Error string `json:"error"`
	}
	for want, bad := range map[string]map[string]any{
		"not one of the allowed sandbox images": {"image": "evil:1"},
		"no other secret":                       {"variables": []map[string]any{{"name": "X", "secret_env": "GH_TOKEN"}}},
	} {
		if code := e.do(t, "PUT", base+"/environment", bad, &msg); code != http.StatusBadRequest || !strings.Contains(msg.Error, want) {
			t.Errorf("%s: %d %q", want, code, msg.Error)
		}
	}
	if code := e.do(t, "PUT", "/api/v1/sandbox-images", map[string]any{"images": []string{}}, &msg); code != http.StatusConflict || !strings.Contains(msg.Error, "divmora/demo uses zenith-php:1") {
		t.Errorf("remove an image in use: %d %q", code, msg.Error)
	}

	var tk store.Task
	if code := e.do(t, "POST", base+"/test-setup", nil, &tk); code != http.StatusCreated || tk.Kind != store.KindSetup {
		t.Fatalf("test setup: %d %+v", code, tk)
	}
	if x := e.waitTask(t, tk.ID, func(x store.Task) bool { return x.Status == store.TaskDone || x.Status == store.TaskError }); x.Status != store.TaskDone || x.Image != "zenith-php:1" {
		t.Errorf("task = %+v", x)
	}
	if setups, _, _ := fake.SetupsSeen(); len(setups) != 1 || setups[0].Env["NPM_TOKEN"] != secret {
		t.Errorf("setups = %+v", setups)
	}

	// The secret's value is nowhere to be read.
	paths := []string{base + "/environment", "/api/v1/repos", "/api/v1/tasks", "/api/v1/tasks/" + tk.ID, "/api/v1/sandbox-images"}
	for _, p := range paths {
		if strings.Contains(raw(p), secret) {
			t.Errorf("%s has the secret", p)
		}
	}
	if strings.Contains(raw("/api/v1/repos"), "npm ci") {
		t.Error("the repository list carries the environments")
	}
	evs, _ := e.st.ListEvents(context.Background(), tk.ID, 0, 10)
	b, _ := json.Marshal(evs)
	if strings.Contains(string(b), secret) || !strings.Contains(string(b), "using [REDACTED]") {
		t.Errorf("events = %s", b)
	}
	audit, _ := e.st.ListAudit(context.Background(), 50)
	b, _ = json.Marshal(audit)
	if s := string(b); strings.Contains(s, "plain-value-1") || strings.Contains(s, secret) || !strings.Contains(s, "repo.environment") || !strings.Contains(s, "sandbox_images.update") {
		t.Errorf("audit = %s", b)
	}

	// Members can read it, and change nothing.
	e.signIn(t, "dev@example.com")
	if code := e.do(t, "GET", base+"/environment", nil, nil); code != 200 {
		t.Errorf("a member reads: %d", code)
	}
	for _, x := range [][2]string{{"PUT", base + "/environment"}, {"PUT", "/api/v1/sandbox-images"}, {"POST", base + "/test-setup"}} {
		if code := e.do(t, x[0], x[1], map[string]any{}, nil); code != http.StatusForbidden {
			t.Errorf("a member, %s %s: %d", x[0], x[1], code)
		}
	}
}

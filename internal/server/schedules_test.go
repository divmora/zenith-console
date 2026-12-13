package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func TestSchedulesAPI(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{Lines: [][]byte{finishedWith(1, map[string]any{"status": "done"})}})
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)
	body := map[string]any{"name": "Nightly Sentinel", "repo_id": repo.ID, "cron": "0 2 * * *", "persona": "sentinel"}
	var res map[string]string
	if code := e.do(t, "POST", "/api/v1/schedules", body, &res); code != http.StatusPaymentRequired || res["feature"] != "schedules" {
		t.Errorf("free core: %d %v", code, res)
	}
	var list struct {
		Licensed bool `json:"licensed"`
	}
	if e.do(t, "GET", "/api/v1/schedules", nil, &list); list.Licensed {
		t.Error("licensed on the free core")
	}
	if err := e.srv.License.Install(e.key.Issue(t, "enterprise", time.Hour), "env"); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]map[string]any{
		"every minute":  {"name": "x", "repo_id": repo.ID, "cron": "* * * * *", "persona": "sentinel"},
		"not cron":      {"name": "x", "repo_id": repo.ID, "cron": "nightly", "persona": "sentinel"},
		"nothing to do": {"name": "x", "repo_id": repo.ID, "cron": "@daily"},
		"no repo":       {"name": "x", "repo_id": "missing", "cron": "@daily", "persona": "sentinel"},
		"no model":      {"name": "x", "repo_id": repo.ID, "cron": "@daily", "persona": "sentinel", "model": "nope"},
	} {
		if code := e.do(t, "POST", "/api/v1/schedules", bad, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	var sc store.Schedule
	if code := e.do(t, "POST", "/api/v1/schedules", body, &sc); code != http.StatusCreated || sc.NextRunAt == nil || sc.NextRunAt.Hour() != 2 {
		t.Fatalf("create: %d %+v", code, sc)
	}
	var disabled store.Schedule
	if code := e.do(t, "PUT", "/api/v1/schedules/"+sc.ID, map[string]any{"name": "Nightly Sentinel", "cron": "0 3 * * *", "persona": "sentinel", "enabled": false}, &disabled); code != 200 || disabled.Enabled || disabled.NextRunAt != nil || disabled.RepoID != repo.ID {
		t.Errorf("disable: %d %+v", code, disabled)
	}
	var tk store.Task
	if code := e.do(t, "POST", "/api/v1/schedules/"+sc.ID+"/run", nil, &tk); code != http.StatusCreated || tk.Source != store.SourceSchedule || tk.Persona != "sentinel" {
		t.Errorf("run now: %d %+v", code, tk)
	}
	e.signIn(t, "dev@example.com")
	if code := e.do(t, "GET", "/api/v1/schedules", nil, nil); code != 200 {
		t.Errorf("member lists: %d", code)
	}
	if code := e.do(t, "DELETE", "/api/v1/schedules/"+sc.ID, nil, nil); code != http.StatusForbidden {
		t.Errorf("member deletes: %d", code)
	}
	e.signIn(t, "boss@example.com")
	if code := e.do(t, "DELETE", "/api/v1/schedules/"+sc.ID, nil, nil); code != http.StatusNoContent {
		t.Errorf("admin deletes: %d", code)
	}
}

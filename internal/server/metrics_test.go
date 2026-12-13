package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

func scrape(t *testing.T, url, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url+"/metrics", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMetricsEndpoint(t *testing.T) {
	e := setup(t)
	if code, _ := scrape(t, e.app.URL, "x"); code != http.StatusNotFound {
		t.Errorf("metrics off: %d", code)
	}
	e.srv.Metrics, e.srv.MetricsToken = NewMetrics(e.st, e.srv.License), "a-metrics-token-1234"
	e.withRunner(t, executortest.Script{Lines: [][]byte{finishedWith(1, map[string]any{"status": "done",
		"usage": map[string]any{"input_tokens": 1200, "output_tokens": 80, "model_calls": 2}})}},
		func(r *tasks.Runner) { r.Observer = e.srv.Metrics })
	if code, _ := scrape(t, e.app.URL, "wrong"); code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", code)
	}
	if code, body := scrape(t, e.app.URL, "a-metrics-token-1234"); code != http.StatusForbidden || !strings.Contains(body, `"metrics" feature`) {
		t.Errorf("free core: %d %q", code, body)
	}
	if err := e.srv.License.Install(e.key.Issue(t, "enterprise", time.Hour), "env"); err != nil {
		t.Fatal(err)
	}
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepo(t)
	var tk store.Task
	e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x"}, &tk)
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := e.st.GetTask(context.Background(), tk.ID)
		if got.Status == store.TaskDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("task never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	code, body := scrape(t, e.app.URL, "a-metrics-token-1234")
	for _, want := range []string{
		`zenith_console_task_runs_total{status="done"} 1`,
		`zenith_console_model_tokens_total{direction="input"} 1200`,
		`zenith_console_task_run_duration_seconds_count{status="done"} 1`,
		`zenith_console_tasks{status="queued"} 0`,
		`zenith_console_license_state{state="active"} 1`,
		`zenith_console_build_info{version=`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q (%d)", want, code)
		}
	}
	if strings.Contains(body, "divmora/demo") || strings.Contains(body, "boss@example.com") {
		t.Error("metrics name a repository or a person")
	}

	var daily struct {
		Days  int             `json:"days"`
		Stats []store.DayStat `json:"stats"`
	}
	if code := e.do(t, "GET", "/api/v1/metrics?days=7", nil, &daily); code != 200 || daily.Days != 7 || len(daily.Stats) != 1 || daily.Stats[0].Done != 1 || daily.Stats[0].InputTokens != 1200 {
		t.Errorf("daily = %d %+v", code, daily)
	}
	if code := e.do(t, "GET", "/api/v1/metrics?days=0", nil, nil); code != http.StatusBadRequest {
		t.Errorf("days=0: %d", code)
	}
	_ = e.srv.License.Install("", "")
	if code := e.do(t, "GET", "/api/v1/metrics", nil, nil); code != http.StatusPaymentRequired {
		t.Errorf("daily without the feature: %d", code)
	}
}

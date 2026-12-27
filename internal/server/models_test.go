package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func TestModelsAPI(t *testing.T) {
	e := setup(t)
	e.withRunner(t, executortest.Script{})
	e.signIn(t, "boss@example.com")
	put := func(name string, body map[string]any) int { return e.do(t, "PUT", "/api/v1/models/"+name, body, nil) }

	if code := put("qwen", map[string]any{"provider": "bedrock", "model": "qwen.q", "region": "us-east-1", "input_price": 0.5, "output_price": 1.8}); code != 200 {
		t.Fatalf("put qwen: %d", code)
	}
	for name, body := range map[string]map[string]any{
		"pasted key":   {"provider": "openai", "model": "gpt-x", "api_key": "sk-123"},
		"other secret": {"provider": "openai", "model": "gpt-x", "api_key_env": "GH_TOKEN"},
		"bad provider": {"provider": "cohere", "model": "c"},
	} {
		if code := put("x", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := put("work", map[string]any{"provider": "openai", "model": "gpt-x", "api_key_env": "ZENITH_MODEL_KEY_WORK", "base_url": "https://llm.example.com/v1/"}); code != 200 {
		t.Fatalf("put work: %d", code)
	}
	var list struct {
		Profiles []struct {
			Name    string `json:"name"`
			BaseURL string `json:"base_url"`
			KeySet  bool   `json:"key_set"`
		} `json:"profiles"`
		Default   string   `json:"default"`
		Fallback  []string `json:"fallback"`
		Providers []any    `json:"providers"`
	}
	e.do(t, "GET", "/api/v1/models", nil, &list)
	if list.Default != "qwen" || len(list.Profiles) != 2 || list.Profiles[1].BaseURL != "https://llm.example.com/v1" || list.Profiles[1].KeySet || len(list.Providers) < 10 {
		t.Errorf("models = %+v", list)
	}
	// Cache prices are optional: left out, they stay unset; 0 is a price.
	for _, c := range []struct {
		body, want string
	}{
		{`{"provider":"bedrock","model":"qwen.q","input_price":0.5,"cached_input_price":0,"cache_write_price":0.6}`, "0 0.6"},
		{`{"provider":"bedrock","model":"qwen.q","input_price":0.5,"cached_input_price":null}`, "unset unset"},
	} {
		var body, got map[string]any
		_ = json.Unmarshal([]byte(c.body), &body)
		if code := e.do(t, "PUT", "/api/v1/models/qwen", body, &got); code != 200 {
			t.Fatalf("put %s: %d", c.body, code)
		}
		show := func(k string) string {
			if v, ok := got[k]; ok {
				return fmt.Sprint(v)
			}
			return "unset"
		}
		if s := show("cached_input_price") + " " + show("cache_write_price"); s != c.want {
			t.Errorf("put %s: cache prices %q, want %q", c.body, s, c.want)
		}
	}
	if code := e.do(t, "PUT", "/api/v1/models", map[string]any{"default": "work", "fallback": []string{"qwen"}}, nil); code != 200 {
		t.Errorf("set choice: %d", code)
	}
	if code := e.do(t, "PUT", "/api/v1/models", map[string]any{"default": "nope"}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown default: %d", code)
	}
	if code := e.do(t, "DELETE", "/api/v1/models/qwen", nil, nil); code != http.StatusConflict {
		t.Errorf("delete a fallback: %d", code)
	}

	// The review of changes: on by the task's model, until an admin changes it.
	var rv struct {
		Review struct {
			Off       bool     `json:"off"`
			Model     string   `json:"model"`
			Conflicts []string `json:"conflicts"`
		} `json:"review"`
	}
	e.do(t, "GET", "/api/v1/models", nil, &rv)
	if rv.Review.Off || rv.Review.Model != "" || rv.Review.Conflicts == nil {
		t.Errorf("review = %+v", rv.Review)
	}
	if code := e.do(t, "PUT", "/api/v1/review", map[string]any{"model": "nope"}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown review model: %d", code)
	}
	put("reviewer", map[string]any{"provider": "openai", "model": "gpt-r"})
	if code := e.do(t, "PUT", "/api/v1/review", map[string]any{"model": "reviewer"}, nil); code != http.StatusOK {
		t.Errorf("set the review model: %d", code)
	}
	// "work" has another key for the same provider.
	e.do(t, "GET", "/api/v1/models", nil, &rv)
	if rv.Review.Model != "reviewer" || len(rv.Review.Conflicts) != 1 || rv.Review.Conflicts[0] != "work" {
		t.Errorf("review = %+v", rv.Review)
	}
	if code := e.do(t, "DELETE", "/api/v1/models/reviewer", nil, nil); code != http.StatusConflict {
		t.Errorf("delete the review model: %d", code)
	}

	// Tasks name a profile.
	_, repo := e.addRepo(t)
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x", "model": "missing"}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown model: %d", code)
	}
	var tk store.Task
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x", "model": "qwen"}, &tk); code != http.StatusCreated || tk.Model != "qwen" {
		t.Errorf("task with a model: %d %+v", code, tk)
	}
	// Any name a profile can be saved under starts a task.
	for _, name := range []string{"haiku-5.5", "qwen_coder", "4o-mini"} {
		if code := put(name, map[string]any{"provider": "openai", "model": "m"}); code != http.StatusOK {
			t.Errorf("put %s: %d", name, code)
		}
		if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x", "model": name}, &tk); code != http.StatusCreated || tk.Model != name {
			t.Errorf("task with model %s: %d %+v", name, code, tk)
		}
	}
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "x", "model": "Not a name"}, nil); code != http.StatusBadRequest {
		t.Errorf("malformed model: %d", code)
	}

	// Members read models, but can't change them.
	e.signIn(t, "dev@example.com")
	if code := e.do(t, "GET", "/api/v1/models", nil, nil); code != 200 {
		t.Errorf("member reads models: %d", code)
	}
	if code := put("x", map[string]any{"provider": "openai", "model": "m"}); code != http.StatusForbidden {
		t.Errorf("member puts a model: %d", code)
	}
	if code := e.do(t, "PUT", "/api/v1/review", map[string]any{"off": true}, nil); code != http.StatusForbidden {
		t.Errorf("member turns the review off: %d", code)
	}
}

func TestUsageAndBudgetsAPI(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	ctx := context.Background()
	code := 0
	for _, u := range []store.TaskUsage{{InputTokens: 1000, OutputTokens: 200, CostUSD: 0.25}, {InputTokens: 50, OutputTokens: 5, CostUSD: 0.01}} {
		tk, _ := e.st.CreateTask(ctx, store.Task{RepoPath: "acme/api", BaseBranch: "main", Prompt: "p", CreatedBy: "dev"})
		_, _ = e.st.ClaimTask(ctx, "r", "img", 0)
		_ = e.st.FinishTask(ctx, tk.ID, store.Finish{Status: store.TaskDone, ExitCode: &code, Usage: &u})
	}
	var out struct {
		Repos []struct {
			RepoPath string  `json:"repo_path"`
			Tasks    int     `json:"tasks"`
			CostUSD  float64 `json:"cost_usd"`
		} `json:"repos"`
		Budgets struct {
			Licensed  bool  `json:"licensed"`
			UsedToday int64 `json:"used_today"`
		} `json:"budgets"`
	}
	if code := e.do(t, "GET", "/api/v1/usage?days=1", nil, &out); code != 200 {
		t.Fatalf("usage: %d", code)
	}
	if len(out.Repos) != 1 || out.Repos[0].Tasks != 2 || out.Repos[0].CostUSD != 0.26 || out.Budgets.UsedToday != 1255 || out.Budgets.Licensed {
		t.Errorf("usage = %+v", out)
	}
	if code := e.do(t, "GET", "/api/v1/usage?days=0", nil, nil); code != http.StatusBadRequest {
		t.Errorf("days=0: %d", code)
	}
	var res map[string]string
	if code := e.do(t, "PUT", "/api/v1/budgets", map[string]any{"daily_token_budget": 1000}, &res); code != http.StatusPaymentRequired || res["feature"] != string(license.Budgets) {
		t.Errorf("budgets on the free core: %d %v", code, res)
	}
	if err := e.srv.License.Install(e.key.Issue(t, "enterprise", 3600e9), "env"); err != nil {
		t.Fatal(err)
	}
	if code := e.do(t, "PUT", "/api/v1/budgets", map[string]any{"daily_token_budget": 1000, "repo_daily_token_budget": 500}, nil); code != 200 {
		t.Errorf("budgets with a licence: %d", code)
	}
	if code := e.do(t, "PUT", "/api/v1/budgets", map[string]any{"daily_token_budget": -1}, nil); code != http.StatusBadRequest {
		t.Errorf("negative budget: %d", code)
	}
}

package tasks

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
)

func usageResult(seq int) []byte {
	return ev(seq, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "done", "task": "t", "model": "anthropic:claude-x,bedrock:q",
		"steps": 3, "usage": map[string]any{"input_tokens": 2_000_000, "output_tokens": 100_000, "cached_input_tokens": 1_500_000, "model_calls": 7,
			"cost": 3.45, "currency": "USD", "review": map[string]any{"input_tokens": 400_000, "output_tokens": 20_000, "model_calls": 2, "cost": 0.9, "currency": "USD"}}, "limits": map[string]any{}}})
}

func TestModelProfilesUsageAndCost(t *testing.T) {
	vars := map[string]string{"GH_TOKEN": "ghs_x", "ANTHROPIC_API_KEY": "sk-ant", "AWS_ACCESS_KEY_ID": "AKIA", "AWS_SECRET_ACCESS_KEY": "s", "AWS_REGION": "us-east-1"}
	e := setup(t, nil, vars)
	ctx := context.Background()
	e.r.Models = &models.Service{Store: e.st, Getenv: func(k string) string { return vars[k] }}
	_, _ = e.st.PutModelProfile(ctx, store.ModelProfile{Name: "claude", Provider: "anthropic", Model: "claude-x", InputPrice: 3, OutputPrice: 15, CachedInputPrice: new(0.3)})
	_, _ = e.st.PutModelProfile(ctx, store.ModelProfile{Name: "qwen", Provider: "bedrock", Model: "q", Region: "us-west-2"})
	if err := e.r.Models.SetChoice(ctx, models.Choice{Default: "qwen", Fallback: []string{"qwen"}}); err == nil {
		t.Error("the default listed again as a fallback was accepted")
	}
	if err := e.r.Models.SetChoice(ctx, models.Choice{Default: "claude", Fallback: []string{"qwen"}}); err != nil {
		t.Fatal(err)
	}
	e.fake.Default = executortest.Script{Lines: [][]byte{usageResult(1)}}
	tk := e.task(t, func(tk *store.Task) { tk.Model = "claude" })
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	call := e.fake.CallsSeen()[0]
	args := strings.Join(call.Args, " ")
	if !strings.Contains(args, "--model anthropic:claude-x,bedrock:q") || strings.Contains(args, "--max-tokens") ||
		!strings.Contains(args, "--price anthropic:claude-x=3,0.3,3,15 --price-currency USD") || strings.Count(args, "--price ") != 1 {
		t.Errorf("args = %q", args)
	}
	if call.Env["ANTHROPIC_API_KEY"] != "sk-ant" || call.Env["AWS_REGION"] != "us-west-2" || call.Env["AWS_ACCESS_KEY_ID"] != "AKIA" || call.Env["GH_TOKEN"] != "" {
		t.Errorf("env = %v", call.Env)
	}
	// The cost is zenith's: 0.5M input at $3/M, 1.5M cached at $0.3/M and 0.1M output at $15/M.
	if got.InputTokens != 2_000_000 || got.OutputTokens != 100_000 || got.CachedTokens != 1_500_000 || got.ModelCalls != 7 ||
		got.ModelSpec != "anthropic:claude-x,bedrock:q" || got.CostUSD != 3.45 ||
		got.ReviewTokens != 420_000 || got.ReviewCostUSD != 0.9 {
		t.Errorf("usage = %+v", got)
	}

	// An unknown profile fails the task before any sandbox starts.
	bad := e.task(t, func(tk *store.Task) { tk.Model = "gone" })
	e.r.Wake()
	if g := e.wait(t, bad.ID, finished); g.Status != store.TaskError || !strings.Contains(g.Error, `no model "gone"`) {
		t.Errorf("unknown model: %+v", g)
	}
}

func TestCostUSD(t *testing.T) {
	usage := func(js string) protocol.Usage {
		var u protocol.Usage
		if err := json.Unmarshal([]byte(js), &u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	for js, want := range map[string]float64{
		`{"input_tokens":5}`:                              0,
		`{"input_tokens":5,"cost":0.25,"currency":"USD"}`: 0.25,
		`{"input_tokens":5,"cost":0.25,"currency":"EUR"}`: 0,
		// No total: the second model has no prices.
		`{"input_tokens":5,"currency":"USD","models":[{"model":"a:a","cost":0.5},{"model":"b:b"},{"model":"c:c","cost":0.25}]}`: 0.75,
	} {
		if got := costUSD(usage(js)); got != want {
			t.Errorf("costUSD(%s) = %v, want %v", js, got, want)
		}
	}
}

// A plan's second run gets the prices of the checkpoint's models.
func TestResumeKeepsPrices(t *testing.T) {
	e := setup(t, nil, nil)
	ctx := context.Background()
	e.r.Models = &models.Service{Store: e.st, Getenv: func(string) string { return "" }}
	_, _ = e.st.PutModelProfile(ctx, store.ModelProfile{Name: "a", Provider: "openai", Model: "a", InputPrice: 1, OutputPrice: 2})
	_, _ = e.st.PutModelProfile(ctx, store.ModelProfile{Name: "b", Provider: "bedrock", Model: "b", InputPrice: 3, OutputPrice: 4, CachedInputPrice: new(0.5)})
	for _, action := range []string{store.ResumeApprove, store.ResumeFeedback} {
		tk := store.Task{ResumeAction: action, ResumeText: "x"}
		m, err := e.r.model(ctx, tk, "openai:a,bedrock:b")
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Join(e.r.zenithArgs(tk, m, 0, time.Minute), " ")
		if !strings.Contains(args, "--price openai:a=1,1,1,2 --price bedrock:b=3,0.5,3,4 --price-currency USD") || strings.Contains(args, "--model") {
			t.Errorf("%s args = %q", action, args)
		}
	}
}

// zenith doesn't start when the key of any model in the checkpoint's chain is
// missing.
func TestResumeKeepsKeys(t *testing.T) {
	ctx := context.Background()
	vars := map[string]string{"ZENITH_MODEL_KEY_LOCAL": "k-local", "ANTHROPIC_API_KEY": "k-claude", "OPENAI_API_KEY": "k-openai",
		"ZENITH_MODEL_KEY_OTHER": "k-other"}
	local := store.ModelProfile{Name: "local", Provider: "openai-compatible", Model: "l", APIKeyEnv: "ZENITH_MODEL_KEY_LOCAL", BaseURL: "https://llm.example.com/v1"}
	claude := store.ModelProfile{Name: "claude", Provider: "anthropic", Model: "c"}
	gpt := store.ModelProfile{Name: "gpt", Provider: "openai", Model: "g"}
	localEnv := map[string]string{"OPENAI_COMPATIBLE_API_KEY": "k-local", "OPENAI_COMPATIBLE_BASE_URL": "https://llm.example.com/v1"}
	with := func(env map[string]string, k, v string) map[string]string {
		env = maps.Clone(env)
		env[k] = v
		return env
	}
	for name, c := range map[string]struct {
		profiles []store.ModelProfile
		def      string
		chain    string
		want     map[string]string
	}{
		"two providers":    {[]store.ModelProfile{local, claude, gpt}, "gpt", "openai-compatible:l,anthropic:c", with(localEnv, "ANTHROPIC_API_KEY", "k-claude")},
		"fallback is gone": {[]store.ModelProfile{local, gpt}, "gpt", "openai-compatible:l,anthropic:c", localEnv},
		// The default model's variables stand in for the missing profile's.
		"first is gone": {[]store.ModelProfile{claude, gpt}, "gpt", "openai:old,anthropic:c",
			map[string]string{"OPENAI_API_KEY": "k-openai", "ANTHROPIC_API_KEY": "k-claude"}},
		// A key never goes to another profile's endpoint.
		"changed since": {[]store.ModelProfile{local, {Name: "other", Provider: "openai-compatible", Model: "o", APIKeyEnv: "ZENITH_MODEL_KEY_OTHER"}}, "local",
			"openai-compatible:l,openai-compatible:o", localEnv},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, nil, nil)
			e.r.Models = &models.Service{Store: e.st, Getenv: func(k string) string { return vars[k] }}
			for _, p := range c.profiles {
				if _, err := e.st.PutModelProfile(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.r.Models.SetChoice(ctx, models.Choice{Default: c.def}); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{store.ResumeApprove, store.ResumeFeedback} {
				m, err := e.r.model(ctx, store.Task{ResumeAction: action}, c.chain)
				if err != nil {
					t.Fatal(err)
				}
				if !maps.Equal(m.Env, c.want) {
					t.Errorf("%s: env = %v, want %v", action, m.Env, c.want)
				}
			}
		})
	}
}

func TestDailyBudgets(t *testing.T) {
	lic, _ := licensetest.Plan(t, "enterprise")
	e := setup(t, lic, nil)
	ctx := context.Background()
	if err := SaveBudgets(ctx, e.st, Budgets{DailyTokens: 3_000_000, RepoDailyTokens: 2_500_000}); err != nil {
		t.Fatal(err)
	}
	e.fake.Default = executortest.Script{Lines: [][]byte{usageResult(1)}}
	first := e.task(t, nil)
	e.start(t)
	e.wait(t, first.ID, finished)
	// The repository used 2.1M of its 2.5M today: the next task gets the 0.4M left,
	// a quarter of it for the review.
	second := e.task(t, nil)
	e.r.Wake()
	e.wait(t, second.ID, finished)
	calls := e.fake.CallsSeen()
	if i := slices.Index(calls[0].Args, "--max-tokens"); i < 0 || calls[0].Args[i+1] != "2000000" {
		t.Errorf("first task's limit: %q", calls[0].Args)
	}
	if i := slices.Index(calls[1].Args, "--max-tokens"); i < 0 || calls[1].Args[i+1] != "300000" {
		t.Errorf("second task's limit: %q", calls[1].Args)
	}
	// Now 4.2M are used: over both budgets, the third task doesn't start.
	third := e.task(t, nil)
	e.r.Wake()
	got := e.wait(t, third.ID, finished)
	if got.Status != store.TaskError || !strings.Contains(got.Error, "daily token budget for all repositories is used up") {
		t.Errorf("third task = %s %q", got.Status, got.Error)
	}
	if len(e.fake.CallsSeen()) != 2 {
		t.Error("a task over budget started a sandbox")
	}
	// Without the budgets feature they don't apply.
	e2 := setup(t, nil, nil)
	_ = SaveBudgets(ctx, e2.st, Budgets{DailyTokens: 1})
	if left, why := e2.r.budget(ctx, store.Task{RepoPath: "x"}); left != 0 || why != "" {
		t.Errorf("free core budget = %d %q", left, why)
	}
	if Today(time.Date(2026, 12, 13, 23, 59, 0, 0, time.FixedZone("IST", 19800))) != time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC) {
		t.Error("Today")
	}
}

type usageSum struct {
	mu   sync.Mutex
	runs int
	store.TaskUsage
}

func (s *usageSum) TaskFinished(_ string, _ time.Duration, u *store.TaskUsage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs++
	if u != nil {
		s.InputTokens += u.InputTokens
		s.OutputTokens += u.OutputTokens
		s.CostUSD += u.CostUSD
	}
}
func (*usageSum) Published(bool)   {}
func (*usageSum) ScheduleRun(bool) {}

// zenith counts the whole task on every run: the observer must not hear the
// usage of earlier runs again after feedback on the plan or its approval.
func TestObserverCountsEachRunOnce(t *testing.T) {
	e := setup(t, nil, nil)
	sum := &usageSum{}
	e.r.Observer = sum
	result := func(status string, in, out int, cost float64) executortest.Script {
		return executortest.Script{Lines: [][]byte{ev(1, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": status, "task": "t",
			"model": "m", "base_sha": "b", "usage": map[string]any{"input_tokens": in, "output_tokens": out, "model_calls": 1, "cost": cost, "currency": "USD"}}})},
			Files: map[string][]byte{"checkpoint.json": []byte(`{"v":1,"base_sha":"b","model":"m"}`)}}
	}
	runs := []executortest.Script{result("awaiting_approval", 1000, 100, 0.5), result("awaiting_approval", 1200, 110, 0.625), result("done", 1500, 120, 0.75)}
	n := 0
	e.fake.Script = func(executor.Job) executortest.Script { n++; return runs[n-1] }
	tk := e.task(t, func(tk *store.Task) { tk.ApprovePlan = true })
	e.start(t)
	// The observer hears after the store.
	heard := func(runs int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			sum.mu.Lock()
			got := sum.runs
			sum.mu.Unlock()
			if got >= runs {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the observer heard of %d runs, want %d", got, runs)
			}
		}
	}
	heard(1)
	for i, action := range []string{store.ResumeFeedback, store.ResumeApprove} {
		if _, err := e.st.RequestResume(context.Background(), tk.ID, action, "x", "lead"); err != nil {
			t.Fatal(err)
		}
		e.r.Wake()
		heard(i + 2)
	}
	got, err := e.st.GetTask(context.Background(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	sum.mu.Lock()
	defer sum.mu.Unlock()
	if got.Status != store.TaskDone || got.InputTokens != 1500 || sum.InputTokens != 1500 || sum.OutputTokens != 120 || sum.CostUSD != 0.75 {
		t.Errorf("task is %s with %d input tokens; the observer counted %+v", got.Status, got.InputTokens, sum.TaskUsage)
	}
}

package tasks

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
)

func usageResult(seq int) []byte {
	return ev(seq, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "done", "task": "t", "model": "anthropic:claude-x,bedrock:q",
		"steps": 3, "usage": map[string]any{"input_tokens": 2_000_000, "output_tokens": 100_000, "cached_input_tokens": 1_500_000, "model_calls": 7}, "limits": map[string]any{}}})
}

func TestModelProfilesUsageAndCost(t *testing.T) {
	vars := map[string]string{"GH_TOKEN": "ghs_x", "ANTHROPIC_API_KEY": "sk-ant", "AWS_ACCESS_KEY_ID": "AKIA", "AWS_SECRET_ACCESS_KEY": "s", "AWS_REGION": "us-east-1"}
	e := setup(t, nil, vars)
	ctx := context.Background()
	e.r.Models = &models.Service{Store: e.st, Getenv: func(k string) string { return vars[k] }}
	_, _ = e.st.PutModelProfile(ctx, store.ModelProfile{Name: "claude", Provider: "anthropic", Model: "claude-x", InputPrice: 3, OutputPrice: 15})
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
	if !strings.Contains(args, "--model anthropic:claude-x,bedrock:q") || strings.Contains(args, "--max-tokens") {
		t.Errorf("args = %q", args)
	}
	if call.Env["ANTHROPIC_API_KEY"] != "sk-ant" || call.Env["AWS_REGION"] != "us-west-2" || call.Env["AWS_ACCESS_KEY_ID"] != "AKIA" || call.Env["GH_TOKEN"] != "" {
		t.Errorf("env = %v", call.Env)
	}
	// 2M input at $3/M + 0.1M output at $15/M = $7.50, priced by the profile that ran it.
	if got.InputTokens != 2_000_000 || got.OutputTokens != 100_000 || got.CachedTokens != 1_500_000 || got.ModelCalls != 7 ||
		got.ModelSpec != "anthropic:claude-x,bedrock:q" || got.CostUSD != 7.5 {
		t.Errorf("usage = %+v", got)
	}

	// An unknown profile fails the task before any sandbox starts.
	bad := e.task(t, func(tk *store.Task) { tk.Model = "gone" })
	e.r.Wake()
	if g := e.wait(t, bad.ID, finished); g.Status != store.TaskError || !strings.Contains(g.Error, `no model "gone"`) {
		t.Errorf("unknown model: %+v", g)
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
	// The repository used 2.1M of its 2.5M today: the next task gets the 0.4M left.
	second := e.task(t, nil)
	e.r.Wake()
	e.wait(t, second.ID, finished)
	calls := e.fake.CallsSeen()
	if i := slices.Index(calls[0].Args, "--max-tokens"); i < 0 || calls[0].Args[i+1] != "2500000" {
		t.Errorf("first task's limit: %q", calls[0].Args)
	}
	if i := slices.Index(calls[1].Args, "--max-tokens"); i < 0 || calls[1].Args[i+1] != "400000" {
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

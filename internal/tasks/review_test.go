package tasks

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
)

// A task and its review together stay within what is left of the budget.
func TestReviewIsPartOfTheBudget(t *testing.T) {
	for left, want := range map[int64][2]int64{ // the agent's tokens and the review's
		10_000_000: {9_500_000, 500_000},
		400_000:    {300_000, 100_000},
		2:          {1, 1},
	} {
		agent, args := review{applies: true}.args(left)
		if agent != want[0] || !slices.Equal(args, []string{"--max-review-tokens", strconv.FormatInt(want[1], 10)}) {
			t.Errorf("%d left: agent %d, review %q; want %v", left, agent, args, want)
		}
	}
	for name, v := range map[string]review{"no review": {}, "off": {applies: true, off: true}} {
		if agent, args := v.args(400_000); agent != 400_000 || slices.Contains(args, "--max-review-tokens") {
			t.Errorf("%s: agent %d, args %q", name, agent, args)
		}
	}
	if agent, args := (review{applies: true}).args(0); agent != 0 || len(args) != 0 {
		t.Errorf("without a budget: agent %d, args %q", agent, args)
	}
}

func TestReviewSetting(t *testing.T) {
	ctx := context.Background()
	vars := map[string]string{"OPENAI_API_KEY": "sk-openai", "ANTHROPIC_API_KEY": "sk-ant", "ZENITH_MODEL_KEY_B": "sk-b"}
	e := setup(t, nil, vars)
	ms := &models.Service{Store: e.st, Getenv: func(k string) string { return vars[k] }}
	e.r.Models = ms
	for _, p := range []store.ModelProfile{
		{Name: "gpt", Provider: "openai", Model: "gpt-x", InputPrice: 1, OutputPrice: 2},
		{Name: "claude", Provider: "anthropic", Model: "claude-x", InputPrice: 3, OutputPrice: 15},
		{Name: "other-openai", Provider: "openai", Model: "gpt-y", APIKeyEnv: "ZENITH_MODEL_KEY_B"},
	} {
		if _, err := e.st.PutModelProfile(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := ms.SetChoice(ctx, models.Choice{Default: "gpt"}); err != nil {
		t.Fatal(err)
	}
	run := func(c models.ReviewChoice, tk store.Task, planSpec string) (string, map[string]string) {
		t.Helper()
		if err := ms.SetReview(ctx, c); err != nil {
			t.Fatal(err)
		}
		m, err := e.r.model(ctx, tk, planSpec)
		if err != nil {
			t.Fatal(err)
		}
		v, err := e.r.review(ctx, tk, &m)
		if err != nil {
			t.Fatal(err)
		}
		_, args := v.args(0)
		return strings.Join(append(e.r.zenithArgs(tk, m, 0, 1), args...), " "), m.Env
	}
	claude := models.ReviewChoice{Model: "claude"}

	args, env := run(models.ReviewChoice{}, store.Task{}, "")
	if strings.Contains(args, "review") || env["ANTHROPIC_API_KEY"] != "" {
		t.Errorf("by default: %q %v", args, env)
	}
	if args, _ = run(models.ReviewChoice{Off: true, Model: "claude"}, store.Task{}, ""); !strings.HasSuffix(args, "--no-review") || strings.Contains(args, "anthropic") {
		t.Errorf("off: %q", args)
	}
	// The review model comes with its key and prices, also when a plan is approved.
	for name, tk := range map[string]store.Task{"run": {}, "revise": {Kind: store.KindRevise}, "approve": {ApprovePlan: true, ResumeAction: store.ResumeApprove}} {
		plan := ""
		if tk.ResumeAction != "" {
			plan = "openai:gpt-x"
		}
		args, env = run(claude, tk, plan)
		if !strings.Contains(args, "--review-model anthropic:claude-x") || !strings.Contains(args, "--price openai:gpt-x=1,1,1,2 --price anthropic:claude-x=3,3,3,15") ||
			env["ANTHROPIC_API_KEY"] != "sk-ant" || env["OPENAI_API_KEY"] != "sk-openai" {
			t.Errorf("%s: %q %v", name, args, env)
		}
	}
	// Runs that end without a change have no review.
	for name, tk := range map[string]store.Task{"scan": {Kind: store.KindScan}, "plan": {ApprovePlan: true}, "feedback": {ApprovePlan: true, ResumeAction: store.ResumeFeedback}} {
		if args, env = run(claude, tk, ""); strings.Contains(args, "review") || env["ANTHROPIC_API_KEY"] != "" {
			t.Errorf("%s: %q %v", name, args, env)
		}
	}
	// A review model with another key for the task's provider must not
	// replace the task's.
	if args, env = run(models.ReviewChoice{Model: "other-openai"}, store.Task{}, ""); strings.Contains(args, "review") || env["OPENAI_API_KEY"] != "sk-openai" {
		t.Errorf("conflict: %q %v", args, env)
	}
	if got, err := ms.ReviewConflicts(ctx, models.ReviewChoice{Model: "other-openai"}); err != nil || !slices.Equal(got, []string{"gpt"}) {
		t.Errorf("conflicts = %q, %v", got, err)
	}
	if err := ms.SetReview(ctx, models.ReviewChoice{Model: "gone"}); err == nil {
		t.Error("an unknown review model was accepted")
	}
}

// An image older than the review refuses its flags: the task runs without.
func TestReviewWithAnOldImage(t *testing.T) {
	lic, _ := licensetest.Plan(t, "enterprise")
	e := setup(t, lic, nil)
	if err := SaveBudgets(context.Background(), e.st, Budgets{DailyTokens: 400_000}); err != nil {
		t.Fatal(err)
	}
	e.fake.Default = executortest.Script{
		Zenith: func(args []string) executortest.Script {
			if slices.Contains(args, "--max-review-tokens") {
				return executortest.Script{ExitCode: 2, Logs: "flag provided but not defined: -max-review-tokens\nUsage: zenith run\n  -workspace string"}
			}
			return executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}
		},
	}
	tk := e.task(t, nil)
	e.start(t)
	if got := e.wait(t, tk.ID, finished); got.Status != store.TaskDone {
		t.Errorf("task = %s %q", got.Status, got.Error)
	}
	calls := e.fake.CallsSeen()
	if len(calls) != 2 {
		t.Fatalf("zenith ran %d times", len(calls))
	}
	// Without a review the agent gets all that is left.
	if i := slices.Index(calls[1].Args, "--max-tokens"); i < 0 || calls[1].Args[i+1] != "400000" {
		t.Errorf("second run: %q", calls[1].Args)
	}
}

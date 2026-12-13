package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/store"
)

// Budgets are daily token budgets (UTC days), as in code-review-console:
// one for all repositories together and one for each repository. 0 means
// no budget. They need the budgets licence feature.
type Budgets struct {
	DailyTokens     int64 `json:"daily_token_budget"`
	RepoDailyTokens int64 `json:"repo_daily_token_budget"`
}

// BudgetsKey is the settings row holding the Budgets.
const BudgetsKey = "budgets"

// LoadBudgets reads the budgets (zero when never set).
func LoadBudgets(ctx context.Context, st store.Store) (Budgets, error) {
	var b Budgets
	v, err := st.GetSetting(ctx, BudgetsKey)
	if errors.Is(err, store.ErrNotFound) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	return b, json.Unmarshal([]byte(v), &b)
}

// SaveBudgets stores the budgets.
func SaveBudgets(ctx context.Context, st store.Store, b Budgets) error {
	if b.DailyTokens < 0 || b.RepoDailyTokens < 0 {
		return errors.New("budgets cannot be negative")
	}
	data, _ := json.Marshal(b)
	return st.SetSetting(ctx, BudgetsKey, string(data))
}

// Today is the start of the current UTC day.
func Today(now time.Time) time.Time {
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// budget returns the tokens a task may still use today (0 = no limit), or
// why it may not start. Reading usage failing lets the task run, as in
// code-review-console: a metrics error should not stop work.
func (r *Runner) budget(ctx context.Context, t store.Task) (int64, string) {
	if !r.Lic.Has(license.Budgets) {
		return 0, ""
	}
	b, err := LoadBudgets(ctx, r.Store)
	if err != nil {
		r.Log.Warn("read budgets", "error", err)
		return 0, ""
	}
	since := Today(r.Now())
	var left int64
	check := func(budget int64, repo, what string) string {
		if budget <= 0 {
			return ""
		}
		used, err := r.Store.TokensUsed(ctx, since, repo)
		if err != nil {
			r.Log.Warn("read token usage", "error", err)
			return ""
		}
		if used >= budget {
			return fmt.Sprintf("the daily token budget %s is used up (%d of %d tokens today, UTC)", what, used, budget)
		}
		if rest := budget - used; left == 0 || rest < left {
			left = rest
		}
		return ""
	}
	if why := check(b.DailyTokens, "", "for all repositories"); why != "" {
		return 0, why
	}
	if why := check(b.RepoDailyTokens, t.RepoPath, "for "+t.RepoPath); why != "" {
		return 0, why
	}
	return left, ""
}

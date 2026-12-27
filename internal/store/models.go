package store

import (
	"context"
	"time"
)

// ModelProfile is a model tasks can run with. The key is never stored:
// APIKeyEnv names the console's environment variable that holds it.
type ModelProfile struct {
	Name        string  `json:"name"`
	Provider    string  `json:"provider"`
	Model       string  `json:"model"`
	APIKeyEnv   string  `json:"api_key_env,omitempty"`
	BaseURL     string  `json:"base_url,omitempty"`
	Region      string  `json:"region,omitempty"`
	InputPrice  float64 `json:"input_price"`  // USD per million input tokens
	OutputPrice float64 `json:"output_price"` // USD per million output tokens
	// Prices of input tokens read from and written to a prompt cache, in
	// USD per million; nil = the input price.
	CachedInputPrice *float64  `json:"cached_input_price,omitempty"`
	CacheWritePrice  *float64  `json:"cache_write_price,omitempty"`
	CreatedBy        string    `json:"created_by"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Spec is the zenith model spec, provider:model.
func (p ModelProfile) Spec() string { return p.Provider + ":" + p.Model }

// TaskUsage is what a task's model calls used, over all its runs.
type TaskUsage struct {
	ModelSpec    string
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
	ModelCalls   int
	CostUSD      float64
	// The review's part of the tokens and the cost above.
	ReviewTokens  int64
	ReviewCostUSD float64
}

// RepoUsage sums usage for one repository.
type RepoUsage struct {
	RepoPath     string  `json:"repo_path"`
	Tasks        int     `json:"tasks"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	// The part that reviewing the changes used.
	ReviewTokens  int64   `json:"review_tokens"`
	ReviewCostUSD float64 `json:"review_cost_usd"`
}

// DayStat sums the tasks that finished on one UTC day.
type DayStat struct {
	Day          time.Time `json:"day"`
	Tasks        int       `json:"tasks"`
	Done         int       `json:"done"`
	Failed       int       `json:"failed"` // failed, budget_exceeded, usage_error, error
	Cancelled    int       `json:"cancelled"`
	Plans        int       `json:"plans"` // stopped for plan review
	Published    int       `json:"published"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	CostUSD      float64   `json:"cost_usd"`
	// AvgSeconds is the mean run time of the day's tasks that started.
	AvgSeconds float64 `json:"avg_seconds"`
}

// ModelStore keeps model profiles and usage.
type ModelStore interface {
	ListModelProfiles(ctx context.Context) ([]ModelProfile, error)
	GetModelProfile(ctx context.Context, name string) (ModelProfile, error)
	// PutModelProfile creates or replaces the profile with p.Name.
	PutModelProfile(ctx context.Context, p ModelProfile) (ModelProfile, error)
	DeleteModelProfile(ctx context.Context, name string) error

	// TokensUsed sums input and output tokens of tasks finished since t,
	// for one repository ("" = all).
	TokensUsed(ctx context.Context, since time.Time, repoPath string) (int64, error)
	// UsageByRepo sums usage of tasks finished since t, per repository,
	// most expensive first.
	UsageByRepo(ctx context.Context, since time.Time) ([]RepoUsage, error)
	// DailyStats sums tasks finished since t per UTC day, oldest first;
	// days without tasks are left out.
	DailyStats(ctx context.Context, since time.Time) ([]DayStat, error)
	// CountTasks counts tasks by status.
	CountTasks(ctx context.Context) (map[string]int, error)
}

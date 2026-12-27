package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrInUse is returned when deleting a record others depend on.
var ErrInUse = errors.New("store: in use")

// Code host platforms.
const (
	PlatformGitHub = "github"
	PlatformGitLab = "gitlab"
)

// Host is a code host connection. The token is never stored: TokenEnv
// names the console's environment variable that holds it.
type Host struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	BaseURL  string `json:"base_url"`          // web URL, e.g. https://github.com
	APIURL   string `json:"api_url,omitempty"` // API base when zenith can't derive it from BaseURL
	TokenEnv string `json:"token_env"`
	// WebhookSecretEnv names the console's environment variable holding the
	// webhook secret; "" means the host's webhook is off.
	WebhookSecretEnv string    `json:"webhook_secret_env,omitempty"`
	CreatedBy        string    `json:"created_by"`
	CreatedAt        time.Time `json:"created_at"`
}

// Repo is a repository tasks may run on (the allowlist).
type Repo struct {
	ID            string    `json:"id"`
	HostID        string    `json:"host_id"`
	Path          string    `json:"path"` // owner/name, or group/subgroup/name on GitLab
	DefaultBranch string    `json:"default_branch"`
	CreatedBy     string    `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
	RepoSettings
	// Environment has its own API: a setup script would bloat the list.
	Environment RepoEnvironment `json:"-"`
}

// RepoSettings are a repository's options. All are off by default.
type RepoSettings struct {
	// FixCI: when CI fails on a pull request the console opened, a task
	// tries to fix it.
	FixCI bool `json:"fix_ci"`
	// AllReviewComments: every review comment on the code of a pull request
	// the console opened starts a task, not only those with /zenith.
	AllReviewComments bool `json:"all_review_comments"`
}

// Task statuses. done, failed, budget_exceeded, awaiting_approval and
// usage_error come from zenith's result; the others are the console's.
const (
	TaskQueued           = "queued"
	TaskRunning          = "running"
	TaskDone             = "done"
	TaskFailed           = "failed"
	TaskBudgetExceeded   = "budget_exceeded"
	TaskAwaitingApproval = "awaiting_approval"
	TaskUsageError       = "usage_error"
	TaskCancelled        = "cancelled"
	TaskError            = "error" // the console or the sandbox failed, not the agent
)

// Finished reports whether a task in status s will not run again.
func Finished(s string) bool { return s != TaskQueued && s != TaskRunning }

// Task is one request to the agent.
type Task struct {
	ID         string `json:"id"`
	RepoID     string `json:"repo_id,omitempty"` // empty after the repository was removed
	HostID     string `json:"host_id,omitempty"`
	RepoPath   string `json:"repo_path"` // kept when the repository is removed
	BaseBranch string `json:"base_branch"`
	// Kind is "" (change the code), "scan" (look for problems), "revise"
	// (add a commit to a pull request) or "setup" (only prepare the environment).
	Kind    string `json:"kind,omitempty"`
	Prompt  string `json:"task"`
	Persona string `json:"persona,omitempty"`
	Model   string `json:"model,omitempty"`
	// ApprovePlan: the agent proposes a plan first and waits for approval.
	ApprovePlan bool `json:"approve_plan,omitempty"`
	// MaxTokens is the most tokens the task may use (0 = zenith's default).
	MaxTokens int64 `json:"max_tokens,omitempty"`
	// FindingID is the finding the task was started from.
	FindingID string `json:"finding_id,omitempty"`
	// PullRequestID is the pull request a revise task works on.
	PullRequestID string `json:"pull_request_id,omitempty"`
	// Source is where the task came from: "" (the console), "issue",
	// "schedule", "finding", "review" or "ci".
	// Issue tasks report back on IssueNumber; ProjectID is GitLab's
	// numeric project ID for its API.
	Source string `json:"source,omitempty"`
	// Usage over all of the task's runs (zenith's own count).
	ModelSpec    string  `json:"model_spec,omitempty"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CachedTokens int64   `json:"cached_tokens"`
	ModelCalls   int     `json:"model_calls"`
	CostUSD      float64 `json:"cost_usd"`
	// The part of it that reviewing the change used.
	ReviewTokens  int64   `json:"review_tokens,omitempty"`
	ReviewCostUSD float64 `json:"review_cost_usd,omitempty"`
	IssueNumber   int     `json:"issue_number,omitempty"`
	IssueURL      string  `json:"issue_url,omitempty"`
	ProjectID     string  `json:"-"`

	Status          string     `json:"status"`
	ExitCode        *int       `json:"exit_code,omitempty"`
	Error           string     `json:"error,omitempty"`
	CreatedBy       string     `json:"created_by"`
	CreatedAt       time.Time  `json:"created_at"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	HeartbeatAt     *time.Time `json:"-"`
	Runner          string     `json:"-"`
	StartAfter      *time.Time `json:"-"` // ClaimTask leaves it queued until then
	CancelRequested bool       `json:"cancel_requested,omitempty"`
	CancelledBy     string     `json:"cancelled_by,omitempty"`

	Image         string          `json:"image,omitempty"`
	Result        json.RawMessage `json:"result,omitempty"` // zenith's result
	Branch        string          `json:"branch,omitempty"`
	CommitSHA     string          `json:"commit_sha,omitempty"`
	DiffTruncated bool            `json:"diff_truncated,omitempty"`
	HasDiff       bool            `json:"has_diff"`
	HasBundle     bool            `json:"has_bundle"`
	HasCheckpoint bool            `json:"has_checkpoint"`

	// ResumeAction is set while a task waits to continue after plan
	// review: "approve" (ResumeText is the note) or "feedback".
	ResumeAction string `json:"resume_action,omitempty"`
	ResumeText   string `json:"resume_text,omitempty"`
	ResumedBy    string `json:"resumed_by,omitempty"`

	// Publishing: PublishState is "", "running", "done" or "failed".
	PublishState     string     `json:"publish_state,omitempty"`
	PublishError     string     `json:"publish_error,omitempty"`
	PublishStartedAt *time.Time `json:"-"`
	PRURL            string     `json:"pr_url,omitempty"`
	PRNumber         int        `json:"pr_number,omitempty"`
	PRDraft          bool       `json:"pr_draft,omitempty"`
	PublishedBy      string     `json:"published_by,omitempty"`
	PublishedAt      *time.Time `json:"published_at,omitempty"`
}

// SourceIssue marks a task started from an issue (label or comment).
const SourceIssue = "issue"

// Resume actions.
const (
	ResumeApprove  = "approve"
	ResumeFeedback = "feedback"
)

// Publish states.
const (
	PublishRunning = "running"
	PublishDone    = "done"
	PublishFailed  = "failed"
)

// ErrConflict is returned when a task is not in the state an action needs.
var ErrConflict = errors.New("store: conflict")

// PublishOutcome is what publishing produced.
type PublishOutcome struct {
	URL    string
	Number int
	Draft  bool
	Error  string // set when publishing failed
}

// Finish is what a finished run records.
type Finish struct {
	Status        string
	ExitCode      *int
	Error         string
	Result        json.RawMessage
	Branch        string
	CommitSHA     string
	Diff          string
	DiffTruncated bool
	Bundle        []byte
	// Checkpoint is zenith's plan checkpoint (awaiting_approval); it
	// replaces the stored one. Nil keeps it.
	Checkpoint []byte
	// Usage replaces the task's usage (zenith reports it over the whole
	// task, earlier runs included). Nil keeps it.
	Usage *TaskUsage
	// Publish marks the task as publishing in the same step, so nothing else
	// starts on its pull request in between. The caller then publishes it.
	Publish bool
}

// TaskEvent is one zenith event, as zenith wrote it.
type TaskEvent struct {
	Seq  int             `json:"seq"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// TaskStore keeps hosts, repositories, tasks and their events.
type TaskStore interface {
	CreateHost(ctx context.Context, h Host) (Host, error)
	GetHost(ctx context.Context, id string) (Host, error)
	ListHosts(ctx context.Context) ([]Host, error)
	// DeleteHost returns ErrInUse while repositories use the host.
	DeleteHost(ctx context.Context, id string) error

	// CreateRepo returns ErrInUse when the host already has that path.
	CreateRepo(ctx context.Context, r Repo) (Repo, error)
	GetRepo(ctx context.Context, id string) (Repo, error)
	ListRepos(ctx context.Context) ([]Repo, error)
	// UpdateRepo replaces the repository's settings.
	UpdateRepo(ctx context.Context, id string, s RepoSettings) (Repo, error)
	// SetRepoEnvironment replaces the repository's environment.
	SetRepoEnvironment(ctx context.Context, id string, e RepoEnvironment) (Repo, error)
	// DeleteRepo keeps the repository's tasks (their repo_id is cleared).
	DeleteRepo(ctx context.Context, id string) error

	CreateTask(ctx context.Context, t Task) (Task, error)
	GetTask(ctx context.Context, id string) (Task, error)
	// ListTasks returns tasks newest first, only those of repoIDs when any
	// are given.
	ListTasks(ctx context.Context, limit, offset int, repoIDs ...string) ([]Task, error)
	// ClaimTask marks the oldest queued task running for runner, in its
	// repository's image or else in image, and
	// returns it, or nil when none is queued or limit tasks already run
	// (limit 0 = no limit). A task waits while another one works on the same
	// pull request.
	ClaimTask(ctx context.Context, runner, image string, limit int) (*Task, error)
	// Heartbeat records that a running task is alive and reports whether
	// someone asked to cancel it.
	Heartbeat(ctx context.Context, id string) (cancel bool, err error)
	// RequestCancel cancels a queued task at once, or asks the runner of a
	// running one to stop it. Finished tasks are returned unchanged.
	RequestCancel(ctx context.Context, id, by string) (Task, error)
	// FinishTask records the outcome of a running task.
	FinishTask(ctx context.Context, id string, f Finish) error
	// FailStaleTasks ends running tasks whose heartbeat is older than
	// before (their console stopped) and says how many.
	FailStaleTasks(ctx context.Context, before time.Time) (int, error)
	// DeleteTasksBefore removes finished tasks created before t (history
	// retention) and says how many.
	DeleteTasksBefore(ctx context.Context, t time.Time) (int, error)
	// TaskDiff returns the stored diff.
	TaskDiff(ctx context.Context, id string) (string, error)
	// TaskBundle returns the stored git bundle.
	TaskBundle(ctx context.Context, id string) ([]byte, error)
	// TaskCheckpoint returns the stored plan checkpoint.
	TaskCheckpoint(ctx context.Context, id string) ([]byte, error)
	// RequestResume queues a task awaiting plan approval to continue with
	// action ("approve" or "feedback") and text. ErrConflict when the task
	// is not awaiting approval.
	RequestResume(ctx context.Context, id, action, text, by string) (Task, error)
	// StartPublish marks a finished task as publishing. ErrConflict when it
	// is already publishing or published, or has no commit to publish.
	StartPublish(ctx context.Context, id, by string, draft bool) (Task, error)
	// FinishPublish records the outcome of publishing, and the pull request
	// when the task opened one.
	FinishPublish(ctx context.Context, id string, o PublishOutcome) error
	// FailStalePublishes ends publishing that started before t (its
	// console stopped) and says how many.
	FailStalePublishes(ctx context.Context, before time.Time) (int, error)

	// AddEvent stores an event; a repeated seq is ignored.
	AddEvent(ctx context.Context, taskID string, e TaskEvent) error
	// ListEvents returns up to limit events with seq > after, in order.
	ListEvents(ctx context.Context, taskID string, after, limit int) ([]TaskEvent, error)
	// LastEventSeq returns the highest stored seq (0 when none).
	LastEventSeq(ctx context.Context, taskID string) (int, error)

	// FindRepo returns the allowed repository with path on the host.
	FindRepo(ctx context.Context, hostID, path string) (Repo, error)
	// NewDelivery records a webhook delivery and reports whether it is new.
	NewDelivery(ctx context.Context, hostID, deliveryID string) (bool, error)
	// DeleteDeliveriesBefore forgets deliveries received before t.
	DeleteDeliveriesBefore(ctx context.Context, t time.Time) (int, error)
}

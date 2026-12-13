package store

import (
	"context"
	"time"
)

// Schedule starts a task on a repository at times given by a cron
// expression (UTC), for example a persona every night.
type Schedule struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	RepoID      string     `json:"repo_id"`
	Cron        string     `json:"cron"`
	Prompt      string     `json:"task,omitempty"`
	Persona     string     `json:"persona,omitempty"`
	Model       string     `json:"model,omitempty"`
	ApprovePlan bool       `json:"approve_plan,omitempty"`
	Enabled     bool       `json:"enabled"`
	NextRunAt   *time.Time `json:"next_run_at,omitempty"`
	LastRunAt   *time.Time `json:"last_run_at,omitempty"`
	LastTaskID  string     `json:"last_task_id,omitempty"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
}

// SourceSchedule marks a task a schedule started.
const SourceSchedule = "schedule"

// ScheduleStore keeps schedules.
type ScheduleStore interface {
	CreateSchedule(ctx context.Context, s Schedule) (Schedule, error)
	GetSchedule(ctx context.Context, id string) (Schedule, error)
	ListSchedules(ctx context.Context) ([]Schedule, error)
	// UpdateSchedule replaces the editable fields and NextRunAt.
	UpdateSchedule(ctx context.Context, s Schedule) (Schedule, error)
	DeleteSchedule(ctx context.Context, id string) error
	// ClaimDueSchedule takes one enabled schedule whose next run is at or
	// before now, moves its next run to next(schedule) and its last run to
	// now, and returns it; nil when none is due. Instances sharing the
	// database never take the same run.
	ClaimDueSchedule(ctx context.Context, now time.Time, next func(Schedule) *time.Time) (*Schedule, error)
	// SetScheduleTask records the task a run started.
	SetScheduleTask(ctx context.Context, id, taskID string) error
}

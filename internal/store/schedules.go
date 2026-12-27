package store

import (
	"context"
	"time"
)

// Schedule starts a task on a repository at times given by a cron
// expression (UTC), for example a persona every night. One of kind "scan"
// looks for problems instead: each run is one persona on one area, in turn.
type Schedule struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	RepoID string `json:"repo_id"`
	Cron   string `json:"cron"`
	Kind   string `json:"kind,omitempty"` // "" or KindScan; it never changes
	// Personas (empty = problems of every kind), Areas (paths, empty = the
	// whole repository) and MaxTokens (per scan) are for scans, which leave
	// Persona and ApprovePlan unset.
	Personas    []string   `json:"personas,omitempty"`
	Areas       []string   `json:"areas,omitempty"`
	MaxTokens   int64      `json:"max_tokens,omitempty"`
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

// AreaScan is the last scan of an area as a persona by a scan schedule.
type AreaScan struct {
	ScheduleID string `json:"-"`
	Persona    string `json:"persona"` // "" = problems of every kind
	Area       string `json:"area"`    // "" = the whole repository
	TaskID     string `json:"task_id,omitempty"`
	// State names what the scan looked at. When it is the same again and the
	// scan Covered the area, another one would find nothing new.
	State   string `json:"-"`
	Covered bool   `json:"covered"`
	// Status is the scan's task's; "" when it ended without the console
	// recording it and is deleted by now.
	Status    string     `json:"status,omitempty"`
	Found     int        `json:"found"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	// ScannedAt is when a scan last ended by itself or at its limit.
	ScannedAt *time.Time `json:"scanned_at,omitempty"`
	// CheckedAt is when a run last left the area out since that scan began:
	// nothing had changed, or (Missing) the branch has no such path.
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Missing   bool       `json:"missing,omitempty"`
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

	// ListAreaScans returns what a scan schedule has scanned; "" = all
	// schedules.
	ListAreaScans(ctx context.Context, scheduleID string) ([]AreaScan, error)
	// StartAreaScan creates t as the schedule's next task, which scans a's
	// area as its persona. ErrNotFound when the schedule is gone.
	StartAreaScan(ctx context.Context, a AreaScan, t Task) (Task, error)
	// SkipArea records that a run left a's area out now.
	SkipArea(ctx context.Context, a AreaScan) error
	// FinishAreaScan records how the scan that taskID ran ended. It does
	// nothing when the area has a newer scan.
	FinishAreaScan(ctx context.Context, taskID, status string, found int, covered bool) error
}

// scanEnded reports whether a scan with this status looked at its area, if
// only until its limit.
func scanEnded(status string) bool { return status == TaskDone || status == TaskBudgetExceeded }

package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/store"
)

// cronParser reads standard five-field cron expressions and descriptors
// (@daily, @weekly, @every 6h, ...).
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// minInterval keeps schedules from running more often than this.
const minInterval = time.Hour

// NextRun returns the first time after from that expr matches, in UTC, or
// an error for an expression that is invalid or runs too often.
func NextRun(expr string, from time.Time) (time.Time, error) {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "TZ=") || strings.HasPrefix(expr, "CRON_TZ=") {
		return time.Time{}, errors.New("schedules run in UTC: leave out the time zone")
	}
	sch, err := cronParser.Parse(expr)
	if err != nil {
		return time.Time{}, fmt.Errorf("not a cron expression: %w", err)
	}
	first := sch.Next(from.UTC())
	if second := sch.Next(first); second.Sub(first) < minInterval {
		return time.Time{}, fmt.Errorf("a schedule may run at most once an hour")
	}
	return first, nil
}

func (r *Runner) nextFor(now time.Time) func(store.Schedule) *time.Time {
	return func(s store.Schedule) *time.Time {
		n, err := NextRun(s.Cron, now)
		if err != nil {
			return nil // stops the schedule; the API never saves one like this
		}
		return &n
	}
}

// runSchedules starts the tasks of every schedule that is due. It needs
// the schedules licence feature; without it nothing runs (and nothing is
// lost: due schedules run once the feature is back).
func (r *Runner) runSchedules(ctx context.Context) {
	if !r.Lic.Has(license.Schedules) {
		return
	}
	now := r.Now()
	for ctx.Err() == nil {
		s, err := r.Store.ClaimDueSchedule(ctx, now, r.nextFor(now))
		if err != nil {
			r.Log.Warn("claim schedule", "error", err)
			return
		}
		if s == nil {
			return
		}
		if _, err := r.StartSchedule(ctx, *s, false); err != nil {
			r.Log.Warn("scheduled task not started", "schedule", s.Name, "reason", err)
		}
	}
}

// ErrStillRunning means the schedule's previous task hasn't finished.
var ErrStillRunning = errors.New("the previous run has not finished")

// StartSchedule creates the schedule's task. A run while the previous one
// is still queued or running is skipped unless force (Run now).
func (r *Runner) StartSchedule(ctx context.Context, s store.Schedule, force bool) (store.Task, error) {
	r.init()
	if s.LastTaskID != "" && !force {
		if prev, err := r.Store.GetTask(ctx, s.LastTaskID); err == nil && !store.Finished(prev.Status) {
			_ = r.Store.Audit(ctx, "schedule:"+s.Name, "schedule.skipped", s.ID, map[string]any{"previous": prev.ID})
			if r.Observer != nil {
				r.Observer.ScheduleRun(false)
			}
			return store.Task{}, ErrStillRunning
		}
	}
	repo, err := r.Store.GetRepo(ctx, s.RepoID)
	if err != nil {
		return store.Task{}, fmt.Errorf("repository: %w", err)
	}
	t, err := r.Store.CreateTask(ctx, store.Task{
		RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, BaseBranch: repo.DefaultBranch,
		Prompt: s.Prompt, Persona: s.Persona, Model: s.Model, ApprovePlan: s.ApprovePlan,
		CreatedBy: "schedule:" + s.Name, Source: store.SourceSchedule,
	})
	if err != nil {
		return store.Task{}, err
	}
	if err := r.Store.SetScheduleTask(ctx, s.ID, t.ID); err != nil {
		r.Log.Warn("record schedule task", "error", err)
	}
	_ = r.Store.Audit(ctx, "schedule:"+s.Name, "task.create", t.ID, map[string]any{"schedule": s.ID, "repo": repo.Path})
	if r.Observer != nil {
		r.Observer.ScheduleRun(true)
	}
	r.Wake()
	return t, nil
}

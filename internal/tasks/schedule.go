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
		start := func() {
			if _, err := r.StartSchedule(ctx, *s, false); err != nil {
				r.Log.Warn("scheduled task not started", "schedule", s.Name, "reason", err)
			}
		}
		if s.Kind != store.KindScan {
			start()
			continue
		}
		// It asks the code host first: don't keep the queue waiting.
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			start()
		}()
	}
}

// ErrStillRunning means the schedule's previous task hasn't finished.
var ErrStillRunning = errors.New("the previous run has not finished")

func (r *Runner) skipped(ctx context.Context, s store.Schedule, details map[string]any) {
	_ = r.Store.Audit(ctx, "schedule:"+s.Name, "schedule.skipped", s.ID, details)
	if r.Observer != nil {
		r.Observer.ScheduleRun(false)
	}
}

// StartSchedule creates the schedule's task. A run while the previous one
// is still queued or running is skipped unless force (Run now), and so is a
// scan when nothing changed since the last one.
func (r *Runner) StartSchedule(ctx context.Context, s store.Schedule, force bool) (store.Task, error) {
	r.init()
	if s.LastTaskID != "" && !force {
		if prev, err := r.Store.GetTask(ctx, s.LastTaskID); err == nil && !store.Finished(prev.Status) {
			r.skipped(ctx, s, map[string]any{"previous": prev.ID})
			return store.Task{}, ErrStillRunning
		}
	}
	repo, err := r.Store.GetRepo(ctx, s.RepoID)
	if err != nil {
		return store.Task{}, fmt.Errorf("repository: %w", err)
	}
	t := store.Task{
		RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, BaseBranch: repo.DefaultBranch,
		Prompt: s.Prompt, Persona: s.Persona, Model: s.Model, ApprovePlan: s.ApprovePlan,
		CreatedBy: "schedule:" + s.Name, Source: store.SourceSchedule,
	}
	details := map[string]any{"schedule": s.ID, "repo": repo.Path}
	if s.Kind == store.KindScan {
		next, err := r.nextArea(ctx, s, repo, force)
		if err != nil {
			if errors.Is(err, ErrUnchanged) {
				r.skipped(ctx, s, map[string]any{"reason": err.Error()})
			}
			return store.Task{}, err
		}
		t.Kind, t.Persona, t.Prompt, t.MaxTokens = store.KindScan, next.Persona, scanPrompt(next.Area, s.Prompt), s.MaxTokens
		if t, err = r.Store.StartAreaScan(ctx, next, t); err != nil {
			return store.Task{}, err
		}
		details["kind"], details["persona"], details["area"] = t.Kind, next.Persona, next.Area
	} else {
		if t, err = r.Store.CreateTask(ctx, t); err != nil {
			return store.Task{}, err
		}
		if err := r.Store.SetScheduleTask(ctx, s.ID, t.ID); err != nil {
			r.Log.Warn("record schedule task", "error", err)
		}
	}
	_ = r.Store.Audit(ctx, "schedule:"+s.Name, "task.create", t.ID, details)
	if r.Observer != nil {
		r.Observer.ScheduleRun(true)
	}
	r.Wake()
	return t, nil
}

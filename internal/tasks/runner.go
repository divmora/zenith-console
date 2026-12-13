// Package tasks runs queued tasks: it claims them from the store (within
// the concurrency limit), runs zenith for each in a sandbox, stores
// zenith's events as they arrive and records the outcome.
package tasks

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/store"
)

// Config is how tasks run.
type Config struct {
	Image          string
	DefaultModel   string
	PassEnv        []string
	TaskTimeout    time.Duration
	MaxConcurrency int // on top of the licence limit; 0 = the licence limit only
	MaxDiffBytes   int
	MaxBundleBytes int
	// Poll is how often the queue is checked without a wake-up.
	Poll time.Duration
	// HeartbeatEvery is how often a running task reports in; a task with
	// no heartbeat for StaleAfter is ended as stale.
	HeartbeatEvery time.Duration
	StaleAfter     time.Duration
}

// Defaults for Config fields left zero.
const (
	DefaultMaxDiffBytes   = 2 << 20
	DefaultMaxBundleBytes = 50 << 20
)

// Runner claims and runs tasks.
type Runner struct {
	Store store.Store
	Exec  executor.Executor
	Lic   *license.Manager
	Cfg   Config
	Log   *slog.Logger
	Hub   *Hub
	// Getenv reads code host tokens and passed variables (os.Getenv when nil).
	Getenv func(string) string
	// Now is the clock (time.Now when nil).
	Now func() time.Time

	id   string
	wake chan struct{}
	wg   sync.WaitGroup
	once sync.Once
}

func (r *Runner) init() {
	r.once.Do(func() {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		host, _ := os.Hostname()
		r.id = host + "-" + hex.EncodeToString(b)
		r.wake = make(chan struct{}, 1)
		if r.Hub == nil {
			r.Hub = NewHub()
		}
		if r.Getenv == nil {
			r.Getenv = os.Getenv
		}
		if r.Now == nil {
			r.Now = time.Now
		}
		c := &r.Cfg
		if c.MaxDiffBytes == 0 {
			c.MaxDiffBytes = DefaultMaxDiffBytes
		}
		if c.MaxBundleBytes == 0 {
			c.MaxBundleBytes = DefaultMaxBundleBytes
		}
		if c.Poll == 0 {
			c.Poll = 2 * time.Second
		}
		if c.HeartbeatEvery == 0 {
			c.HeartbeatEvery = 10 * time.Second
		}
		if c.StaleAfter == 0 {
			c.StaleAfter = 2 * time.Minute
		}
		if c.TaskTimeout == 0 {
			c.TaskTimeout = time.Hour
		}
	})
}

// Wake makes the runner check the queue now (after a task is created).
func (r *Runner) Wake() {
	r.init()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Limit is the number of tasks that may run at once (0 = no limit).
func (r *Runner) Limit() int {
	l := r.Lic.Limits().Concurrency
	if m := r.Cfg.MaxConcurrency; m > 0 && (l == 0 || m < l) {
		l = m
	}
	return l
}

// Run claims and runs tasks until ctx ends, then waits for running tasks
// to stop.
func (r *Runner) Run(ctx context.Context) {
	r.init()
	r.maintain(ctx)
	poll := time.NewTicker(r.Cfg.Poll)
	defer poll.Stop()
	maintain := time.NewTicker(time.Minute)
	defer maintain.Stop()
	for {
		r.claimAll(ctx)
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return
		case <-r.wake:
		case <-poll.C:
		case <-maintain.C:
			r.maintain(ctx)
		}
	}
}

func (r *Runner) claimAll(ctx context.Context) {
	for ctx.Err() == nil {
		t, err := r.Store.ClaimTask(ctx, r.id, r.Cfg.Image, r.Limit())
		if err != nil {
			r.Log.Warn("claim task", "error", err)
			return
		}
		if t == nil {
			return
		}
		r.Hub.Notify(t.ID)
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.runTask(ctx, *t)
		}()
	}
}

// maintain ends tasks whose console stopped and applies history retention.
func (r *Runner) maintain(ctx context.Context) {
	if n, err := r.Store.FailStaleTasks(ctx, r.Now().Add(-r.Cfg.StaleAfter)); err != nil {
		r.Log.Warn("end stale tasks", "error", err)
	} else if n > 0 {
		r.Log.Warn("ended tasks whose console stopped", "count", n)
	}
	if days := r.Lic.Limits().RetentionDays; days > 0 {
		if n, err := r.Store.DeleteTasksBefore(ctx, r.Now().AddDate(0, 0, -days)); err != nil {
			r.Log.Warn("history retention", "error", err)
		} else if n > 0 {
			r.Log.Info("deleted task history past retention", "count", n, "days", days)
		}
	}
}

// eventHead is the part of a zenith event the runner reads.
type eventHead struct {
	Seq    int                `json:"seq"`
	Type   protocol.EventType `json:"type"`
	Result json.RawMessage    `json:"result"`
}

func (r *Runner) runTask(parent context.Context, t store.Task) {
	log := r.Log.With("task", t.ID, "repo", t.RepoPath)
	finish := func(f store.Finish) {
		if err := r.Store.FinishTask(context.WithoutCancel(parent), t.ID, f); err != nil {
			log.Error("record task outcome", "error", err)
		}
		r.Hub.Notify(t.ID)
		log.Info("task finished", "status", f.Status, "error", f.Error)
	}
	fail := func(format string, args ...any) {
		finish(store.Finish{Status: store.TaskError, Error: fmt.Sprintf(format, args...)})
	}

	job, err := r.job(parent, t)
	if err != nil {
		fail("%v", err)
		return
	}
	ctx, cancel := context.WithTimeout(parent, r.Cfg.TaskTimeout)
	defer cancel()
	var mu sync.Mutex
	cancelledBy := ""
	go r.heartbeat(ctx, t.ID, func() {
		mu.Lock()
		cancelledBy = "requested"
		mu.Unlock()
		cancel()
	})
	userCancelled := func() bool { mu.Lock(); defer mu.Unlock(); return cancelledBy != "" }

	log.Info("task started", "image", job.Image)
	sb, err := r.Exec.Prepare(ctx, job)
	if err != nil {
		switch {
		case userCancelled():
			finish(store.Finish{Status: store.TaskCancelled})
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			fail("timed out after %s while preparing the sandbox", r.Cfg.TaskTimeout)
		default:
			fail("could not prepare the sandbox: %v", err)
		}
		return
	}
	// Closed before the outcome is recorded, so a finished task has no
	// sandbox left; the deferred call covers panics.
	defer func() { _ = sb.Close(context.WithoutCancel(parent)) }()

	var result json.RawMessage
	exit, logs, runErr := sb.Run(ctx, func(line []byte) {
		var h eventHead
		if err := json.Unmarshal(line, &h); err != nil || h.Type == "" {
			log.Debug("not a zenith event", "line", truncate(string(line), 200))
			return
		}
		if err := r.Store.AddEvent(context.WithoutCancel(ctx), t.ID, store.TaskEvent{Seq: h.Seq, Type: string(h.Type), Data: line}); err != nil {
			log.Warn("store event", "error", err)
		}
		if h.Type == protocol.EventTaskFinished && len(h.Result) > 0 {
			result = h.Result
		}
		r.Hub.Notify(t.ID)
	})
	code := exit
	f := store.Finish{ExitCode: &code, Result: result}
	switch {
	case userCancelled():
		f.Status, f.ExitCode = store.TaskCancelled, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		f.Status, f.Error, f.ExitCode = store.TaskError, fmt.Sprintf("timed out after %s", r.Cfg.TaskTimeout), nil
	case parent.Err() != nil:
		f.Status, f.Error, f.ExitCode = store.TaskError, "the console stopped while the task ran", nil
	case runErr != nil:
		f.Status, f.Error = store.TaskError, runErr.Error()
	case result == nil:
		f.Status, f.Error = store.TaskError, fmt.Sprintf("zenith exited with code %d and no result: %s", exit, lastLine(logs))
	}
	if result != nil {
		var res protocol.Result
		if err := json.Unmarshal(result, &res); err != nil {
			f.Status, f.Error = store.TaskError, "zenith's result is not valid: "+err.Error()
		} else {
			if f.Status == "" {
				f.Status, f.Error = string(res.Status), res.Error
			}
			f.Branch, f.CommitSHA = res.Branch, res.CommitSHA
			if res.CommitSHA != "" && res.BaseSHA != "" && f.Status != store.TaskCancelled {
				r.collect(parent, log, sb, res, &f)
			}
		}
	}
	if err := sb.Close(context.WithoutCancel(parent)); err != nil {
		log.Warn("remove sandbox", "error", err)
	}
	finish(f)
}

// collect reads the diff and the bundle of the commit out of the sandbox.
func (r *Runner) collect(parent context.Context, log *slog.Logger, sb executor.Sandbox, res protocol.Result, f *store.Finish) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Minute)
	defer cancel()
	diff, truncated, err := sb.Diff(ctx, res.BaseSHA, res.CommitSHA, r.Cfg.MaxDiffBytes)
	if err != nil {
		log.Warn("read diff", "error", err)
	} else {
		f.Diff, f.DiffTruncated = diff, truncated
	}
	if res.Branch == "" {
		return
	}
	bundle, err := sb.Bundle(ctx, res.Branch, res.BaseSHA, r.Cfg.MaxBundleBytes)
	if err != nil {
		log.Warn("read bundle", "error", err)
		return
	}
	f.Bundle = bundle
}

func (r *Runner) heartbeat(ctx context.Context, id string, onCancel func()) {
	t := time.NewTicker(r.Cfg.HeartbeatEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cancel, err := r.Store.Heartbeat(ctx, id)
			if err != nil {
				if ctx.Err() == nil {
					r.Log.Warn("task heartbeat", "task", id, "error", err)
				}
				continue
			}
			if cancel {
				onCancel()
				return
			}
		}
	}
}

// Sandbox paths zenith writes to besides the workspace.
const resultPath = "/tmp/zenith-result.json"

// job builds the sandbox job for a task.
func (r *Runner) job(ctx context.Context, t store.Task) (executor.Job, error) {
	if t.HostID == "" {
		return executor.Job{}, errors.New("the task's repository was removed")
	}
	h, err := r.Store.GetHost(ctx, t.HostID)
	if errors.Is(err, store.ErrNotFound) {
		return executor.Job{}, errors.New("the task's code host was removed")
	}
	if err != nil {
		return executor.Job{}, err
	}
	token := r.Getenv(h.TokenEnv)
	if token == "" {
		return executor.Job{}, fmt.Errorf("the code host %q has no token: set %s for the console", h.Name, h.TokenEnv)
	}
	user := "x-access-token"
	if h.Platform == store.PlatformGitLab {
		user = "oauth2"
	}
	env := map[string]string{}
	for _, n := range r.Cfg.PassEnv {
		if v := r.Getenv(n); v != "" {
			env[n] = v
		}
	}
	model := t.Model
	if model == "" {
		model = r.Cfg.DefaultModel
	}
	args := []string{"run", "--events", "-", "--events-level", "full", "--result", resultPath,
		"--timeout", max(r.Cfg.TaskTimeout-2*time.Minute, time.Minute).String()}
	if t.Prompt != "" {
		args = append(args, "--task", t.Prompt)
	}
	if t.Persona != "" {
		args = append(args, "--persona", t.Persona)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return executor.Job{
		ID:         t.ID,
		Image:      t.Image,
		CloneURL:   strings.TrimRight(h.BaseURL, "/") + "/" + t.RepoPath + ".git",
		AuthHeader: "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+token)),
		BaseBranch: t.BaseBranch,
		Args:       args,
		Env:        env,
	}, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return truncate(l, 500)
		}
	}
	return "no output"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

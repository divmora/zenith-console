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
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/notify"
	"github.com/divmora/zenith-console/internal/store"
)

// Config is how tasks run.
type Config struct {
	Image        string
	DefaultModel string
	PassEnv      []string
	TaskTimeout  time.Duration
	CloneDepth   int // commits of history in a sandbox's clone (0 = all)
	// EgressLimited: the executor limits sandboxes to an egress allowlist,
	// which needs the egress feature.
	EgressLimited  bool
	MaxConcurrency int // on top of the licence limit; 0 = the licence limit only
	MaxDiffBytes   int
	MaxBundleBytes int
	// Poll is how often the queue is checked without a wake-up.
	Poll time.Duration
	// HeartbeatEvery is how often a running task reports in; a task with
	// no heartbeat for StaleAfter is ended as stale.
	HeartbeatEvery time.Duration
	StaleAfter     time.Duration
	// ScheduleEvery is how often due schedules are checked.
	ScheduleEvery time.Duration
	// PullRequestEvery is how often an open pull request (a finding's, or
	// for its CI) is checked at the code host.
	PullRequestEvery time.Duration
}

// Defaults for Config fields left zero.
const (
	DefaultMaxDiffBytes   = 2 << 20
	DefaultMaxBundleBytes = 50 << 20
)

// Observer hears about finished work, for metrics. Its methods must be
// quick and safe to call from several goroutines.
type Observer interface {
	// TaskFinished: a run ended with status after ran; usage is what this
	// run added to the task's, and may be nil.
	TaskFinished(status string, ran time.Duration, usage *store.TaskUsage)
	// Published: a pull request opened (ok) or publishing failed.
	Published(ok bool)
	// ScheduleRun: a schedule started a task, or skipped one.
	ScheduleRun(started bool)
}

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
	// Hosts comments on the issues tasks came from (hosts.New() when nil).
	Hosts *hosts.Client
	// Models resolves model profiles (nil: Cfg.DefaultModel and PassEnv).
	Models *models.Service
	// Observer is told what happens, for metrics (nil = nobody).
	Observer Observer
	// Notifier is woken when a run ends (nil = no notifications).
	Notifier *notify.Notifier
	// PublicURL is the console's address, for links in those comments.
	PublicURL string

	id   string
	wake chan struct{}
	wg   sync.WaitGroup
	once sync.Once

	ctxMu sync.Mutex
	ctx   context.Context // Run's context, for background work started elsewhere

	notifyMu sync.Mutex
	notifyQ  map[string][]string // issue comments waiting, per task
}

func (r *Runner) baseCtx() context.Context {
	r.ctxMu.Lock()
	defer r.ctxMu.Unlock()
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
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
		if c.ScheduleEvery == 0 {
			c.ScheduleEvery = 30 * time.Second
		}
		if c.PullRequestEvery == 0 {
			c.PullRequestEvery = 5 * time.Minute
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
	r.ctxMu.Lock()
	r.ctx = ctx
	r.ctxMu.Unlock()
	r.maintain(ctx)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.followPullRequests(ctx)
	}()
	poll := time.NewTicker(r.Cfg.Poll)
	defer poll.Stop()
	maintain := time.NewTicker(time.Minute)
	defer maintain.Stop()
	schedules := time.NewTicker(r.Cfg.ScheduleEvery)
	defer schedules.Stop()
	r.runSchedules(ctx)
	for {
		r.claimAll(ctx)
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return
		case <-r.wake:
		case <-poll.C:
		case <-schedules.C:
			r.runSchedules(ctx)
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
	if n, err := r.Store.FailStalePublishes(ctx, r.Now().Add(-publishTimeout-time.Minute)); err != nil {
		r.Log.Warn("end stale publishing", "error", err)
	} else if n > 0 {
		r.Log.Warn("ended publishing whose console stopped", "count", n)
	}
	if n, err := r.Store.FailStaleTasks(ctx, r.Now().Add(-r.Cfg.StaleAfter)); err != nil {
		r.Log.Warn("end stale tasks", "error", err)
	} else if n > 0 {
		r.Log.Warn("ended tasks whose console stopped", "count", n)
	}
	// Before old tasks are deleted: a finding keeps its pull request.
	r.syncFindings(ctx)
	if _, err := r.Store.DeleteDeliveriesBefore(ctx, r.Now().Add(-7*24*time.Hour)); err != nil {
		r.Log.Warn("forget webhook deliveries", "error", err)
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
	Seq     int                `json:"seq"`
	Type    protocol.EventType `json:"type"`
	Result  json.RawMessage    `json:"result"`
	Task    *protocol.TaskInfo `json:"task"`
	Finding *protocol.Finding  `json:"finding"`
}

func (r *Runner) runTask(parent context.Context, t store.Task) {
	log := r.Log.With("task", t.ID, "repo", t.RepoPath)
	// A scan's findings are read from the events, so those from before a
	// cancel or a timeout are kept too.
	var found []protocol.Finding
	fullLimit := false // a scan had all of its own token limit
	var repoEnv environment
	finish := func(f store.Finish) {
		f.Error, f.Diff, f.Result = repoEnv.hidden.Text(f.Error), repoEnv.hidden.Text(f.Diff), repoEnv.hidden.JSON(f.Result)
		if t.Kind == store.KindScan && t.Source == store.SourceSchedule {
			// First, so whoever sees the task end can start the next scan.
			if err := r.Store.FinishAreaScan(context.WithoutCancel(parent), t.ID, f.Status, len(found), covered(f.Status, len(found), fullLimit)); err != nil {
				log.Error("record what was scanned", "error", err)
			}
		}
		if err := r.Store.FinishTask(context.WithoutCancel(parent), t.ID, f); err != nil {
			log.Error("record task outcome", "error", err)
		}
		r.Notifier.Wake()
		r.SyncFinding(parent, t)
		r.Hub.Notify(t.ID)
		log.Info("task finished", "status", f.Status, "error", f.Error)
		r.NotifyIssue(t, "finished")
		if f.Publish {
			if fresh, err := r.Store.GetTask(context.WithoutCancel(parent), t.ID); err != nil {
				log.Error("publish the revised pull request", "error", err)
			} else {
				r.Publish(fresh, PublishOptions{By: t.CreatedBy})
			}
		} else if t.Kind == store.KindRevise {
			r.revised(parent, t.ID)
		}
		if r.Observer != nil && t.Kind != store.KindSetup {
			var ran time.Duration
			if t.StartedAt != nil {
				ran = r.Now().Sub(*t.StartedAt)
			}
			r.Observer.TaskFinished(f.Status, ran, runUsage(t, f.Usage))
		}
	}
	fail := func(format string, args ...any) {
		finish(store.Finish{Status: store.TaskError, Error: fmt.Sprintf(format, args...)})
	}

	if err := r.executorAllowed(); err != nil {
		fail("%v", err)
		return
	}
	target, err := r.target(parent, t)
	if err != nil {
		fail("%v", err)
		return
	}
	// A task continuing after plan review starts from its checkpoint.
	var checkpoint []byte
	var cp protocol.Checkpoint
	if t.ResumeAction != "" {
		if checkpoint, err = r.Store.TaskCheckpoint(parent, t.ID); err != nil {
			fail("the plan checkpoint is missing: %v", err)
			return
		}
		if err := json.Unmarshal(checkpoint, &cp); err != nil || cp.BaseSHA == "" {
			fail("the plan checkpoint is not valid")
			return
		}
	}
	job := r.job(t.ID, t, target, cp.BaseSHA)
	var rev revision
	if t.Kind == store.KindRevise {
		if rev, err = r.revision(parent, t); err != nil {
			fail("%v", err)
			return
		}
		job.BaseBranch, job.Into = rev.branch, t.BaseBranch
	}
	if repoEnv, err = r.environment(parent, t); err != nil {
		fail("%v", err)
		return
	}
	job = repoEnv.job(job, t)

	// The model: the task's profile (or the default) with fallbacks; a
	// resumed task keeps the model that made its plan.
	var model models.Resolved
	var reviewing review
	var maxTokens int64
	if t.Kind != store.KindSetup {
		if model, err = r.model(parent, t, cp.Model); err != nil {
			fail("%v", err)
			return
		}
		if reviewing, err = r.review(parent, t, &model); err != nil {
			fail("%v", err)
			return
		}
		var why string
		if maxTokens, why = r.budget(parent, t); why != "" {
			fail("%s", why)
			return
		}
	}
	for name := range repoEnv.agent {
		// CheckEnvironment refuses the names it knows of; the agent's commands
		// must not get a key under another.
		if _, ok := model.Env[name]; ok {
			fail("the repository's variable %s is also one that zenith needs for the model: rename it", name)
			return
		}
	}
	if t.MaxTokens > 0 && (maxTokens == 0 || t.MaxTokens <= maxTokens) {
		maxTokens, fullLimit = t.MaxTokens, true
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
	prepareFailed := func(err error) {
		switch {
		case userCancelled():
			finish(store.Finish{Status: store.TaskCancelled})
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			fail("timed out after %s while preparing the sandbox", r.Cfg.TaskTimeout)
		default:
			fail("could not prepare the sandbox: %v", err)
		}
	}

	log.Info("task started", "image", t.Image, "resume", t.ResumeAction)
	if t.ResumeAction == "" {
		r.NotifyIssue(t, "created")
	}
	sb, err := r.Exec.Prepare(ctx, job)
	if err != nil {
		prepareFailed(err)
		return
	}
	// Closed before the outcome is recorded, so a finished task has no
	// sandbox left; the deferred call covers panics.
	defer func() { _ = sb.Close(context.WithoutCancel(parent)) }()
	if checkpoint != nil {
		if _, err := sb.Git(ctx, "checkout", "--quiet", "--detach", cp.BaseSHA); err != nil {
			_ = sb.Close(context.WithoutCancel(parent))
			prepareFailed(fmt.Errorf("the plan's base commit %s is no longer on %s: %w", truncate(cp.BaseSHA, 12), t.BaseBranch, err))
			return
		}
		if err := sb.WriteFile(ctx, checkpointFile, checkpoint); err != nil {
			_ = sb.Close(context.WithoutCancel(parent))
			prepareFailed(err)
			return
		}
	}

	if t.Kind == store.KindScan {
		known, err := r.knownFindings(ctx, t.RepoID)
		if err == nil {
			err = sb.WriteFile(ctx, knownFile, known)
		}
		if err != nil {
			_ = sb.Close(context.WithoutCancel(parent))
			prepareFailed(fmt.Errorf("known findings: %w", err))
			return
		}
	}

	for _, file := range rev.files {
		if err := sb.WriteFile(ctx, file.name, file.data); err != nil {
			_ = sb.Close(context.WithoutCancel(parent))
			prepareFailed(err)
			return
		}
	}

	err = r.prepareEnvironment(ctx, sb, t, repoEnv)
	if err == nil && t.Kind == store.KindSetup {
		err = r.checkImage(ctx, sb, t)
	}
	if err != nil || t.Kind == store.KindSetup {
		_ = sb.Close(context.WithoutCancel(parent))
		if err != nil {
			prepareFailed(err)
		} else {
			finish(store.Finish{Status: store.TaskDone})
		}
		return
	}

	// zenith numbers each invocation's events from 1; the console carries
	// on after the events it already has.
	seqBase, err := r.Store.LastEventSeq(ctx, t.ID)
	if err != nil {
		_ = sb.Close(context.WithoutCancel(parent))
		prepareFailed(fmt.Errorf("read events: %w", err))
		return
	}
	var result json.RawMessage
	var scannedSHA string
	env := r.passEnv()
	maps.Copy(env, repoEnv.agent)
	maps.Copy(env, model.Env)
	args := func(rv review) []string {
		agentTokens, reviewArgs := rv.args(maxTokens)
		args := append(r.zenithArgs(t, model, agentTokens, timeLeft(ctx)), rev.args...)
		args = append(args, reviewArgs...)
		if len(repoEnv.agent) > 0 {
			args = append(args, "--pass-env", strings.Join(slices.Sorted(maps.Keys(repoEnv.agent)), ","))
		}
		return args
	}
	onLine := func(line []byte) {
		line = repoEnv.hidden.JSON(line)
		var h eventHead
		if err := json.Unmarshal(line, &h); err != nil || h.Type == "" {
			log.Debug("not a zenith event", "line", truncate(string(line), 200))
			return
		}
		seq := seqBase + h.Seq
		if seqBase > 0 {
			line = withSeq(line, seq)
		}
		if err := r.Store.AddEvent(context.WithoutCancel(ctx), t.ID, store.TaskEvent{Seq: seq, Type: string(h.Type), Data: line}); err != nil {
			log.Warn("store event", "error", err)
		}
		if h.Type == protocol.EventTaskFinished && len(h.Result) > 0 {
			result = h.Result
		}
		if h.Type == protocol.EventTaskStarted && h.Task != nil {
			scannedSHA = h.Task.BaseSHA
		}
		if h.Type == protocol.EventFinding && h.Finding != nil {
			found = append(found, *h.Finding)
		}
		r.Hub.Notify(t.ID)
	}
	exit, logs, runErr := sb.Run(ctx, args(reviewing), env, onLine)
	if runErr == nil && exit == protocol.ExitUsage && result == nil && refusesReviewFlags(logs) {
		log.Info("the zenith image doesn't review changes (that needs zenith 0.5.0 or newer): running without a review", "image", t.Image)
		exit, logs, runErr = sb.Run(ctx, args(review{}), env, onLine)
	}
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
		if t.Kind == store.KindScan && strings.Contains(logs, `unknown command "scan"`) {
			f.Error = fmt.Sprintf("the zenith image %s is too old for scans: they need zenith 0.5.0 or newer", t.Image)
		}
		if t.Kind == store.KindRevise && strings.Contains(logs, `unknown command "revise"`) {
			f.Error = fmt.Sprintf("the zenith image %s is too old to work on a pull request: that needs zenith 0.5.0 or newer", t.Image)
		}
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
			f.Usage = usage(res)
			if res.CommitSHA != "" && res.BaseSHA != "" && f.Status != store.TaskCancelled {
				r.collect(parent, log, sb, res, repoEnv, &f)
			}
			if t.Kind == store.KindRevise && f.Status == store.TaskDone && f.CommitSHA != "" {
				if len(f.Bundle) == 0 {
					f.Status, f.Error = store.TaskError, "the commit could not be kept (it may be too large), so the pull request was not updated"
				} else {
					f.Publish = true
				}
			}
			if f.Status == store.TaskAwaitingApproval {
				rctx, rcancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Minute)
				cpBytes, err := sb.ReadFile(rctx, checkpointFile, maxCheckpointBytes)
				rcancel()
				if err != nil {
					f.Status, f.Error = store.TaskError, "could not read the plan checkpoint: "+err.Error()
				} else {
					f.Checkpoint = cpBytes
				}
			}
		}
	}
	if err := sb.Close(context.WithoutCancel(parent)); err != nil {
		log.Warn("remove sandbox", "error", err)
	}
	if t.Kind == store.KindScan {
		if err := r.saveFindings(context.WithoutCancel(parent), t, scannedSHA, found); err != nil {
			f.Status, f.Error = store.TaskError, "could not save the findings: "+err.Error()
		}
	}
	finish(f)
}

// withSeq returns the event line with its seq replaced.
func withSeq(line []byte, seq int) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(line, &m) != nil {
		return line
	}
	m["seq"] = json.RawMessage(fmt.Sprint(seq))
	b, err := json.Marshal(m)
	if err != nil {
		return line
	}
	return b
}

// collect reads the diff and the bundle of the commit out of the sandbox. A
// commit with the value of one of the repository's secrets is not kept.
func (r *Runner) collect(parent context.Context, log *slog.Logger, sb executor.Sandbox, res protocol.Result, e environment, f *store.Finish) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Minute)
	defer cancel()
	limit := r.Cfg.MaxDiffBytes
	if e.hidden.Any() {
		limit = max(limit, r.Cfg.MaxBundleBytes) // to look at all of it
	}
	diff, truncated, err := sb.Diff(ctx, res.BaseSHA, res.CommitSHA, limit)
	if e.hidden.Any() {
		var messages string
		why := ""
		if err == nil {
			messages, err = sb.Git(ctx, "log", "--format=%B", res.BaseSHA+".."+res.CommitSHA)
		}
		if name := e.secretInChange(diff, messages); name != "" {
			why = "the commit contains the value of the repository's secret " + name
		} else if err != nil || truncated {
			why = "the commit could not be checked for the repository's secrets"
		}
		if why != "" {
			f.Status, f.Error, f.Branch, f.CommitSHA = store.TaskError, why+", so it was not kept", "", ""
		}
	}
	if err != nil {
		log.Warn("read diff", "error", err)
	} else {
		// Hidden before it is cut: the cut could go through a secret.
		diff = e.hidden.Text(diff)
		if len(diff) > r.Cfg.MaxDiffBytes {
			diff, truncated = strings.ToValidUTF8(diff[:r.Cfg.MaxDiffBytes], ""), true
		}
		f.Diff, f.DiffTruncated = diff, truncated
	}
	if f.CommitSHA == "" {
		return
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

// Files in the sandbox's /workspace, next to the repository.
const (
	resultPath         = "/tmp/zenith-result.json"
	checkpointFile     = "checkpoint.json"
	checkpointPath     = "/workspace/" + checkpointFile
	maxCheckpointBytes = 32 << 20
)

// target is where a task's code lives and how to reach it.
type target struct {
	host     store.Host
	cloneURL string
	token    string
	header   string
}

// job is the sandbox for one step of t. commit is the commit the step
// builds on ("" = the branch's tip).
func (r *Runner) job(id string, t store.Task, g target, commit string) executor.Job {
	return executor.Job{ID: id, Image: t.Image, CloneURL: g.cloneURL, AuthHeader: g.header, BaseBranch: t.BaseBranch,
		Depth: r.Cfg.CloneDepth, Commit: commit}
}

// target looks up the task's code host and its token.
func (r *Runner) target(ctx context.Context, t store.Task) (target, error) {
	if t.HostID == "" {
		return target{}, errors.New("the task's repository was removed")
	}
	h, err := r.Store.GetHost(ctx, t.HostID)
	if errors.Is(err, store.ErrNotFound) {
		return target{}, errors.New("the task's code host was removed")
	}
	if err != nil {
		return target{}, err
	}
	token := r.Getenv(h.TokenEnv)
	if token == "" {
		return target{}, fmt.Errorf("the code host %q has no token: set %s for the console", h.Name, h.TokenEnv)
	}
	user := "x-access-token"
	if h.Platform == store.PlatformGitLab {
		user = "oauth2"
	}
	return target{
		host:     h,
		cloneURL: strings.TrimRight(h.BaseURL, "/") + "/" + t.RepoPath + ".git",
		token:    token,
		header:   "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+token)),
	}, nil
}

// model is what a task runs with. A resumed task (planSpec set) keeps the
// checkpoint's model; only its variables and prices are looked up.
func (r *Runner) model(ctx context.Context, t store.Task, planSpec string) (models.Resolved, error) {
	if r.Models == nil {
		spec := cmpStr(t.Model, r.Cfg.DefaultModel)
		if planSpec != "" {
			spec = ""
		}
		return models.Resolved{Spec: spec, Env: map[string]string{}}, nil
	}
	if planSpec != "" {
		// zenith starts only with the key of every model in the chain.
		profiles := r.Models.ProfilesFor(ctx, planSpec)
		res := models.Resolved{Prices: models.PricesFor(profiles)}
		r.Models.Add(&res, profiles)
		if p, ok := r.Models.BySpec(ctx, planSpec); ok {
			res.Primary = p
			return res, nil
		}
		// The first model's profile is gone: the default's may have its key.
		def, err := r.Models.Resolve(ctx, "")
		if err != nil && !errors.Is(err, models.ErrNoModel) {
			return models.Resolved{}, err
		}
		r.Models.Add(&res, def.Profiles)
		return res, nil
	}
	res, err := r.Models.Resolve(ctx, t.Model)
	if err != nil && t.Kind == store.KindRevise && t.Model != "" {
		// The pull request's model may have been removed since.
		res, err = r.Models.Resolve(ctx, "")
	}
	if len(res.Skipped) > 0 {
		r.Log.Warn("fallback models left out: they need other settings for a provider already in the chain", "task", t.ID, "skipped", res.Skipped)
	}
	return res, err
}

// costCurrency is the currency of the profiles' prices.
const costCurrency = "USD"

// usage is the task's usage and cost from zenith's result.
func usage(res protocol.Result) *store.TaskUsage {
	u := &store.TaskUsage{ModelSpec: res.Model, InputTokens: int64(res.Usage.InputTokens), OutputTokens: int64(res.Usage.OutputTokens),
		CachedTokens: int64(res.Usage.CachedInputTokens), ModelCalls: res.Usage.ModelCalls, CostUSD: costUSD(res.Usage)}
	if rv := res.Usage.Review; rv != nil {
		u.ReviewTokens, u.ReviewCostUSD = int64(rv.Total()), costUSD(*rv)
	}
	return u
}

// runUsage is what one run added to its task: total is zenith's count for
// the whole task, and t, as claimed, has the count of the runs before it.
func runUsage(t store.Task, total *store.TaskUsage) *store.TaskUsage {
	if total == nil {
		return nil
	}
	u := *total
	u.InputTokens = max(u.InputTokens-t.InputTokens, 0)
	u.OutputTokens = max(u.OutputTokens-t.OutputTokens, 0)
	u.CachedTokens = max(u.CachedTokens-t.CachedTokens, 0)
	u.ModelCalls = max(u.ModelCalls-t.ModelCalls, 0)
	u.CostUSD = max(u.CostUSD-t.CostUSD, 0)
	u.ReviewTokens = max(u.ReviewTokens-t.ReviewTokens, 0)
	u.ReviewCostUSD = max(u.ReviewCostUSD-t.ReviewCostUSD, 0)
	return &u
}

// costUSD is the cost zenith worked out at the prices it was given. When
// a model without prices answered some calls zenith gives no total: then
// it is the cost of the other models.
func costUSD(u protocol.Usage) float64 {
	if u.Currency != costCurrency {
		return 0
	}
	if u.Cost != nil {
		return *u.Cost
	}
	sum := 0.0
	for _, m := range u.Models {
		if m.Cost != nil {
			sum += *m.Cost
		}
	}
	return sum
}

// executorAllowed checks the licence for how sandboxes are set up: the
// Kubernetes executor and the egress allowlist are paid features (checked
// per task, so a key that ends stops new tasks, not running ones). Tasks
// never run without a configured allowlist instead: whoever set it relies on
// it.
func (r *Runner) executorAllowed() error {
	if r.Exec.Name() == "kubernetes" {
		if err := r.Lic.Require(license.Kubernetes); err != nil {
			return err
		}
	}
	if r.Cfg.EgressLimited {
		if err := r.Lic.Require(license.Egress); err != nil {
			return fmt.Errorf("%w; to run tasks without the allowlist, unset ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW", err)
		}
	}
	return nil
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// passEnv is the environment zenith gets for its model.
func (r *Runner) passEnv() map[string]string {
	env := map[string]string{}
	for _, n := range r.Cfg.PassEnv {
		if v := r.Getenv(n); v != "" {
			env[n] = v
		}
	}
	return env
}

// timeLeft is how long zenith may work: until ctx ends, less the time to read
// out its result.
func timeLeft(ctx context.Context) time.Duration {
	end, _ := ctx.Deadline()
	return max(time.Until(end)-2*time.Minute, time.Minute).Round(time.Second)
}

// zenithArgs are the arguments for this run of the task: a scan, a revision, a new run
// (with a plan first when asked), or a resume after plan review.
func (r *Runner) zenithArgs(t store.Task, model models.Resolved, maxTokens int64, timeout time.Duration) []string {
	common := []string{"--events", "-", "--events-level", "full", "--result", resultPath,
		"--timeout", timeout.String()}
	if maxTokens > 0 {
		common = append(common, "--max-tokens", strconv.FormatInt(maxTokens, 10))
	}
	for _, p := range model.Prices {
		common = append(common, "--price", p)
	}
	if len(model.Prices) > 0 {
		common = append(common, "--price-currency", costCurrency)
	}
	switch t.ResumeAction {
	case store.ResumeApprove:
		args := append([]string{"resume", "--checkpoint", checkpointPath, "--approve"}, common...)
		if t.ResumeText != "" {
			args = append(args, "--note", t.ResumeText)
		}
		return args
	case store.ResumeFeedback:
		return append([]string{"resume", "--checkpoint", checkpointPath, "--feedback", t.ResumeText}, common...)
	}
	command := "run"
	if t.Kind == store.KindScan {
		command = "scan"
		common = append(common, "--known", knownPath, "--max-findings", strconv.Itoa(maxScanFindings))
	}
	if t.Kind == store.KindRevise {
		command = "revise" // runTask adds the branch and the files
	}
	args := append([]string{command}, common...)
	if t.Prompt != "" {
		args = append(args, "--task", t.Prompt)
	}
	if t.Persona != "" {
		args = append(args, "--persona", t.Persona)
	}
	if model.Spec != "" {
		args = append(args, "--model", model.Spec)
	}
	if t.ApprovePlan {
		args = append(args, "--approve-plan", "--checkpoint", checkpointPath)
	}
	return args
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

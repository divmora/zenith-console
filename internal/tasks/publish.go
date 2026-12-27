package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/store"
)

// publishTimeout bounds one publish: clone, fetch, push, open the PR.
const publishTimeout = 10 * time.Minute

// PublishOptions are the choices made when publishing.
type PublishOptions struct {
	Draft bool
	Title string
	// AllowSecrets pushes a commit with lines that look like credentials.
	AllowSecrets bool
	By           string
}

// outcome is what `zenith publish` prints.
type outcome struct {
	URL    string `json:"url"`
	Number int    `json:"number"`
	Draft  bool   `json:"draft"`
}

// Publish opens the pull request for a finished task (a revise task's commit
// goes to the one it works on) in the background,
// under the runner's own context (not the request's). The task must already
// be marked publishing (store.StartPublish).
func (r *Runner) Publish(t store.Task, o PublishOptions) {
	r.init()
	ctx := r.baseCtx()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		res := r.publish(ctx, t, o)
		if err := r.Store.FinishPublish(context.WithoutCancel(ctx), t.ID, res); err != nil {
			r.Log.Error("record publish outcome", "task", t.ID, "error", err)
		}
		r.SyncFinding(ctx, t)
		if res.Error == "" {
			_ = r.Store.Audit(context.WithoutCancel(ctx), o.By, "task.published", t.ID, map[string]any{"url": res.URL, "draft": res.Draft})
			r.NotifyIssue(t, "published")
		}
		if t.Kind == store.KindRevise {
			r.revised(ctx, t.ID)
		} else if r.Observer != nil {
			r.Observer.Published(res.Error == "")
		}
		r.Hub.Notify(t.ID)
		r.Log.Info("publish finished", "task", t.ID, "url", res.URL, "error", res.Error)
	}()
}

// publish runs `zenith publish` in its own sandbox: a fresh clone of the
// base branch, plus the task's commit from its stored bundle. This is the
// only zenith process that gets the code host token.
func (r *Runner) publish(parent context.Context, t store.Task, o PublishOptions) store.PublishOutcome {
	failed := func(format string, args ...any) store.PublishOutcome {
		return store.PublishOutcome{Error: fmt.Sprintf(format, args...)}
	}
	if t.Branch == "" || t.CommitSHA == "" || len(t.Result) == 0 {
		return failed("the task has no commit to publish")
	}
	if err := r.executorAllowed(); err != nil {
		return failed("%v", err)
	}
	g, err := r.target(parent, t)
	if err != nil {
		return failed("%v", err)
	}
	bundle, err := r.Store.TaskBundle(parent, t.ID)
	if err != nil {
		return failed("the task's commit was not kept: %v", err)
	}
	// The bundle holds only the task's own commits, so the clone needs the
	// commit they start from.
	var res protocol.Result
	if err := json.Unmarshal(t.Result, &res); err != nil {
		return failed("the task's result is not valid: %v", err)
	}
	ctx, cancel := context.WithTimeout(parent, publishTimeout)
	defer cancel()
	if t.Image == "" {
		t.Image = r.Cfg.Image
	}
	job := r.job(t.ID+"-publish", t, g, res.BaseSHA)
	if t.Kind == store.KindRevise {
		job.BaseBranch = t.Branch // the commits it builds on are only there
	}
	sb, err := r.Exec.Prepare(ctx, job)
	if err != nil {
		return failed("could not prepare the publish sandbox: %v", redactToken(err.Error(), g))
	}
	defer func() { _ = sb.Close(context.WithoutCancel(parent)) }()
	if err := sb.WriteFile(ctx, "task.bundle", bundle); err != nil {
		return failed("%v", err)
	}
	if err := sb.WriteFile(ctx, "result.json", t.Result); err != nil {
		return failed("%v", err)
	}
	// Not into the branch: a revise task's is checked out. zenith publish
	// pushes the commit by its SHA.
	if _, err := sb.Git(ctx, "fetch", "--quiet", "--no-tags", "/workspace/task.bundle", "refs/heads/"+t.Branch+":refs/zenith/task"); err != nil {
		return failed("could not restore the task's commit: %v", err)
	}

	args := []string{"publish", "--result", "/workspace/result.json", "--workspace", executor.Workspace,
		"--remote", g.cloneURL, "--platform", g.host.Platform, "--base", t.BaseBranch, "--timeout", (publishTimeout - time.Minute).String()}
	if g.host.APIURL != "" {
		args = append(args, "--api-url", g.host.APIURL)
	}
	if o.Draft {
		args = append(args, "--draft")
	}
	if o.Title != "" {
		args = append(args, "--title", o.Title)
	}
	if o.AllowSecrets {
		args = append(args, "--allow-secrets")
	}
	tokenVar := "ZENITH_GITHUB_TOKEN"
	if g.host.Platform == store.PlatformGitLab {
		tokenVar = "ZENITH_GITLAB_TOKEN"
	}
	var out bytes.Buffer
	exit, logs, err := sb.Run(ctx, args, map[string]string{tokenVar: g.token}, func(line []byte) {
		out.Write(line)
		out.WriteByte('\n')
	})
	switch {
	case err != nil:
		return failed("publish: %v", redactToken(err.Error(), g))
	case exit != 0:
		return failed("%s", redactToken(lastLine(logs), g))
	}
	var oc outcome
	if err := json.Unmarshal(out.Bytes(), &oc); err != nil || oc.URL == "" {
		return failed("zenith publish gave no pull request: %s", truncate(out.String(), 300))
	}
	return store.PublishOutcome{URL: oc.URL, Number: oc.Number, Draft: oc.Draft}
}

// redactToken removes the host token (and the header built from it) from
// text shown to people.
func redactToken(s string, g target) string {
	if len(g.token) >= 8 {
		s = strings.ReplaceAll(s, g.header, "[redacted]")
		s = strings.ReplaceAll(s, g.token, "[redacted]")
	}
	return s
}

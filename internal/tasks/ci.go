package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/secrets"
	"github.com/divmora/zenith-console/internal/store"
)

const (
	// maxCIAttempts is how many fixes are tried until CI passes.
	maxCIAttempts = 2
	// maxCILogs is how many failed jobs' logs one fix gets.
	maxCILogs = 5
)

// checkAllCI looks at the CI of the open pull requests that are due, in
// repositories with FixCI, and starts fixes.
func (r *Runner) checkAllCI(ctx context.Context) {
	before := r.Now().Add(-r.Cfg.PullRequestEvery)
	for ctx.Err() == nil {
		due, err := r.Store.ClaimCIChecks(ctx, before, 10)
		if err != nil {
			r.Log.Warn("find pull requests whose CI to check", "error", err)
			return
		}
		if len(due) == 0 {
			return
		}
		for _, pr := range due {
			if ctx.Err() != nil {
				return
			}
			if err := r.checkCI(ctx, pr); err != nil {
				r.Log.Warn("check a pull request's CI", "url", pr.URL, "error", err)
			}
		}
	}
}

// checkCI looks at one pull request that no task works on. All it needs to
// know about earlier attempts is in the store, so a restart loses nothing.
func (r *Runner) checkCI(ctx context.Context, pr store.PullRequest) error {
	g, err := r.target(ctx, store.Task{HostID: pr.HostID, RepoPath: pr.RepoPath})
	if err != nil {
		return err
	}
	redacted := func(err error) error { return errors.New(redactToken(err.Error(), g)) }
	client := r.hostClient()
	now, err := client.PullRequest(ctx, g.token, g.host, pr.RepoPath, pr.Number)
	if err != nil {
		return redacted(err)
	}
	if now.State != store.PROpen {
		return r.Store.SetPullRequestState(ctx, pr.ID, now.State)
	}
	ci, err := client.CI(ctx, g.token, g.host, pr.RepoPath, now)
	if err != nil {
		return redacted(err)
	}
	if ci.State == hosts.CIPassed && (pr.CIAttempts > 0 || pr.CIStopped) {
		return r.Store.ResetCIFixes(ctx, pr.ID)
	}
	if ci.State != hosts.CIFailed || pr.CIStopped || len(ci.Failed) == 0 {
		return nil
	}

	var last store.Task // the attempt at this very result, if any
	if ci.Key == pr.CIKey {
		if last, err = r.Store.GetTask(ctx, pr.CITaskID); errors.Is(err, store.ErrNotFound) {
			return nil // it was deleted: long ago
		} else if err != nil {
			return err
		}
		if last.Status == store.TaskCancelled || last.PublishState == store.PublishDone {
			return nil // a person stopped it, or its commit's CI has yet to start
		}
	}
	failed, err := client.OnlyHere(ctx, g.token, g.host, pr.RepoPath, pr.BaseBranch, ci.Failed)
	if err != nil {
		return redacted(err)
	}
	if len(failed) == 0 {
		return nil
	}
	nothing := last.Status == store.TaskDone && last.CommitSHA == ""
	if nothing || pr.CIAttempts >= maxCIAttempts {
		if last.ID == "" {
			last, _ = r.Store.GetTask(ctx, pr.CITaskID) // only for the link
		}
		// First the comment: when it fails, the next check tries again.
		issue := hosts.Issue{Host: g.host, RepoPath: pr.RepoPath, Number: pr.Number, PullRequest: true}
		if err := client.Comment(ctx, g.token, issue, r.ciStopComment(pr, last, failed, nothing)); err != nil {
			return redacted(err)
		}
		return r.Store.StopCIFixes(ctx, pr.ID)
	}

	in := store.ReviseInput{}
	var logErr error
	for _, j := range failed[:min(len(failed), maxCILogs)] {
		text, err := client.JobLog(ctx, g.token, g.host, pr.RepoPath, j)
		if err != nil {
			logErr = err
			continue
		}
		if text = r.cleanLog(text, g); strings.TrimSpace(text) != "" {
			in.Logs = append(in.Logs, store.CILog{Name: j.Name, Text: text})
		}
	}
	if len(in.Logs) == 0 {
		if logErr == nil {
			logErr = errors.New("the logs are empty")
		}
		return fmt.Errorf("read the logs of the failed jobs: %w", redacted(logErr))
	}
	t, err := r.Store.StartCIFix(ctx, pr, ci.Key, store.Task{Source: store.SourceCI, Prompt: ciPrompt(pr), CreatedBy: "zenith-console"}, in)
	if errors.Is(err, store.ErrConflict) {
		return nil // something else started on it
	}
	if err != nil {
		return err
	}
	_ = r.Store.Audit(ctx, "zenith-console", "task.create", t.ID, map[string]any{"repo": pr.RepoPath, "pull_request": pr.URL, "via": "ci", "attempt": pr.CIAttempts + 1})
	r.Wake()
	return nil
}

// cleanLog hides secrets in a CI log: those the console knows, and what
// looks like one. zenith does it again for the model.
func (r *Runner) cleanLog(s string, g target) string {
	s = redactToken(s, g)
	for _, v := range r.passEnv() {
		if len(v) >= 16 {
			s = strings.ReplaceAll(s, v, secrets.Redacted)
		}
	}
	return secrets.NewRedactor().Redact(s)
}

// ciPrompt is the text of a task that fixes CI. The jobs' names are left to
// the logs, which zenith treats as untrusted.
func ciPrompt(pr store.PullRequest) string {
	return fmt.Sprintf("Fix the failing CI of pull request #%d\n\n"+
		"The logs of the failed jobs are given. Find out why they failed and fix the cause. Don't skip, remove or weaken a test or a check to "+
		"make it pass. If this pull request isn't the cause (a flaky test, a network problem, a missing secret), change nothing and say why.", pr.Number)
}

// ciStopComment says on the pull request that a person has to look at its
// CI. last is the last attempt (its ID is empty when unknown); nothing means
// that it found nothing to change.
func (r *Runner) ciStopComment(pr store.PullRequest, last store.Task, failed []hosts.CIJob, nothing bool) string {
	var b strings.Builder
	if nothing {
		b.WriteString("Zenith looked at the failing CI and found nothing to change in this pull request.")
		var res protocol.Result
		if json.Unmarshal(last.Result, &res) == nil && res.Summary != "" {
			b.WriteString("\n\n" + quote(res.Summary))
		}
	} else {
		fmt.Fprintf(&b, "Zenith tried %d times to fix the CI of this pull request and stopped.", pr.CIAttempts)
		if last.PublishState == store.PublishFailed {
			b.WriteString(" The last fix could not be pushed.")
		}
	}
	b.WriteString("\n\nStill failing:\n" + hosts.JobNames(failed))
	b.WriteString("\nZenith looks at it again once CI has passed.")
	if link := r.taskLink(last); last.ID != "" && link != "" {
		b.WriteString(" The last attempt: " + link)
	}
	return b.String()
}

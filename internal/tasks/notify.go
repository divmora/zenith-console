package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/store"
)

// NotifyIssue comments on the issue a task came from, in the background:
// "created" when the runner starts it, "finished" when a run ends (a plan,
// a result or a failure), "published" when its pull request opens. Tasks
// started in the console have no issue and are skipped. A task's comments
// are posted one at a time, in the order asked for.
func (r *Runner) NotifyIssue(t store.Task, kind string) {
	if t.Source != store.SourceIssue || t.IssueNumber == 0 {
		return
	}
	r.init()
	r.notifyMu.Lock()
	defer r.notifyMu.Unlock()
	if r.notifyQ == nil {
		r.notifyQ = map[string][]string{}
	}
	busy := len(r.notifyQ[t.ID]) > 0
	r.notifyQ[t.ID] = append(r.notifyQ[t.ID], kind)
	if busy {
		return // the task's worker posts it after the ones before
	}
	ctx := r.baseCtx()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			r.notifyMu.Lock()
			q := r.notifyQ[t.ID]
			if len(q) == 0 {
				delete(r.notifyQ, t.ID)
				r.notifyMu.Unlock()
				return
			}
			next := q[0]
			r.notifyMu.Unlock()
			r.postComment(ctx, t, next)
			r.notifyMu.Lock()
			r.notifyQ[t.ID] = r.notifyQ[t.ID][1:]
			r.notifyMu.Unlock()
		}
	}()
}

func (r *Runner) postComment(parent context.Context, t store.Task, kind string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), time.Minute)
	defer cancel()
	// Read the task again: the caller's copy may predate the outcome.
	if fresh, err := r.Store.GetTask(ctx, t.ID); err == nil {
		t = fresh
	}
	body := r.issueComment(t, kind)
	if body == "" {
		return
	}
	g, err := r.target(ctx, t)
	if err != nil {
		r.Log.Warn("comment on issue", "task", t.ID, "error", err)
		return
	}
	client := r.Hosts
	if client == nil {
		client = hosts.New()
	}
	issue := hosts.Issue{Host: g.host, RepoPath: t.RepoPath, ProjectID: t.ProjectID, Number: t.IssueNumber}
	if err := client.Comment(ctx, g.token, issue, body); err != nil {
		r.Log.Warn("comment on issue", "task", t.ID, "issue", t.IssueNumber, "error", redactToken(err.Error(), g))
	}
}

func (r *Runner) taskLink(t store.Task) string {
	if r.PublicURL == "" {
		return ""
	}
	return strings.TrimRight(r.PublicURL, "/") + "/tasks/" + t.ID
}

// issueComment is the text for kind; "" posts nothing.
func (r *Runner) issueComment(t store.Task, kind string) string {
	link := r.taskLink(t)
	follow := ""
	if link != "" {
		follow = " " + link
	}
	var res protocol.Result
	_ = json.Unmarshal(t.Result, &res)
	switch kind {
	case "created":
		s := "Zenith is on it."
		if t.ApprovePlan {
			s += " It will propose a plan first."
		}
		if link != "" {
			s += " Follow it here: " + link
		}
		return s
	case "published":
		if t.PRURL == "" {
			return ""
		}
		return fmt.Sprintf("Pull request opened: %s", t.PRURL)
	}
	switch t.Status {
	case store.TaskAwaitingApproval:
		s := "Zenith proposes this plan:\n\n" + quote(res.Plan) + "\n\nApprove it or ask for changes in the console."
		return s + follow
	case store.TaskDone:
		var b strings.Builder
		if t.CommitSHA == "" {
			b.WriteString("Zenith finished without changing anything.")
		} else {
			fmt.Fprintf(&b, "Zenith finished: the change is on branch `%s`, not pushed yet.", t.Branch)
		}
		if res.Summary != "" {
			b.WriteString("\n\n" + quote(res.Summary))
		}
		switch {
		case res.Verified != nil && *res.Verified:
			b.WriteString("\n\nzenith's checks passed.")
		case res.Verified != nil:
			b.WriteString("\n\nzenith could not verify the change.")
		}
		if t.CommitSHA != "" {
			b.WriteString("\n\nReview the change and open a pull request in the console." + follow)
		}
		return b.String()
	case store.TaskCancelled:
		return "The task was cancelled." + follow
	default:
		why := t.Error
		if why == "" {
			why = string(res.Status)
		}
		return "Zenith could not finish this: " + truncate(why, 500) + follow
	}
}

// quote renders text as a Markdown block quote.
func quote(s string) string {
	s = strings.TrimSpace(truncate(s, 4000))
	if s == "" {
		return ""
	}
	return "> " + strings.ReplaceAll(s, "\n", "\n> ")
}

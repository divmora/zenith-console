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

// pullRequest is t's pull request on its host, with the client and what is
// needed to post there.
func (r *Runner) pullRequest(ctx context.Context, t store.Task) (*hosts.Client, target, hosts.Issue, error) {
	g, err := r.target(ctx, t)
	client := r.Hosts
	if client == nil {
		client = hosts.New()
	}
	return client, g, hosts.Issue{Host: g.host, RepoPath: t.RepoPath, ProjectID: t.ProjectID, Number: t.PRNumber, PullRequest: true}, err
}

// AcknowledgeComments shows on the review comments that Zenith got them,
// in the background. A review's summary can't have reactions.
func (r *Runner) AcknowledgeComments(t store.Task, comments []store.ReviewComment) {
	r.init()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.baseCtx()), time.Minute)
		defer cancel()
		client, g, pr, err := r.pullRequest(ctx, t)
		if err != nil {
			r.Log.Warn("acknowledge review comments", "task", t.ID, "error", err)
			return
		}
		for _, c := range comments {
			id := strings.TrimPrefix(c.ID, store.GeneralCommentPrefix)
			if strings.HasPrefix(id, store.ReviewSummaryPrefix) {
				continue
			}
			if err := client.Acknowledge(ctx, g.token, pr, id, c.Kind == store.CommentThread); err != nil {
				r.Log.Warn("acknowledge a review comment", "task", t.ID, "comment", c.ID, "error", redactToken(err.Error(), g))
				return // most likely the token may not: once is enough
			}
		}
	}()
}

// CancelledQueued tells the reviewers that a task was cancelled before it
// started.
func (r *Runner) CancelledQueued(t store.Task) {
	if t.Kind == store.KindRevise {
		r.init()
		r.revised(r.baseCtx(), t.ID)
	}
}

// answerReview tells the reviewers what became of their comments, once t
// ended and its commit, if any, was pushed or refused. Comments in threads
// are answered there, the others together in one comment on the pull
// request, and so is a task that failed.
func (r *Runner) answerReview(parent context.Context, t store.Task) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Minute)
	defer cancel()
	client, g, pr, err := r.pullRequest(ctx, t)
	if err != nil {
		r.Log.Warn("answer review comments", "task", t.ID, "error", err)
		return
	}
	warn := func(err error) {
		if err != nil {
			r.Log.Warn("answer review comments", "task", t.ID, "error", redactToken(err.Error(), g))
		}
	}
	follow := ""
	if link := r.taskLink(t); link != "" {
		follow = " " + link
	}
	if why := reviewFailure(t); why != "" {
		warn(client.Comment(ctx, g.token, pr, why+follow))
		return
	}
	in, err := r.Store.TaskReviseInput(ctx, t.ID)
	if err != nil {
		warn(err)
		return
	}
	var res protocol.Result
	_ = json.Unmarshal(t.Result, &res)
	handled := map[string]protocol.HandledComment{}
	for _, c := range res.Comments {
		handled[c.ID] = c
	}
	var general []string
	for _, c := range in.Comments {
		answer := reviewAnswer(handled[c.ID], res)
		if c.Kind == store.CommentThread {
			warn(client.Reply(ctx, g.token, pr, c.ReplyTo, answer))
			continue
		}
		general = append(general, quote(truncate(firstLine(c.Body), 200))+"\n\n"+answer)
	}
	if len(general) > 0 {
		warn(client.Comment(ctx, g.token, pr, strings.Join(general, "\n\n---\n\n")))
	}
}

// reviewFailure is the comment for a task that could not act on the review
// comments; "" when it could.
func reviewFailure(t store.Task) string {
	switch {
	case t.Status == store.TaskCancelled:
		return "The task for these review comments was stopped. Nothing was changed."
	case t.Status != store.TaskDone:
		why := t.Error
		if why == "" {
			why = t.Status
		}
		return "Zenith could not act on the review comments: " + truncate(why, 500)
	case t.CommitSHA == "" || t.PublishState == store.PublishDone:
		return ""
	case strings.Contains(t.PublishError, "has commits this run has not seen"):
		return "The branch got new commits while Zenith worked on the review comments, so it pushed nothing. Comment again to have it start from them."
	default:
		return "Zenith made a change for the review comments but could not push it: " + truncate(t.PublishError, 500)
	}
}

// reviewAnswer is the reply to one review comment. The note is the
// model's, so it is quoted.
func reviewAnswer(c protocol.HandledComment, res protocol.Result) string {
	var s string
	switch c.Outcome {
	case protocol.CommentChanged:
		s = "Done in " + truncateSHA(res.CommitSHA) + "."
		if res.Verified != nil && !*res.Verified {
			s += " Zenith could not verify the change with the repository's checks."
		}
	case protocol.CommentNotChanged:
		s = "Zenith changed nothing for this."
	default:
		return "Zenith ended without saying what it did about this."
	}
	if note := quote(c.Note); note != "" {
		s += "\n\n" + note
	}
	return s
}

func truncateSHA(s string) string { return fmt.Sprintf("%.12s", s) }

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

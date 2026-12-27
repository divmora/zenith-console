package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/store"
)

// DefaultReviewWait is how long a task for review comments waits before it
// starts, counted from the last comment it got. GitLab sends each comment of
// a review on its own, so this is what makes them one task.
const DefaultReviewWait = 10 * time.Second

const (
	// How much of a thread a reply takes along.
	maxThreadComments = 10
	maxThreadComment  = 2000 // bytes of each
)

// reviewEvent is a comment or a review on a pull request, read from a
// webhook.
type reviewEvent struct {
	RepoPath  string
	ProjectID string // GitLab
	Number    int
	Open      bool
	Login     string
	Bot       bool
	UserID    int64 // GitLab

	// ReviewID is set for GitHub reviews: the comments on the code are then
	// read from the API, so that all of one review come together.
	ReviewID int64
	// CodeComment is the one comment a GitHub event of a review is about.
	CodeComment *string
	// ChangesRequested: Body is the text of a review that asks for changes.
	ChangesRequested bool

	// The comment itself; for a GitHub review its summary.
	CommentID string
	Body      string
	Path      string // GitLab: the file it is on
	Line      int
	Thread    string // GitLab: the discussion, when it is a thread
}

// parseReview reads comments and reviews on pull requests; nil means the
// event is something else.
func parseReview(platform, event string, body []byte) (*reviewEvent, error) {
	switch {
	case platform == store.PlatformGitHub && (event == "issue_comment" || event == "pull_request_review" || event == "pull_request_review_comment"):
		return parseGitHubReview(event, body)
	case platform == store.PlatformGitLab && event == "Note Hook":
		return parseGitLabReview(body)
	}
	return nil, nil
}

func parseGitHubReview(event string, body []byte) (*reviewEvent, error) {
	type user struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	var p struct {
		Action string `json:"action"`
		Issue  struct {
			Number      int             `json:"number"`
			State       string          `json:"state"`
			PullRequest json.RawMessage `json:"pull_request"`
		} `json:"issue"`
		PullRequest struct {
			Number int    `json:"number"`
			State  string `json:"state"`
		} `json:"pull_request"`
		Comment struct {
			ID       int64  `json:"id"`
			ReviewID int64  `json:"pull_request_review_id"`
			Body     string `json:"body"`
			User     user   `json:"user"`
		} `json:"comment"`
		Review struct {
			ID    int64  `json:"id"`
			State string `json:"state"`
			Body  string `json:"body"`
			User  user   `json:"user"`
		} `json:"review"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	ev := &reviewEvent{RepoPath: p.Repository.FullName, Number: p.PullRequest.Number, Open: p.PullRequest.State == "open"}
	who := p.Comment.User
	switch event {
	case "issue_comment":
		if p.Action != "created" || len(p.Issue.PullRequest) == 0 || string(p.Issue.PullRequest) == "null" {
			return nil, nil
		}
		ev.Number, ev.Open = p.Issue.Number, p.Issue.State == "open"
		ev.CommentID, ev.Body = strconv.FormatInt(p.Comment.ID, 10), p.Comment.Body
	case "pull_request_review":
		if p.Action != "submitted" || p.Review.ID == 0 {
			return nil, nil
		}
		who = p.Review.User
		ev.ReviewID, ev.Body, ev.ChangesRequested = p.Review.ID, p.Review.Body, strings.EqualFold(p.Review.State, "changes_requested")
	case "pull_request_review_comment":
		// GitHub also sends pull_request_review for these, single comments
		// and replies included. Whichever comes first starts the task; the
		// review's own text is only in the other event, so the comment's
		// is not passed on here.
		if p.Action != "created" || p.Comment.ReviewID == 0 {
			return nil, nil
		}
		ev.ReviewID, ev.CodeComment = p.Comment.ReviewID, &p.Comment.Body
	}
	ev.Login, ev.Bot = who.Login, who.Type == "Bot"
	return ev, nil
}

func parseGitLabReview(body []byte) (*reviewEvent, error) {
	var p struct {
		User struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
		Project struct {
			ID                int64  `json:"id"`
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
		Note struct {
			ID           int64  `json:"id"`
			Note         string `json:"note"`
			NoteableType string `json:"noteable_type"`
			Type         string `json:"type"` // DiffNote, DiscussionNote, or null for a plain comment
			Action       string `json:"action"`
			System       bool   `json:"system"`
			Internal     bool   `json:"internal"`
			DiscussionID string `json:"discussion_id"`
			Position     *struct {
				NewPath string `json:"new_path"`
				OldPath string `json:"old_path"`
				NewLine int    `json:"new_line"`
			} `json:"position"`
		} `json:"object_attributes"`
		MergeRequest struct {
			IID   int    `json:"iid"`
			State string `json:"state"`
		} `json:"merge_request"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	n := p.Note
	// Older GitLab versions send no action, and nothing for edits.
	// An internal comment is not for everyone who can read the commit and
	// the reply it would lead to.
	if n.NoteableType != "MergeRequest" || n.System || n.Internal || n.Action != "" && n.Action != "create" {
		return nil, nil
	}
	ev := &reviewEvent{RepoPath: p.Project.PathWithNamespace, ProjectID: strconv.FormatInt(p.Project.ID, 10),
		Number: p.MergeRequest.IID, Open: p.MergeRequest.State == "opened", Login: p.User.Username, UserID: p.User.ID,
		CommentID: strconv.FormatInt(n.ID, 10), Body: n.Note}
	if n.Type == "DiffNote" || n.Type == "DiscussionNote" {
		ev.Thread = n.DiscussionID
	}
	if pos := n.Position; pos != nil && n.Type == "DiffNote" {
		ev.Path, ev.Line = pos.NewPath, pos.NewLine
		if ev.Path == "" {
			ev.Path = pos.OldPath
		}
	}
	return ev, nil
}

// commandText is what follows "/zenith" in a comment that starts with it.
func commandText(comment string) (string, bool) {
	comment = strings.TrimSpace(strings.ReplaceAll(comment, "\r\n", "\n"))
	rest, found := strings.CutPrefix(comment, Command)
	if !found || rest != "" && !strings.ContainsAny(rest[:1], " \t\n") {
		return "", false
	}
	return rest, true
}

// threadBody is what the agent gets for a reply in a thread: the request,
// and what was said before it.
func threadBody(text string, before []hosts.DiffComment) string {
	text = strings.TrimSpace(text)
	if len(before) == 0 {
		return text
	}
	if text == "" {
		text = "Do what this thread asks for."
	}
	var b strings.Builder
	b.WriteString(text + "\n\nThis is a reply in a thread. The comments before it:")
	for _, c := range before[max(0, len(before)-maxThreadComments):] {
		s := strings.TrimSpace(c.Body)
		if len(s) > maxThreadComment {
			s = strings.ToValidUTF8(s[:maxThreadComment], "") + " [cut off]"
		}
		fmt.Fprintf(&b, "\n\n%s wrote:\n%s", c.Author, s)
	}
	return b.String()
}

// reviewComments picks what ev asks Zenith to do. all: comments that start
// a thread on the code count without the command, and so does the text of a
// review that requests changes. Replies and the pull request's conversation
// always need the command, so a "thanks" starts nothing.
func (s *Server) reviewComments(ctx context.Context, token string, pr hosts.Issue, ev *reviewEvent, all bool) ([]store.ReviewComment, error) {
	if ev.ReviewID != 0 {
		return s.gitHubReview(ctx, token, pr, ev, all)
	}
	c := store.ReviewComment{Kind: store.CommentGeneral,
		Comment: protocol.Comment{ID: store.GeneralCommentPrefix + ev.CommentID, Author: ev.Login, Path: ev.Path, Line: ev.Line, Body: ev.Body}}
	text, command := commandText(ev.Body)
	if !command && (!all || ev.Path == "") {
		return nil, nil
	}
	if command {
		c.Body = strings.TrimSpace(text)
	}
	if ev.Thread != "" {
		c.ID, c.Kind, c.ReplyTo = ev.CommentID, store.CommentThread, ev.Thread
		notes, err := s.hostClient().Discussion(ctx, token, pr, ev.Thread)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(notes, func(n hosts.DiffComment) bool { return strconv.FormatInt(n.ID, 10) == ev.CommentID }); i >= 0 {
			notes = notes[:i]
		}
		if !command && len(notes) > 0 {
			return nil, nil
		}
		c.Body = threadBody(c.Body, notes)
	}
	if c.Body == "" {
		return nil, nil
	}
	return []store.ReviewComment{c}, nil
}

// gitHubReview is reviewComments for a GitHub review: its comments on the
// code and its summary.
func (s *Server) gitHubReview(ctx context.Context, token string, pr hosts.Issue, ev *reviewEvent, all bool) ([]store.ReviewComment, error) {
	list, err := s.hostClient().PullComments(ctx, token, pr)
	if err != nil {
		return nil, err
	}
	slices.Reverse(list) // oldest first
	var out []store.ReviewComment
	if text, command := commandText(ev.Body); command || all && ev.ChangesRequested {
		if !command {
			text = ev.Body
		}
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, store.ReviewComment{Kind: store.CommentGeneral,
				Comment: protocol.Comment{ID: store.ReviewSummaryPrefix + strconv.FormatInt(ev.ReviewID, 10), Author: ev.Login, Body: text}})
		}
	}
	for i, x := range list {
		text, command := commandText(x.Body)
		if x.ReviewID != ev.ReviewID || !command && (!all || x.InReplyTo != 0) {
			continue
		}
		if !command {
			text = x.Body
		}
		thread := x.ID
		var before []hosts.DiffComment
		if x.InReplyTo != 0 {
			thread = x.InReplyTo
			for _, y := range list[:i] {
				if y.ID == thread || y.InReplyTo == thread {
					before = append(before, y)
				}
			}
		}
		if text = threadBody(text, before); text == "" {
			continue
		}
		out = append(out, store.ReviewComment{Kind: store.CommentThread, ReplyTo: strconv.FormatInt(thread, 10),
			Comment: protocol.Comment{ID: strconv.FormatInt(x.ID, 10), Author: x.Author, Path: x.Path, Line: x.Line, DiffHunk: x.DiffHunk, Body: text}})
	}
	return out, nil
}

// mayRevise says why the commenter may not give Zenith work ("" = they
// may): bots, and people without write access.
func (s *Server) mayRevise(ctx context.Context, token string, h store.Host, ev *reviewEvent) (string, error) {
	const needs = "the commenter needs write access"
	c := s.hostClient()
	if h.Platform == store.PlatformGitHub {
		ok, err := c.GitHubCanWrite(ctx, token, h, ev.RepoPath, ev.Login)
		if err != nil || !ok {
			return needs, err
		}
		return "", nil
	}
	lvl, err := c.GitLabAccess(ctx, token, h, ev.ProjectID, ev.UserID)
	if err != nil || lvl < hosts.GitLabDeveloper {
		return needs, err
	}
	bot, err := c.GitLabBot(ctx, token, h, ev.UserID)
	if err != nil || bot {
		return "bots can't start tasks", err
	}
	return "", nil
}

// startFromReview gives the review comments of ev to Zenith, when they are
// on a pull request the console opened.
func (s *Server) startFromReview(w http.ResponseWriter, r *http.Request, h store.Host, ev *reviewEvent) {
	ctx := r.Context()
	ignored := func(why string) {
		s.Metrics.webhook(h.Platform, "ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored: " + why})
	}
	if ev.Bot {
		ignored("bots can't start tasks")
		return
	}
	repo, err := s.Store.FindRepo(ctx, h.ID, ev.RepoPath)
	if errors.Is(err, store.ErrNotFound) {
		ignored("repository not allowed")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	pr, err := s.Store.FindPullRequest(ctx, repo.ID, ev.Number)
	if errors.Is(err, store.ErrNotFound) {
		ignored("not a pull request this console opened")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if !ev.Open {
		ignored("the pull request is not open")
		return
	}
	failed := func(what string, err error) {
		s.Log.Warn("webhook: "+what, "repo", repo.Path, "pull_request", ev.Number, "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not " + what})
	}
	if ev.CodeComment != nil && !repo.AllReviewComments {
		if _, command := commandText(*ev.CodeComment); !command {
			ignored("nothing asks for a change") // saves reading the whole review for each comment
			return
		}
	}
	token := s.getenv(h.TokenEnv)
	on := hosts.Issue{Host: h, RepoPath: repo.Path, ProjectID: ev.ProjectID, Number: ev.Number}
	comments, err := s.reviewComments(ctx, token, on, ev, repo.AllReviewComments)
	if err != nil {
		failed("read the review comments", err)
		return
	}
	if len(comments) == 0 {
		ignored("nothing asks for a change")
		return
	}
	why, err := s.mayRevise(ctx, token, h, ev)
	if err != nil {
		failed("check the commenter's access", err)
		return
	}
	if why != "" {
		ignored(why)
		return
	}
	by := h.Platform + ":" + ev.Login
	wait := s.ReviewWait
	if wait == 0 {
		wait = DefaultReviewWait
	}
	t := store.Task{Prompt: fmt.Sprintf("Address the review comments on pull request #%d", ev.Number), CreatedBy: by, ProjectID: ev.ProjectID}
	var ids []string
	for part := range slices.Chunk(comments, store.MaxTaskComments) {
		q, fresh, err := s.Store.QueueReviewComments(ctx, pr.ID, t, part, time.Now().Add(wait))
		if err != nil {
			s.serverError(w, err)
			return
		}
		if fresh == 0 {
			continue // GitHub's other event for this review had them
		}
		ids = append(ids, q.ID)
		_ = s.Store.Audit(ctx, by, "task.review_comments", q.ID, map[string]any{"repo": repo.Path, "pull_request": ev.Number, "comments": fresh, "via": "webhook"})
		if s.Tasks != nil {
			s.Tasks.AcknowledgeComments(q, part)
			s.Tasks.Hub.Notify(q.ID)
		}
	}
	if len(ids) == 0 {
		s.Metrics.webhook(h.Platform, "duplicate")
		writeJSON(w, http.StatusOK, map[string]string{"status": "already handled"})
		return
	}
	s.Metrics.webhook(h.Platform, "task")
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "task queued", "task": ids[0]})
}

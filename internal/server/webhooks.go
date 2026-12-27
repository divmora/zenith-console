package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/store"
)

// Command starts a task from an issue comment: "/zenith <what to do>",
// "/zenith plan <what to do>" (plan review first), or "/zenith <persona>".
const Command = "/zenith"

// DefaultTriggerLabel starts a task when added to an issue.
const DefaultTriggerLabel = "zenith"

// personas are zenith's built-in personas, usable as "/zenith sentinel".
var personas = []string{"sentinel", "bolt", "palette", "sweeper", "probe", "scribe"}

const maxWebhookBody = 5 << 20

// trigger is a request to start a task, read from a webhook.
type trigger struct {
	RepoPath    string
	ProjectID   string // GitLab
	IssueNumber int
	IssueURL    string
	Title, Body string
	User        string // "github:login" or "gitlab:username"
	// Text is what the comment asked for (empty for a label: the issue is
	// the task).
	Text        string
	ApprovePlan bool
	Persona     string
	// GitLabUserID is checked for developer access (comments only).
	GitLabUserID int64
}

func (s *Server) triggerLabel() string {
	if s.TriggerLabel != "" {
		return s.TriggerLabel
	}
	return DefaultTriggerLabel
}

// webhook receives GitHub and GitLab events for one code host. No session:
// the request is authenticated by the host's webhook secret.
func (s *Server) webhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || err == nil && h.WebhookSecretEnv == "" {
		notFound(w, "webhook")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	secret := s.getenv(h.WebhookSecretEnv)
	if secret == "" {
		s.Log.Warn("webhook secret not set", "host", h.Name, "env", h.WebhookSecretEnv)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the console has no webhook secret for this host"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil || len(body) > maxWebhookBody {
		badRequest(w, "body too large")
		return
	}
	var event, delivery string
	switch h.Platform {
	case store.PlatformGitHub:
		if !validGitHubSignature(secret, body, r.Header.Get("X-Hub-Signature-256")) {
			s.Metrics.webhook(h.Platform, "rejected")
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "bad signature"})
			return
		}
		event, delivery = r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
	case store.PlatformGitLab:
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gitlab-Token")), []byte(secret)) != 1 {
			s.Metrics.webhook(h.Platform, "rejected")
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "bad token"})
			return
		}
		event, delivery = r.Header.Get("X-Gitlab-Event"), r.Header.Get("X-Gitlab-Event-UUID")
	}
	if event == "ping" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "pong"})
		return
	}
	if delivery != "" {
		fresh, err := s.Store.NewDelivery(ctx, h.ID, delivery)
		if err != nil {
			s.serverError(w, err)
			return
		}
		if !fresh {
			s.Metrics.webhook(h.Platform, "duplicate")
			writeJSON(w, http.StatusOK, map[string]string{"status": "already handled"})
			return
		}
	}
	ev, err := parseReview(h.Platform, event, body)
	if err != nil {
		badRequest(w, "unreadable event: "+err.Error())
		return
	}
	if ev != nil {
		s.startFromReview(w, r, h, ev)
		return
	}
	var tr *trigger
	switch h.Platform {
	case store.PlatformGitHub:
		tr, err = parseGitHub(event, body, s.triggerLabel())
	case store.PlatformGitLab:
		tr, err = parseGitLab(event, body, s.triggerLabel())
	}
	if err != nil {
		badRequest(w, "unreadable event: "+err.Error())
		return
	}
	if tr == nil {
		s.Metrics.webhook(h.Platform, "ignored")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored"})
		return
	}
	s.startFromIssue(w, r, h, tr)
}

func validGitHubSignature(secret string, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(m.Sum(nil), sig)
}

// parseCommand reads "/zenith [plan] [persona] [text]" from a comment.
// ok is false when the comment is not a command.
func parseCommand(comment string) (text string, plan bool, persona string, ok bool) {
	rest, ok := commandText(comment)
	if !ok {
		return "", false, "", false
	}
	word, after := popWord(rest)
	if strings.EqualFold(word, "plan") {
		plan, rest = true, after
		word, after = popWord(rest)
	}
	if slices.Contains(personas, strings.ToLower(word)) {
		persona, rest = strings.ToLower(word), after
	}
	return strings.TrimSpace(rest), plan, persona, true
}

// popWord splits off the first word (up to a space, tab or newline).
func popWord(s string) (word, rest string) {
	s = strings.TrimLeft(s, " \t")
	i := strings.IndexAny(s, " \t\n")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}

func parseGitHub(event string, body []byte, label string) (*trigger, error) {
	type issue struct {
		Number      int             `json:"number"`
		Title       string          `json:"title"`
		Body        string          `json:"body"`
		HTMLURL     string          `json:"html_url"`
		PullRequest json.RawMessage `json:"pull_request"`
		State       string          `json:"state"`
	}
	var p struct {
		Action string `json:"action"`
		Label  struct {
			Name string `json:"name"`
		} `json:"label"`
		Issue   issue `json:"issue"`
		Comment struct {
			Body              string `json:"body"`
			AuthorAssociation string `json:"author_association"`
			User              struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
		} `json:"comment"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Sender struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"sender"`
	}
	if event != "issues" && event != "issue_comment" {
		return nil, nil
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	// Pull requests are issues to GitHub; parseReview has their comments.
	if len(p.Issue.PullRequest) > 0 && string(p.Issue.PullRequest) != "null" {
		return nil, nil
	}
	tr := &trigger{RepoPath: p.Repository.FullName, IssueNumber: p.Issue.Number, IssueURL: p.Issue.HTMLURL, Title: p.Issue.Title, Body: p.Issue.Body}
	switch event {
	case "issues":
		// Adding a label needs triage access, so the label is trusted.
		if p.Action != "labeled" || !strings.EqualFold(p.Label.Name, label) || p.Sender.Type == "Bot" {
			return nil, nil
		}
		tr.User = "github:" + p.Sender.Login
	case "issue_comment":
		if p.Action != "created" || p.Comment.User.Type == "Bot" {
			return nil, nil
		}
		text, plan, persona, ok := parseCommand(p.Comment.Body)
		if !ok {
			return nil, nil
		}
		// Anyone can comment on a public repository: only people with
		// write access may start the agent.
		switch p.Comment.AuthorAssociation {
		case "OWNER", "MEMBER", "COLLABORATOR":
		default:
			return nil, nil
		}
		tr.User, tr.Text, tr.ApprovePlan, tr.Persona = "github:"+p.Comment.User.Login, text, plan, persona
	}
	return tr, nil
}

func parseGitLab(event string, body []byte, label string) (*trigger, error) {
	type labels []struct {
		Title string `json:"title"`
	}
	has := func(ls labels) bool {
		return slices.ContainsFunc(ls, func(l struct {
			Title string `json:"title"`
		}) bool {
			return strings.EqualFold(l.Title, label)
		})
	}
	var p struct {
		User struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
		Project struct {
			ID                int64  `json:"id"`
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
		ObjectAttributes struct {
			IID          int    `json:"iid"`
			Title        string `json:"title"`
			Description  string `json:"description"`
			URL          string `json:"url"`
			Action       string `json:"action"`
			Note         string `json:"note"`
			NoteableType string `json:"noteable_type"`
		} `json:"object_attributes"`
		Changes struct {
			Labels *struct {
				Previous labels `json:"previous"`
				Current  labels `json:"current"`
			} `json:"labels"`
		} `json:"changes"`
		Labels labels `json:"labels"`
		Issue  struct {
			IID         int    `json:"iid"`
			Title       string `json:"title"`
			Description string `json:"description"`
			URL         string `json:"url"`
		} `json:"issue"`
	}
	if event != "Issue Hook" && event != "Note Hook" {
		return nil, nil
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	tr := &trigger{RepoPath: p.Project.PathWithNamespace, ProjectID: strconv.FormatInt(p.Project.ID, 10), User: "gitlab:" + p.User.Username}
	switch event {
	case "Issue Hook":
		a := p.ObjectAttributes
		added := false
		if c := p.Changes.Labels; c != nil {
			added = has(c.Current) && !has(c.Previous)
		} else if a.Action == "open" {
			added = has(p.Labels)
		}
		// Setting labels needs reporter access, so the label is trusted.
		if !added || a.Action == "close" {
			return nil, nil
		}
		tr.IssueNumber, tr.IssueURL, tr.Title, tr.Body = a.IID, a.URL, a.Title, a.Description
	case "Note Hook":
		a := p.ObjectAttributes
		if a.NoteableType != "Issue" {
			return nil, nil
		}
		text, plan, persona, ok := parseCommand(a.Note)
		if !ok {
			return nil, nil
		}
		tr.IssueNumber, tr.IssueURL, tr.Title, tr.Body = p.Issue.IID, p.Issue.URL, p.Issue.Title, p.Issue.Description
		tr.Text, tr.ApprovePlan, tr.Persona, tr.GitLabUserID = text, plan, persona, p.User.ID
	}
	return tr, nil
}

// issuePrompt is the task text for an issue trigger. The issue is written
// by people outside the console: it is the task, and nothing more trusted.
func issuePrompt(tr *trigger) string {
	issue := fmt.Sprintf("Issue #%d: %s\n\n%s", tr.IssueNumber, strings.TrimSpace(tr.Title), strings.TrimSpace(tr.Body))
	var s string
	switch {
	case tr.Text != "":
		s = tr.Text + "\n\nThis was asked in a comment on " + issue
	case tr.Persona != "":
		s = "Work on " + issue
	default:
		s = "Resolve " + issue
	}
	if len(s) > maxTaskChars {
		s = s[:maxTaskChars-20] + "\n\n[issue cut off]"
	}
	return strings.TrimSpace(s)
}

func (s *Server) startFromIssue(w http.ResponseWriter, r *http.Request, h store.Host, tr *trigger) {
	ctx := r.Context()
	repo, err := s.Store.FindRepo(ctx, h.ID, tr.RepoPath)
	if errors.Is(err, store.ErrNotFound) {
		s.Log.Info("webhook for a repository that is not allowed", "host", h.Name, "repo", tr.RepoPath)
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored: repository not allowed"})
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if tr.GitLabUserID != 0 {
		token := s.getenv(h.TokenEnv)
		lvl, err := s.hostClient().GitLabAccess(ctx, token, h, tr.ProjectID, tr.GitLabUserID)
		if err != nil {
			s.Log.Warn("check GitLab access", "error", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not check the commenter's access"})
			return
		}
		if lvl < hosts.GitLabDeveloper {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ignored: the commenter needs developer access"})
			return
		}
	}
	t, err := s.Store.CreateTask(ctx, store.Task{
		RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, BaseBranch: repo.DefaultBranch,
		Prompt: issuePrompt(tr), Persona: tr.Persona, ApprovePlan: tr.ApprovePlan, CreatedBy: tr.User,
		Source: store.SourceIssue, IssueNumber: tr.IssueNumber, IssueURL: tr.IssueURL, ProjectID: tr.ProjectID,
	})
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, tr.User, "task.create", t.ID, map[string]any{"repo": repo.Path, "issue": tr.IssueNumber, "via": "webhook"})
	if s.Tasks != nil {
		s.Tasks.Wake() // the runner comments on the issue when it starts the task
	}
	s.Metrics.webhook(h.Platform, "task")
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "task created", "task": t.ID})
}

func (s *Server) hostClient() *hosts.Client {
	if s.Hosts != nil {
		return s.Hosts
	}
	return hosts.New()
}

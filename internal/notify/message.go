package notify

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/divmora/zenith-console/internal/secrets"
	"github.com/divmora/zenith-console/internal/store"
)

// Message is what a notification says. It names the task and links to it;
// it never has code, results or error texts, because it leaves the console.
type Message struct {
	Event    string    `json:"event"`
	URL      string    `json:"url"`
	Task     *Task     `json:"task,omitempty"`
	Findings *Findings `json:"findings,omitempty"`
}

// Task is the task a message is about.
type Task struct {
	ID        string `json:"id"`
	Repo      string `json:"repo"`
	Kind      string `json:"kind"` // change, scan or revise
	Status    string `json:"status"`
	CreatedBy string `json:"created_by"`
	// Title is the first line of the task, only when it was asked for.
	Title string `json:"title,omitempty"`
}

// Findings is a summary of new findings.
type Findings struct {
	From  time.Time      `json:"from"`
	To    time.Time      `json:"to"`
	Total int            `json:"total"`
	Repos []RepoFindings `json:"repos"`
}

// RepoFindings are one repository's new findings.
type RepoFindings struct {
	Repo       string          `json:"repo"`
	URL        string          `json:"url"`
	Total      int             `json:"total"`
	Severities []SeverityCount `json:"severities"` // most severe first
}

// SeverityCount is how many findings have a severity.
type SeverityCount struct {
	Severity string `json:"severity"`
	Count    int    `json:"count"`
}

func encode(m Message) json.RawMessage {
	b, _ := json.Marshal(m)
	return b
}

const maxTitle = 120

// title is the first line of a task's text, without secrets.
func title(t store.Task) string {
	text := secrets.NewRedactor().Redact(strings.TrimSpace(t.Prompt))
	line, _, _ := strings.Cut(text, "\n")
	line = strings.Join(strings.FieldsFunc(line, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if line == "" && t.Persona != "" {
		return t.Persona
	}
	return truncate(line, maxTitle)
}

func (n *Notifier) taskMessage(t store.Task, event string, withTitle bool) json.RawMessage {
	kind := t.Kind
	if kind == "" {
		kind = "change"
	}
	m := Message{Event: event, URL: n.link("/tasks/" + t.ID),
		Task: &Task{ID: t.ID, Repo: t.RepoPath, Kind: kind, Status: t.Status, CreatedBy: t.CreatedBy}}
	if withTitle {
		m.Task.Title = title(t)
	}
	return encode(m)
}

func (n *Notifier) findingsMessage(from, to time.Time, counts []store.FindingCount) json.RawMessage {
	f := &Findings{From: from.UTC(), To: to.UTC()}
	last := ""
	for _, c := range counts {
		if last != c.RepoID {
			last = c.RepoID
			f.Repos = append(f.Repos, RepoFindings{Repo: c.RepoPath, URL: n.link("/findings?repo_id=" + c.RepoID)})
		}
		r := &f.Repos[len(f.Repos)-1]
		r.Severities = append(r.Severities, SeverityCount{Severity: c.Severity, Count: c.Count})
		r.Total += c.Count
		f.Total += c.Count
	}
	return encode(Message{Event: store.EventFindings, URL: n.link("/findings"), Findings: f})
}

// headline says in one sentence what happened.
func (m Message) headline() string {
	switch {
	case m.Event == store.EventTest:
		return "This is a test message from Zenith Console."
	case m.Findings != nil:
		noun := "new findings"
		if m.Findings.Total == 1 {
			noun = "new finding"
		}
		return fmt.Sprintf("%d %s", m.Findings.Total, noun)
	case m.Task == nil:
		return "Something happened in Zenith Console."
	}
	what := "A task on " + m.Task.Repo
	switch m.Task.Kind {
	case store.KindScan:
		what = "A scan of " + m.Task.Repo
	case store.KindRevise:
		what = "Work on a pull request of " + m.Task.Repo
	}
	switch m.Event {
	case store.EventPlan:
		return "A plan for " + m.Task.Repo + " is waiting for approval"
	case store.EventDone:
		return what + " finished"
	case store.EventLimit:
		return what + " stopped at its limit"
	}
	return what + " failed"
}

func (r RepoFindings) severities() string {
	var parts []string
	for _, s := range r.Severities {
		parts = append(parts, fmt.Sprintf("%d %s", s.Count, s.Severity))
	}
	return strings.Join(parts, ", ")
}

// slackEscape keeps text from being read as Slack markup, and mentions from
// calling anyone, also in chats that read a plain "@channel".
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "@", "@\u200b").Replace(s)
}

// slack is the message in Slack's mrkdwn.
func (m Message) slack() string {
	var b strings.Builder
	fmt.Fprintf(&b, "<%s|%s>", m.URL, slackEscape(m.headline()))
	if m.Task != nil {
		if m.Task.Title != "" {
			b.WriteString("\n" + slackEscape(m.Task.Title))
		}
		b.WriteString("\nStarted by " + slackEscape(m.Task.CreatedBy))
	}
	if m.Findings != nil {
		for _, r := range m.Findings.Repos {
			fmt.Fprintf(&b, "\n• <%s|%s>: %s", r.URL, slackEscape(r.Repo), slackEscape(r.severities()))
		}
	}
	return b.String()
}

func (m Message) subject() string { return "[Zenith] " + strings.TrimSuffix(m.headline(), ".") }

// email is the message as plain text; settings is where to change what one
// gets.
func (m Message) email(settings string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSuffix(m.headline(), ".") + ".\n")
	if m.Task != nil {
		if m.Task.Title != "" {
			b.WriteString("\nTask: " + m.Task.Title)
		}
		b.WriteString("\nStarted by: " + m.Task.CreatedBy + "\n")
	}
	if m.Findings != nil {
		b.WriteString("\n")
		for _, r := range m.Findings.Repos {
			fmt.Fprintf(&b, "%s: %s\n  %s\n", r.Repo, r.severities(), r.URL)
		}
	}
	b.WriteString("\n" + m.URL + "\n\n-- \nYou chose to get this email. Change that at " + settings + "\n")
	return b.String()
}

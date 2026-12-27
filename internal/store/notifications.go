package store

import (
	"context"
	"encoding/json"
	"slices"
	"time"
)

// Events people and channels can be told about. EventFindings and EventTest
// are not chosen from this list: Notices.Summary and the test button make them.
const (
	EventPlan     = "plan_waiting"
	EventDone     = "task_done"
	EventFailed   = "task_failed"
	EventLimit    = "task_limit" // stopped at its token limit
	EventFindings = "new_findings"
	EventTest     = "test"
)

// TaskEvents lists the events that Notices.Events may hold.
var TaskEvents = []string{EventPlan, EventDone, EventFailed, EventLimit}

// How often a summary of new findings is sent.
const (
	SummaryDaily  = "daily"
	SummaryWeekly = "weekly"
)

// Kinds of channel.
const (
	ChannelWebhook = "webhook" // signed JSON
	ChannelSlack   = "slack"   // Slack's incoming webhooks, and what is compatible with them
)

// Notices is what a channel or a person wants to hear about.
type Notices struct {
	Events  []string `json:"events"`
	Summary string   `json:"summary"` // "", daily or weekly
	// IncludeTitle adds the first line of the task to messages.
	IncludeTitle bool `json:"include_title"`
}

func (n Notices) clone() Notices {
	n.Events = slices.Clone(list(n.Events))
	return n
}

// NotificationChannel is a place that admins send notifications to. Its
// address is a credential, so only the name of the variable is stored.
type NotificationChannel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	URLEnv    string `json:"url_env"`
	SecretEnv string `json:"secret_env,omitempty"`
	// RepoIDs limits the channel to these repositories; empty means all.
	// Removed repositories stay in it, so the limit never goes away.
	RepoIDs []string `json:"repo_ids"`
	Notices
	SummaryFrom time.Time `json:"-"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

func (c NotificationChannel) clone() NotificationChannel {
	c.RepoIDs, c.Notices = slices.Clone(list(c.RepoIDs)), c.Notices.clone()
	return c
}

// Covers reports whether the channel is for the repository.
func (c NotificationChannel) Covers(repoID string) bool {
	return len(c.RepoIDs) == 0 || repoID != "" && slices.Contains(c.RepoIDs, repoID)
}

// Subscriber is a person who gets notifications by email. Who they are is as
// of their last sign-in: the sign-in rules are checked with it before
// anything is sent.
type Subscriber struct {
	Subject  string   `json:"-"`
	Email    string   `json:"-"`
	Groups   []string `json:"-"`
	Verified bool     `json:"-"`
	// AllTasks: everyone's tasks, not only their own.
	AllTasks bool `json:"all_tasks"`
	Notices
	SummaryFrom time.Time `json:"-"`
}

func (s Subscriber) clone() Subscriber {
	s.Groups, s.Notices = slices.Clone(list(s.Groups)), s.Notices.clone()
	return s
}

// Notification states.
const (
	NotificationQueued = "queued"
	NotificationSent   = "sent"
	NotificationFailed = "failed" // given up
)

// Notification is one message to one channel or person.
type Notification struct {
	ID            string          `json:"id"`
	ChannelID     string          `json:"channel_id,omitempty"`
	Subject       string          `json:"-"`
	Recipient     string          `json:"recipient"` // the channel's name or the person's email address
	Event         string          `json:"event"`
	Message       json.RawMessage `json:"message"`
	Status        string          `json:"status"`
	Attempts      int             `json:"attempts"`
	NextAttemptAt time.Time       `json:"next_attempt_at"`
	Error         string          `json:"error,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	SentAt        *time.Time      `json:"sent_at,omitempty"`
}

// FindingCount is how many new findings of one severity a repository has.
type FindingCount struct {
	RepoID   string
	RepoPath string
	Severity string
	Count    int
}

// NotificationStore keeps who is notified of what, and the messages.
type NotificationStore interface {
	CreateChannel(ctx context.Context, c NotificationChannel) (NotificationChannel, error)
	// UpdateChannel replaces everything but who created it and when.
	UpdateChannel(ctx context.Context, c NotificationChannel) (NotificationChannel, error)
	GetChannel(ctx context.Context, id string) (NotificationChannel, error)
	ListChannels(ctx context.Context) ([]NotificationChannel, error)
	// DeleteChannel deletes its notifications too.
	DeleteChannel(ctx context.Context, id string) error

	GetSubscriber(ctx context.Context, subject string) (Subscriber, error)
	PutSubscriber(ctx context.Context, s Subscriber) (Subscriber, error)
	ListSubscribers(ctx context.Context) ([]Subscriber, error)
	// UpdateSubscriberIdentity brings a person up to date with what the
	// identity provider said at their latest sign-in.
	UpdateSubscriberIdentity(ctx context.Context, subject, email string, groups []string, verified bool) error

	// PendingNotices returns tasks whose run ended and that AddTaskNotices
	// wasn't called for yet, oldest first.
	PendingNotices(ctx context.Context, limit int) ([]Task, error)
	// AddTaskNotices queues what t's outcome leads to (maybe nothing), once: it
	// does nothing when another console did it, or t has moved on since.
	AddTaskNotices(ctx context.Context, t Task, ns []Notification) error
	// AddNotification queues one message.
	AddNotification(ctx context.Context, n Notification) (Notification, error)
	// AddSummary moves the start of a channel's or person's next summary (n
	// says whose) from from to to, and queues n unless its Message is empty.
	// It does nothing when another console did it.
	AddSummary(ctx context.Context, n Notification, from, to time.Time) error
	// CountNewFindings counts the findings first seen from from until before
	// to that still need attention, in repoIDs (none = all repositories).
	CountNewFindings(ctx context.Context, from, to time.Time, repoIDs []string) ([]FindingCount, error)

	// ClaimNotifications returns queued notifications that are due and counts
	// an attempt. They are due again at retry, in case this console stops.
	ClaimNotifications(ctx context.Context, retry time.Time, limit int) ([]Notification, error)
	// FinishNotification records the outcome of n's attempt: sent when
	// problem is "", else tried again at next, or given up when next is nil.
	FinishNotification(ctx context.Context, n Notification, problem string, next *time.Time) error
	// RetryNotification queues a failed notification again. ErrConflict when
	// it hasn't failed.
	RetryNotification(ctx context.Context, id string) error
	// ListNotifications returns the newest first, only those with status
	// when it is set.
	ListNotifications(ctx context.Context, status string, limit int) ([]Notification, error)
	// DeleteNotificationsBefore forgets finished ones created before t.
	DeleteNotificationsBefore(ctx context.Context, t time.Time) error
}

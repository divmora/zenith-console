// Package notify tells people and channels what needs them: a plan that
// waits, a task that ended, a summary of new findings. Messages are stored
// first and sent from the store, so none gets lost in a restart and a
// receiver that is down holds up nothing else.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/divmora/zenith-console/internal/store"
)

const (
	poll = 10 * time.Second
	// sendTimeout is the time for one attempt; lease is when another
	// console may repeat it.
	sendTimeout = 30 * time.Second
	lease       = 2 * time.Minute
	batch       = 20
	keep        = 30 * 24 * time.Hour
	// summaryHour is when summaries are due (UTC), weekly ones on Mondays.
	summaryHour = 8
	// settle leaves findings of a scan that is just being saved to the
	// next summary.
	settle = time.Minute
)

// retries are the waits after each failed attempt; then it is given up.
var retries = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// Notifier queues and sends notifications.
type Notifier struct {
	Store store.Store
	Log   *slog.Logger
	// Getenv reads the channels' addresses and secrets.
	Getenv func(string) string
	// PublicURL is the console's address, for links.
	PublicURL string
	// Mail sends email (nil = people can't be notified).
	Mail *Mailer
	// Allowed reports whether a person may still use the console. Nobody is
	// notified who may not.
	Allowed func(store.Subscriber) bool
	// Now is the clock (time.Now when nil).
	Now func() time.Time
	// HTTP sends webhooks (a client of its own when nil).
	HTTP *http.Client

	once sync.Once
	wake chan struct{}
}

func (n *Notifier) init() {
	n.once.Do(func() {
		n.wake = make(chan struct{}, 1)
		if n.Now == nil {
			n.Now = time.Now
		}
		if n.HTTP == nil {
			n.HTTP = &http.Client{}
		}
		c := *n.HTTP
		// The message goes to the configured address or nowhere.
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		n.HTTP = &c
	})
}

// Wake makes the notifier look for work now. A nil Notifier does nothing.
func (n *Notifier) Wake() {
	if n == nil {
		return
	}
	n.init()
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// Run queues and sends notifications until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	n.init()
	t := time.NewTicker(poll)
	defer t.Stop()
	forget := time.NewTicker(time.Hour)
	defer forget.Stop()
	for {
		n.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-n.wake:
		case <-t.C:
		case <-forget.C:
			if err := n.Store.DeleteNotificationsBefore(ctx, n.Now().Add(-keep)); err != nil {
				n.Log.Warn("forget old notifications", "error", err)
			}
		}
	}
}

func (n *Notifier) step(ctx context.Context) {
	n.init()
	for _, s := range []struct {
		what string
		do   func(context.Context) error
	}{{"queue notifications of tasks", n.queueTasks}, {"queue summaries of findings", n.queueSummaries}, {"send notifications", n.send}} {
		if err := s.do(ctx); err != nil && ctx.Err() == nil {
			n.Log.Warn(s.what, "error", err)
		}
	}
}

// people are the subscribers who can and may get email.
func (n *Notifier) people(ctx context.Context) ([]store.Subscriber, error) {
	if n.Mail == nil {
		return nil, nil
	}
	all, err := n.Store.ListSubscribers(ctx)
	return slices.DeleteFunc(all, func(s store.Subscriber) bool { return !n.Allowed(s) }), err
}

func (n *Notifier) queueTasks(ctx context.Context) error {
	for {
		tasks, err := n.Store.PendingNotices(ctx, batch)
		if err != nil || len(tasks) == 0 {
			return err
		}
		channels, err := n.Store.ListChannels(ctx)
		if err != nil {
			return err
		}
		people, err := n.people(ctx)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if err := n.Store.AddTaskNotices(ctx, t, n.taskNotices(t, channels, people)); err != nil {
				return err
			}
		}
	}
}

// taskEvent is what the end of t's run means to people ("" = nothing).
func taskEvent(t store.Task) string {
	if t.Kind == store.KindSetup {
		return "" // someone is watching it
	}
	// Scheduled scans run often and their token limit is normal: the summary
	// of findings tells about them, unless they fail.
	quiet := t.Kind == store.KindScan && t.Source == store.SourceSchedule
	switch t.Status {
	case store.TaskAwaitingApproval:
		return store.EventPlan
	case store.TaskDone:
		if quiet {
			return ""
		}
		return store.EventDone
	case store.TaskBudgetExceeded:
		if quiet {
			return ""
		}
		return store.EventLimit
	case store.TaskFailed, store.TaskError, store.TaskUsageError:
		return store.EventFailed
	}
	return "" // cancelled: by a person who knows
}

func (n *Notifier) taskNotices(t store.Task, channels []store.NotificationChannel, people []store.Subscriber) []store.Notification {
	event := taskEvent(t)
	if event == "" {
		return nil
	}
	var out []store.Notification
	for _, c := range channels {
		if slices.Contains(c.Events, event) && c.Covers(t.RepoID) {
			out = append(out, store.Notification{ChannelID: c.ID, Event: event, Message: n.taskMessage(t, event, c.IncludeTitle)})
		}
	}
	for _, s := range people {
		if slices.Contains(s.Events, event) && (s.AllTasks || strings.EqualFold(s.Email, t.CreatedBy)) {
			out = append(out, store.Notification{Subject: s.Subject, Event: event, Message: n.taskMessage(t, event, s.IncludeTitle)})
		}
	}
	return out
}

// summaryDue reports whether a summary that starts at from may end at to:
// there is a due time in between.
func summaryDue(every string, from, to time.Time) bool {
	from = from.UTC()
	due := time.Date(from.Year(), from.Month(), from.Day(), summaryHour, 0, 0, 0, time.UTC)
	for !due.After(from) || every == store.SummaryWeekly && due.Weekday() != time.Monday {
		due = due.AddDate(0, 0, 1)
	}
	return !to.Before(due)
}

func (n *Notifier) queueSummaries(ctx context.Context) error {
	to := n.Now().UTC().Add(-settle).Truncate(time.Microsecond)
	add := func(to time.Time, note store.Notification, w store.Notices, from time.Time, repoIDs []string) error {
		if w.Summary == "" || !summaryDue(w.Summary, from, to) {
			return nil
		}
		counts, err := n.Store.CountNewFindings(ctx, from, to, repoIDs)
		if err != nil {
			return err
		}
		if len(counts) > 0 {
			note.Event, note.Message = store.EventFindings, n.findingsMessage(from, to, counts)
		}
		return n.Store.AddSummary(ctx, note, from, to)
	}
	channels, err := n.Store.ListChannels(ctx)
	if err != nil {
		return err
	}
	for _, c := range channels {
		if err := add(to, store.Notification{ChannelID: c.ID}, c.Notices, c.SummaryFrom, c.RepoIDs); err != nil {
			return err
		}
	}
	people, err := n.people(ctx)
	if err != nil {
		return err
	}
	for _, s := range people {
		if err := add(to, store.Notification{Subject: s.Subject}, s.Notices, s.SummaryFrom, nil); err != nil {
			return err
		}
	}
	return nil
}

// Test queues a test message to a channel or person (to says whose).
func (n *Notifier) Test(ctx context.Context, to store.Notification) (store.Notification, error) {
	to.Event, to.Message = store.EventTest, encode(Message{Event: store.EventTest, URL: n.link("/notifications")})
	out, err := n.Store.AddNotification(ctx, to)
	n.Wake()
	return out, err
}

// send sends what is due, a batch at a time.
func (n *Notifier) send(ctx context.Context) error {
	for ctx.Err() == nil {
		due, err := n.Store.ClaimNotifications(ctx, n.Now().Add(lease), batch)
		if err != nil || len(due) == 0 {
			return err
		}
		var wg sync.WaitGroup
		for _, d := range due {
			wg.Go(func() { n.sendOne(ctx, d) })
		}
		wg.Wait()
	}
	return nil
}

// final is an error that trying again won't change.
type final struct{ error }

// later is an error of a receiver that said when to try again.
type later struct {
	error
	after time.Duration
}

func (n *Notifier) sendOne(ctx context.Context, d store.Notification) {
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	err := n.deliver(sctx, d)
	if err != nil && ctx.Err() != nil {
		return // stopping: it is due again after the lease
	}
	problem, next := "", (*time.Time)(nil)
	if err != nil {
		problem = truncate(err.Error(), 500)
		var f final
		if i := d.Attempts - 1; i < len(retries) && !errors.As(err, &f) {
			wait := retries[max(i, 0)]
			var l later
			if errors.As(err, &l) {
				wait = max(wait, min(l.after, retries[len(retries)-1]))
			}
			next = new(n.Now().Add(wait))
		}
		n.Log.Warn("notification not sent", "notification", d.ID, "event", d.Event, "attempt", d.Attempts, "gave_up", next == nil, "error", problem)
	}
	if err := n.Store.FinishNotification(context.WithoutCancel(ctx), d, problem, next); err != nil {
		n.Log.Warn("record a notification's outcome", "notification", d.ID, "error", err)
	}
}

func (n *Notifier) deliver(ctx context.Context, d store.Notification) error {
	var m Message
	if err := json.Unmarshal(d.Message, &m); err != nil {
		return final{errors.New("the stored message can't be read")}
	}
	if d.Subject != "" {
		s, err := n.Store.GetSubscriber(ctx, d.Subject)
		if err != nil {
			return err
		}
		if !n.Allowed(s) {
			return final{errors.New("this person may no longer use the console, or their email address isn't verified")}
		}
		if n.Mail == nil {
			return errors.New("email is not set up: ZENITH_CONSOLE_SMTP_ADDR is not set")
		}
		return n.Mail.Send(ctx, d.ID, s.Email, m.subject(), m.email(n.link("/notifications")), d.CreatedAt)
	}
	c, err := n.Store.GetChannel(ctx, d.ChannelID)
	if err != nil {
		return err
	}
	return n.post(ctx, c, d, m)
}

func (n *Notifier) link(path string) string {
	return strings.TrimRight(n.PublicURL, "/") + path
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "…"
}

package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
	"github.com/google/uuid"
)

func TestNotificationTargets(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			repo := uuid.NewString()
			c, err := s.CreateChannel(ctx, NotificationChannel{Name: "Team", Kind: ChannelWebhook, URLEnv: "U", SecretEnv: "S", RepoIDs: []string{repo},
				Notices: Notices{Events: []string{EventPlan}, Summary: SummaryDaily, IncludeTitle: true}, CreatedBy: "a@example.com"})
			if err != nil {
				t.Fatal(err)
			}
			// A summary that stays on keeps its start; one turned on begins now.
			for i, step := range []struct {
				summary string
				from    time.Time
			}{{SummaryWeekly, base}, {"", base}, {SummaryDaily, base.Add(3 * time.Hour)}} {
				setClock(base.Add(time.Duration(i+1) * time.Hour))
				c.Name, c.Summary, c.CreatedBy = "Renamed", step.summary, "b@example.com"
				if c, err = s.UpdateChannel(ctx, c); err != nil || !c.SummaryFrom.Equal(step.from) {
					t.Fatalf("summary %q starts at %v, want %v (%v)", step.summary, c.SummaryFrom, step.from, err)
				}
			}
			got, err := s.GetChannel(ctx, c.ID)
			if err != nil || got.Name != "Renamed" || got.CreatedBy != "a@example.com" || !got.CreatedAt.Equal(base) || !got.Covers(repo) || got.Covers("") || got.Covers(uuid.NewString()) ||
				len(got.Events) != 1 || !got.IncludeTitle || got.SecretEnv != "S" {
				t.Errorf("channel = %+v, %v", got, err)
			}
			if l, err := s.ListChannels(ctx); err != nil || len(l) != 1 {
				t.Errorf("channels = %+v, %v", l, err)
			}

			if _, err := s.GetSubscriber(ctx, "s1"); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown subscriber: %v", err)
			}
			if err := s.UpdateSubscriberIdentity(ctx, "s1", "x@example.com", nil, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.PutSubscriber(ctx, Subscriber{Subject: "s1", Email: "a@example.com", Groups: []string{"eng"}, Verified: true, AllTasks: true, Notices: Notices{Events: []string{EventPlan}}}); err != nil {
				t.Fatal(err)
			}
			if err := s.UpdateSubscriberIdentity(ctx, "s1", "new@example.com", nil, false); err != nil {
				t.Fatal(err)
			}
			if l, err := s.ListSubscribers(ctx); err != nil || len(l) != 1 || l[0].Email != "new@example.com" || len(l[0].Groups) != 0 || l[0].Verified || !l[0].AllTasks || len(l[0].Events) != 1 {
				t.Errorf("subscribers = %+v, %v", l, err)
			}

			if _, err := s.AddNotification(ctx, Notification{ChannelID: c.ID, Event: EventTest, Message: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteChannel(ctx, c.ID); err != nil {
				t.Fatal(err)
			}
			if l, _ := s.ListNotifications(ctx, "", 10); len(l) != 0 {
				t.Errorf("a deleted channel's messages stay: %+v", l)
			}
			if _, err := s.AddNotification(ctx, Notification{ChannelID: c.ID, Event: EventTest, Message: json.RawMessage(`{}`)}); !errors.Is(err, ErrNotFound) {
				t.Errorf("message to a deleted channel: %v", err)
			}
			for _, id := range []string{c.ID, "nope"} {
				if err := s.DeleteChannel(ctx, id); !errors.Is(err, ErrNotFound) {
					t.Errorf("delete %s: %v", id, err)
				}
			}
		})
	}
}

func TestNotificationDelivery(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			if _, err := s.PutSubscriber(ctx, Subscriber{Subject: "s1", Email: "a@example.com"}); err != nil {
				t.Fatal(err)
			}
			n, err := s.AddNotification(ctx, Notification{Subject: "s1", Event: EventTest, Message: json.RawMessage(`{"event":"test"}`)})
			if err != nil {
				t.Fatal(err)
			}
			claim := func() []Notification {
				t.Helper()
				l, err := s.ClaimNotifications(ctx, base.Add(2*time.Minute), 10)
				if err != nil {
					t.Fatal(err)
				}
				return l
			}
			first := claim()
			if len(first) != 1 || first[0].ID != n.ID || first[0].Attempts != 1 || first[0].Recipient != "a@example.com" || first[0].Subject != "s1" || first[0].Event != EventTest {
				t.Fatalf("claimed %+v", first)
			}
			if l := claim(); len(l) != 0 {
				t.Errorf("claimed twice: %+v", l)
			}
			// The console that claimed it stopped: another one takes over, and the
			// late answer of the first doesn't count.
			setClock(base.Add(2 * time.Minute))
			second := claim()
			if len(second) != 1 || second[0].Attempts != 2 {
				t.Fatalf("after the lease: %+v", second)
			}
			if err := s.FinishNotification(ctx, first[0], "", nil); err != nil {
				t.Fatal(err)
			}
			next := base.Add(10 * time.Minute)
			if err := s.FinishNotification(ctx, second[0], "no answer", &next); err != nil {
				t.Fatal(err)
			}
			if l, err := s.ListNotifications(ctx, NotificationQueued, 10); err != nil || len(l) != 1 || l[0].Error != "no answer" || !l[0].NextAttemptAt.Equal(next) || l[0].SentAt != nil {
				t.Errorf("queued = %+v, %v", l, err)
			}
			if err := s.RetryNotification(ctx, n.ID); !errors.Is(err, ErrConflict) {
				t.Errorf("retry of a queued one: %v", err)
			}
			setClock(next)
			if err := s.FinishNotification(ctx, claim()[0], "still none", nil); err != nil {
				t.Fatal(err)
			}
			if l, _ := s.ListNotifications(ctx, NotificationFailed, 10); len(l) != 1 {
				t.Errorf("failed = %+v", l)
			}
			if err := s.RetryNotification(ctx, n.ID); err != nil {
				t.Fatal(err)
			}
			again := claim()
			if len(again) != 1 || again[0].Attempts != 1 {
				t.Fatalf("after retry: %+v", again)
			}
			if err := s.FinishNotification(ctx, again[0], "", nil); err != nil {
				t.Fatal(err)
			}
			if l, _ := s.ListNotifications(ctx, "", 10); len(l) != 1 || l[0].Status != NotificationSent || l[0].Error != "" || l[0].SentAt == nil || !l[0].SentAt.Equal(next) {
				t.Errorf("sent = %+v", l)
			}
			if err := s.RetryNotification(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
				t.Errorf("retry of an unknown one: %v", err)
			}
			if _, err := s.AddNotification(ctx, Notification{Subject: "s1", Event: EventTest, Message: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteNotificationsBefore(ctx, next.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if l, _ := s.ListNotifications(ctx, "", 10); len(l) != 1 || l[0].Status != NotificationQueued {
				t.Errorf("only finished ones are forgotten: %+v", l)
			}
		})
	}
}

func TestTaskNoticesOnce(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			c, err := s.CreateChannel(ctx, NotificationChannel{Name: "Team", Kind: ChannelSlack, URLEnv: "U"})
			if err != nil {
				t.Fatal(err)
			}
			tk, _ := s.CreateTask(ctx, Task{RepoPath: "o/r", BaseBranch: "main", ApprovePlan: true})
			pending := func() []Task {
				t.Helper()
				l, err := s.PendingNotices(ctx, 10)
				if err != nil {
					t.Fatal(err)
				}
				return l
			}
			run := func(f Finish) {
				t.Helper()
				if _, err := s.ClaimTask(ctx, "r", "img", 0); err != nil {
					t.Fatal(err)
				}
				if err := s.FinishTask(ctx, tk.ID, f); err != nil {
					t.Fatal(err)
				}
			}
			if l := pending(); len(l) != 0 {
				t.Errorf("a queued task has notices: %+v", l)
			}
			run(Finish{Status: TaskAwaitingApproval, Checkpoint: []byte("{}")})
			plan := pending()
			if len(plan) != 1 || plan[0].Status != TaskAwaitingApproval {
				t.Fatalf("pending = %+v", plan)
			}
			note := []Notification{{ChannelID: c.ID, Event: EventPlan, Message: json.RawMessage(`{}`)}}
			// Someone approved the plan before anyone was told.
			if _, err := s.RequestResume(ctx, tk.ID, ResumeApprove, "", "a"); err != nil {
				t.Fatal(err)
			}
			if l := pending(); len(l) != 0 {
				t.Errorf("an approved plan still waits: %+v", l)
			}
			if err := s.AddTaskNotices(ctx, plan[0], note); err != nil {
				t.Fatal(err)
			}
			setClock(base.Add(time.Minute))
			run(Finish{Status: TaskDone})
			done := pending()
			if len(done) != 1 {
				t.Fatalf("pending = %+v", done)
			}
			if err := s.AddTaskNotices(ctx, plan[0], note); err != nil { // about the earlier run
				t.Fatal(err)
			}
			if l, _ := s.ListNotifications(ctx, "", 10); len(l) != 0 {
				t.Errorf("told about a plan that no longer waits: %+v", l)
			}
			for range 2 { // two consoles
				if err := s.AddTaskNotices(ctx, done[0], note); err != nil {
					t.Fatal(err)
				}
			}
			if l, _ := s.ListNotifications(ctx, "", 10); len(l) != 1 || l[0].Recipient != "Team" {
				t.Errorf("notifications = %+v", l)
			}

			// A task whose console stopped counts too.
			if _, err := s.CreateTask(ctx, Task{RepoPath: "o/r", BaseBranch: "main"}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ClaimTask(ctx, "r", "img", 0); err != nil {
				t.Fatal(err)
			}
			if n, err := s.FailStaleTasks(ctx, base.Add(time.Hour)); err != nil || n != 1 {
				t.Fatalf("stale = %d, %v", n, err)
			}
			if l := pending(); len(l) != 1 || l[0].Status != TaskError {
				t.Errorf("pending = %+v", l)
			}
		})
	}
}

func TestSummaryOfNewFindings(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			h, _ := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "g", BaseURL: "https://github.com", TokenEnv: "T"})
			var repos []Repo
			for _, p := range []string{"o/b", "o/a"} {
				r, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: p, DefaultBranch: "main"})
				if err != nil {
					t.Fatal(err)
				}
				repos = append(repos, r)
			}
			save := func(r Repo, fs ...protocol.Finding) {
				t.Helper()
				tk, _ := s.CreateTask(ctx, Task{RepoID: r.ID, HostID: h.ID, RepoPath: r.Path, BaseBranch: "main", Kind: KindScan})
				if _, err := s.SaveFindings(ctx, Scan{RepoID: r.ID, TaskID: tk.ID, BaseBranch: "main"}, fs); err != nil {
					t.Fatal(err)
				}
			}
			old := protocol.Finding{Fingerprint: "old", Title: "x", Severity: "high", Category: "bug"}
			save(repos[0], old)
			from := base.Add(time.Hour)
			setClock(from)
			save(repos[0], old, protocol.Finding{Fingerprint: "1", Severity: "low"}, protocol.Finding{Fingerprint: "2", Severity: "high"}, protocol.Finding{Fingerprint: "3", Severity: "low"}, protocol.Finding{Fingerprint: "4", Severity: "medium"})
			save(repos[1], protocol.Finding{Fingerprint: "1", Severity: "medium"})
			l, _, _ := s.ListFindings(ctx, FindingFilter{Severities: []string{"medium"}, RepoID: repos[0].ID})
			if _, err := s.DismissFinding(ctx, l[0].ID, "a", "no"); err != nil {
				t.Fatal(err)
			}
			to := from.Add(time.Minute)
			setClock(to)
			save(repos[1], protocol.Finding{Fingerprint: "late", Severity: "high"})

			got, err := s.CountNewFindings(ctx, from, to, nil)
			if err != nil || len(got) != 3 || got[0] != (FindingCount{repos[1].ID, "o/a", "medium", 1}) || got[1] != (FindingCount{repos[0].ID, "o/b", "high", 1}) || got[2] != (FindingCount{repos[0].ID, "o/b", "low", 2}) {
				t.Errorf("new findings = %+v, %v", got, err)
			}
			if got, err := s.CountNewFindings(ctx, from, to, []string{repos[1].ID}); err != nil || len(got) != 1 {
				t.Errorf("of one repository = %+v, %v", got, err)
			}

			sub, _ := s.PutSubscriber(ctx, Subscriber{Subject: "s", Email: "a@example.com", Notices: Notices{Summary: SummaryDaily}})
			c, _ := s.CreateChannel(ctx, NotificationChannel{Name: "c", Kind: ChannelSlack, URLEnv: "U", Notices: Notices{Summary: SummaryDaily}})
			next := to.Add(24 * time.Hour)
			for _, n := range []Notification{{Subject: "s"}, {ChannelID: c.ID}} {
				n.Event, n.Message = EventFindings, json.RawMessage(`{}`)
				for range 2 { // two consoles
					if err := s.AddSummary(ctx, n, sub.SummaryFrom, next); err != nil {
						t.Fatal(err)
					}
				}
				n.Message = nil // nothing new
				if err := s.AddSummary(ctx, n, next, next.Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			if l, _ := s.ListNotifications(ctx, "", 10); len(l) != 2 {
				t.Errorf("summaries = %+v", l)
			}
			sub, _ = s.GetSubscriber(ctx, "s")
			c, _ = s.GetChannel(ctx, c.ID)
			if want := next.Add(time.Hour); !sub.SummaryFrom.Equal(want) || !c.SummaryFrom.Equal(want) {
				t.Errorf("next summaries start at %v and %v, want %v", sub.SummaryFrom, c.SummaryFrom, want)
			}
		})
	}
}

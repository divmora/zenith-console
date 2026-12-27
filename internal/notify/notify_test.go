package notify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/store"
)

type received struct {
	header http.Header
	body   string
}

// receiver is a webhook receiver that answers with status.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	got    []received
	status int
	answer string
	header map[string]string
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{status: 200}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, received{req.Header.Clone(), string(b)})
		for k, v := range r.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, r.answer)
	}))
	t.Cleanup(r.Close)
	return r
}

type env struct {
	n    *Notifier
	st   *store.Memory
	now  time.Time
	vars map[string]string
	repo store.Repo
	host store.Host
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	e := &env{st: store.NewMemory(), now: time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC), vars: map[string]string{}} // a Monday
	clock := func() time.Time { return e.now }
	e.st.SetClock(clock)
	e.host, _ = e.st.CreateHost(ctx, store.Host{Name: "h"})
	e.repo, _ = e.st.CreateRepo(ctx, store.Repo{HostID: e.host.ID, Path: "acme/api"})
	e.n = &Notifier{Store: e.st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Getenv: func(k string) string { return e.vars[k] },
		PublicURL: "https://zenith.example.com", Now: clock, Allowed: func(s store.Subscriber) bool { return s.Verified }}
	return e
}

func (e *env) channel(t *testing.T, c store.NotificationChannel) store.NotificationChannel {
	t.Helper()
	c, err := e.st.CreateChannel(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// ends runs a task of the test's repository to its end.
func (e *env) ends(t *testing.T, tk store.Task, f store.Finish) store.Task {
	t.Helper()
	ctx := context.Background()
	if tk.RepoID == "" {
		tk.RepoID, tk.RepoPath = e.repo.ID, e.repo.Path
	}
	tk, err := e.st.CreateTask(ctx, tk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.ClaimTask(ctx, "r", "img", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishTask(ctx, tk.ID, f); err != nil {
		t.Fatal(err)
	}
	return tk
}

func (e *env) list(t *testing.T) []store.Notification {
	t.Helper()
	l, err := e.st.ListNotifications(context.Background(), "", 100)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

var everything = store.Notices{Events: store.TaskEvents}

func TestWaitingPlanIsSentWithALinkAndNothingElse(t *testing.T) {
	e, hook, slack := setup(t), newReceiver(t), newReceiver(t)
	secret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	e.vars["ZENITH_NOTIFY_URL"], e.vars["ZENITH_NOTIFY_SECRET"], e.vars["ZENITH_NOTIFY_SLACK"] = hook.URL+"/in", secret, slack.URL
	e.channel(t, store.NotificationChannel{Name: "hook", Kind: store.ChannelWebhook, URLEnv: "ZENITH_NOTIFY_URL", SecretEnv: "ZENITH_NOTIFY_SECRET", Notices: everything})
	e.channel(t, store.NotificationChannel{Name: "chat", Kind: store.ChannelSlack, URLEnv: "ZENITH_NOTIFY_SLACK", Notices: everything})
	result, _ := json.Marshal(protocol.Result{Plan: "PLANTEXT", Summary: "SUMMARYTEXT"})
	tk := e.ends(t, store.Task{Prompt: "PROMPTTEXT", CreatedBy: "asha@example.com"},
		store.Finish{Status: store.TaskAwaitingApproval, Checkpoint: []byte("{}"), Result: result, Error: "ERRORTEXT", Diff: "DIFFTEXT"})
	e.n.step(context.Background())

	if len(hook.got) != 1 || len(slack.got) != 1 {
		t.Fatalf("webhook got %d, Slack got %d", len(hook.got), len(slack.got))
	}
	link := "https://zenith.example.com/tasks/" + tk.ID
	for _, b := range []string{hook.got[0].body, slack.got[0].body} {
		if !strings.Contains(b, link) || !strings.Contains(b, "waiting for approval") {
			t.Errorf("message = %s", b)
		}
		if strings.Contains(b, "TEXT") {
			t.Errorf("the message has more than it should: %s", b)
		}
	}
	var m struct {
		ID, Event, Text, URL string
		Task                 Task
	}
	if err := json.Unmarshal([]byte(hook.got[0].body), &m); err != nil || m.Event != "plan_waiting" || m.URL != link || m.Task.Repo != "acme/api" || m.Task.Kind != "change" || m.Task.Status != "awaiting_approval" || m.Task.CreatedBy != "asha@example.com" {
		t.Errorf("webhook body = %+v, %v", m, err)
	}
	h := hook.got[0].header
	if h.Get("webhook-id") != m.ID || h.Get("webhook-signature") != sign([]byte("0123456789abcdef0123456789abcdef"), m.ID, h.Get("webhook-timestamp"), []byte(hook.got[0].body)) {
		t.Errorf("signature headers = %v", h)
	}
	if slack.got[0].header.Get("webhook-signature") != "" {
		t.Error("Slack messages have no signature")
	}
	e.n.step(context.Background())
	if len(hook.got) != 1 {
		t.Error("sent twice")
	}
}

// The example of the Standard Webhooks specification.
func TestSignature(t *testing.T) {
	key, _ := base64.StdEncoding.DecodeString("MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	if got := sign(key, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", []byte(`{"test": 2432232314}`)); got != "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=" {
		t.Error(got)
	}
}

func TestWhoIsToldWhat(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	other, _ := e.st.CreateRepo(ctx, store.Repo{HostID: e.host.ID, Path: "acme/web"})
	e.channel(t, store.NotificationChannel{Name: "all", Kind: store.ChannelSlack, URLEnv: "X", Notices: everything})
	e.channel(t, store.NotificationChannel{Name: "web", Kind: store.ChannelSlack, URLEnv: "X", RepoIDs: []string{other.ID}, Notices: everything})
	e.channel(t, store.NotificationChannel{Name: "failures", Kind: store.ChannelSlack, URLEnv: "X", Notices: store.Notices{Events: []string{store.EventFailed}}})
	e.n.Mail = &Mailer{}
	for _, s := range []store.Subscriber{
		{Subject: "1", Email: "asha@example.com", Verified: true, Notices: everything},
		{Subject: "2", Email: "ravi@example.com", Verified: true, AllTasks: true, Notices: store.Notices{Events: []string{store.EventPlan}}},
		{Subject: "3", Email: "gone@example.com", AllTasks: true, Notices: everything}, // no longer allowed
	} {
		if _, err := e.st.PutSubscriber(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		task   store.Task
		status string
		want   string
	}{
		"plan of a schedule":        {store.Task{CreatedBy: "schedule:x", Source: store.SourceSchedule}, store.TaskAwaitingApproval, "all ravi@example.com"},
		"own task, other case":      {store.Task{CreatedBy: "Asha@Example.com"}, store.TaskDone, "all asha@example.com"},
		"failure":                   {store.Task{CreatedBy: "x"}, store.TaskFailed, "all failures"},
		"sandbox error":             {store.Task{CreatedBy: "x"}, store.TaskError, "all failures"},
		"limit":                     {store.Task{CreatedBy: "x"}, store.TaskBudgetExceeded, "all"},
		"other repository":          {store.Task{CreatedBy: "x", RepoID: other.ID, RepoPath: other.Path}, store.TaskDone, "all web"},
		"cancelled":                 {store.Task{CreatedBy: "asha@example.com"}, store.TaskCancelled, ""},
		"setup test":                {store.Task{CreatedBy: "asha@example.com", Kind: store.KindSetup}, store.TaskError, ""},
		"scan":                      {store.Task{CreatedBy: "x", Kind: store.KindScan}, store.TaskDone, "all"},
		"scheduled scan":            {store.Task{CreatedBy: "x", Kind: store.KindScan, Source: store.SourceSchedule}, store.TaskDone, ""},
		"scheduled scan's limit":    {store.Task{CreatedBy: "x", Kind: store.KindScan, Source: store.SourceSchedule}, store.TaskBudgetExceeded, ""},
		"scheduled scan that fails": {store.Task{CreatedBy: "x", Kind: store.KindScan, Source: store.SourceSchedule}, store.TaskFailed, "all failures"},
	} {
		tk := e.ends(t, c.task, store.Finish{Status: c.status})
		if err := e.n.queueTasks(ctx); err != nil {
			t.Fatal(err)
		}
		var got []string
		l := e.list(t)
		for i := len(l) - 1; i >= 0; i-- {
			if strings.Contains(string(l[i].Message), tk.ID) {
				got = append(got, l[i].Recipient)
			}
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: told %q, want %q", name, s, c.want)
		}
	}
	if l, _ := e.st.PendingNotices(ctx, 10); len(l) != 0 {
		t.Errorf("left over: %d", len(l))
	}
}

func TestFailedDeliveryIsRetriedThenGivenUp(t *testing.T) {
	e, hook := setup(t), newReceiver(t)
	ctx := context.Background()
	e.vars["ZENITH_NOTIFY_SLACK"] = hook.URL + "/services/T0/B0/verysecret"
	c := e.channel(t, store.NotificationChannel{Name: "chat", Kind: store.ChannelSlack, URLEnv: "ZENITH_NOTIFY_SLACK", Notices: everything})
	hook.status, hook.answer = 500, "no such /services/T0/B0/verysecret"
	tk := e.ends(t, store.Task{CreatedBy: "x"}, store.Finish{Status: store.TaskDone})
	e.n.step(ctx)
	for i, wait := range retries {
		e.now = e.now.Add(wait - time.Second)
		e.n.step(ctx)
		if len(hook.got) != i+1 {
			t.Fatalf("attempt %d came too early", i+2)
		}
		e.now = e.now.Add(time.Second)
		e.n.step(ctx)
		if len(hook.got) != i+2 {
			t.Fatalf("after %d waits: %d attempts", i+1, len(hook.got))
		}
	}
	n := e.list(t)[0]
	if n.Status != store.NotificationFailed || n.Attempts != 6 || !strings.Contains(n.Error, "answered 500") || strings.Contains(n.Error, "verysecret") {
		t.Errorf("gave up with %+v", n)
	}
	if got, _ := e.st.GetTask(ctx, tk.ID); got.Status != store.TaskDone || got.Error != "" {
		t.Errorf("the task changed: %+v", got)
	}

	// An admin tries again once the receiver works.
	hook.status = 204
	if err := e.st.RetryNotification(ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	e.n.step(ctx)
	if n := e.list(t)[0]; n.Status != store.NotificationSent || n.Error != "" {
		t.Errorf("after the retry: %+v", n)
	}

	// Slack says when to come back.
	hook.status, hook.header = 429, map[string]string{"Retry-After": "600"}
	if _, err := e.n.Test(ctx, store.Notification{ChannelID: c.ID}); err != nil {
		t.Fatal(err)
	}
	e.n.step(ctx)
	if n := e.list(t)[0]; !n.NextAttemptAt.Equal(e.now.Add(10 * time.Minute)) {
		t.Errorf("next attempt at %v, now %v", n.NextAttemptAt, e.now)
	}
}

func TestRedirectsAndErrorsDontLeak(t *testing.T) {
	e, hook, elsewhere := setup(t), newReceiver(t), newReceiver(t)
	ctx := context.Background()
	c := e.channel(t, store.NotificationChannel{Name: "chat", Kind: store.ChannelSlack, URLEnv: "ZENITH_NOTIFY_SLACK"})
	hook.status, hook.header = 307, map[string]string{"Location": elsewhere.URL}
	closed := httptest.NewServer(nil)
	closed.Close()
	for _, address := range []string{hook.URL + "/verysecret", closed.URL + "/verysecret", "http://example.com/verysecret", "verysecret", ""} {
		e.vars["ZENITH_NOTIFY_SLACK"] = address
		if _, err := e.n.Test(ctx, store.Notification{ChannelID: c.ID}); err != nil {
			t.Fatal(err)
		}
		e.n.step(ctx)
		if n := e.list(t)[0]; n.Error == "" || strings.Contains(n.Error, "verysecret") || n.Status != store.NotificationQueued {
			t.Errorf("%q: %+v", address, n)
		}
	}
	if len(elsewhere.got) != 0 {
		t.Error("the redirect was followed")
	}
}

func TestCheckChannel(t *testing.T) {
	vars := map[string]string{"HTTPS": "https://hooks.example.com/x", "HTTP": "http://hooks.example.com/x", "USER": "https://u:p@example.com", "SHORT": "short",
		"SECRET": "0123456789abcdef", "BAD64": "whsec_***", "SHORT64": "whsec_c2hvcnQ="}
	for _, c := range []struct{ kind, url, secret, want string }{
		{"slack", "HTTPS", "", ""}, {"webhook", "HTTPS", "SECRET", ""},
		{"slack", "NONE", "", "NONE is not set"}, {"slack", "HTTP", "", "https://"}, {"slack", "USER", "", "https://"},
		{"webhook", "HTTPS", "", "is not set"}, {"webhook", "HTTPS", "SHORT", "16 or more"}, {"webhook", "HTTPS", "BAD64", "not base64"}, {"webhook", "HTTPS", "SHORT64", "16 or more"},
	} {
		err := CheckChannel(store.NotificationChannel{Kind: c.kind, URLEnv: c.url, SecretEnv: c.secret}, func(k string) string { return vars[k] })
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for name, ok := range map[string]bool{"ZENITH_NOTIFY_TEAM_1": true, "ZENITH_NOTIFY_": false, "GITHUB_TOKEN": false, "XZENITH_NOTIFY_A": false} {
		if ValidEnv(name) != ok {
			t.Errorf("ValidEnv(%s) = %v", name, !ok)
		}
	}
}

func TestTitleIsOptInAndHarmless(t *testing.T) {
	e := setup(t)
	tk := store.Task{Prompt: "Fix <!channel> login @here with password=abcdefghij0123456789\nmore of it", RepoPath: "acme/api"}
	var m Message
	_ = json.Unmarshal(e.n.taskMessage(tk, store.EventDone, true), &m)
	s := m.slack()
	if !strings.Contains(s, "login") || strings.Contains(s, "abcdefghij") || strings.Contains(s, "more of it") || strings.Contains(s, "<!channel>") || strings.Contains(s, "@here") {
		t.Errorf("Slack text = %q", s)
	}
	if got := title(store.Task{Prompt: strings.Repeat("ü", 200)}); len(got) > maxTitle+3 || !strings.HasSuffix(got, "ü…") {
		t.Errorf("long title = %q", got)
	}
	if got := title(store.Task{Persona: "sentinel"}); got != "sentinel" {
		t.Errorf("persona's title = %q", got)
	}
}

func TestSummaryDue(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse("2006-01-02 15:04", s); return v }
	for _, c := range []struct {
		every, from, to string
		want            bool
	}{
		{"daily", "2026-12-27 09:00", "2026-12-28 07:59", false},
		{"daily", "2026-12-27 09:00", "2026-12-28 08:00", true},
		{"daily", "2026-12-28 07:59", "2026-12-28 08:00", true},
		{"daily", "2026-12-28 08:00", "2026-12-28 23:00", false},
		{"weekly", "2026-12-28 08:00", "2027-01-04 07:59", false}, // Monday to Monday
		{"weekly", "2026-12-28 08:00", "2027-01-04 08:00", true},
		{"weekly", "2026-12-30 12:00", "2027-01-01 12:00", false},
	} {
		if got := summaryDue(c.every, at(c.from), at(c.to)); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestDailySummary(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	hook := newReceiver(t)
	e.vars["ZENITH_NOTIFY_SLACK"] = hook.URL
	e.channel(t, store.NotificationChannel{Name: "chat", Kind: store.ChannelSlack, URLEnv: "ZENITH_NOTIFY_SLACK", Notices: store.Notices{Summary: store.SummaryDaily}})
	e.now = e.now.Add(time.Minute)
	tk := e.ends(t, store.Task{Kind: store.KindScan, CreatedBy: "x"}, store.Finish{Status: store.TaskDone})
	if _, err := e.st.SaveFindings(ctx, store.Scan{RepoID: e.repo.ID, TaskID: tk.ID}, []protocol.Finding{
		{Fingerprint: "1", Title: "TITLETEXT", Evidence: "CODETEXT", Severity: "high"}, {Fingerprint: "2", Severity: "low"}, {Fingerprint: "3", Severity: "low"}}); err != nil {
		t.Fatal(err)
	}
	e.n.step(ctx)
	if len(hook.got) != 0 {
		t.Fatalf("too early: %+v", hook.got)
	}
	e.now = time.Date(2026, 12, 28, 8, 5, 0, 0, time.UTC)
	for range 3 {
		e.n.step(ctx)
	}
	if len(hook.got) != 1 {
		t.Fatalf("%d summaries", len(hook.got))
	}
	var m struct{ Text string }
	_ = json.Unmarshal([]byte(hook.got[0].body), &m)
	if want := "<https://zenith.example.com/findings|3 new findings>\n• <https://zenith.example.com/findings?repo_id=" + e.repo.ID + "|acme/api>: 1 high, 2 low"; m.Text != want {
		t.Errorf("summary = %q, want %q", m.Text, want)
	}
	// Nothing new the next day: no message.
	e.now = e.now.Add(24 * time.Hour)
	e.n.step(ctx)
	if len(hook.got) != 1 {
		t.Error("an empty summary was sent")
	}
}

func TestEmailStopsWithAccess(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.n.Mail = &Mailer{Addr: "127.0.0.1:1"}
	_, _ = e.st.PutSubscriber(ctx, store.Subscriber{Subject: "1", Email: "asha@example.com", Verified: true, Notices: everything})
	e.ends(t, store.Task{CreatedBy: "asha@example.com"}, store.Finish{Status: store.TaskDone})
	if err := e.n.queueTasks(ctx); err != nil {
		t.Fatal(err)
	}
	_ = e.st.UpdateSubscriberIdentity(ctx, "1", "asha@example.com", nil, false)
	e.n.step(ctx)
	if n := e.list(t)[0]; n.Status != store.NotificationFailed || !strings.Contains(n.Error, "may no longer") {
		t.Errorf("%+v", n)
	}
}

func TestRunSendsWhenWoken(t *testing.T) {
	e, hook := setup(t), newReceiver(t)
	e.vars["ZENITH_NOTIFY_SLACK"] = hook.URL
	c := e.channel(t, store.NotificationChannel{Name: "chat", Kind: store.ChannelSlack, URLEnv: "ZENITH_NOTIFY_SLACK"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.n.Run(ctx); close(done) }()
	if _, err := e.n.Test(ctx, store.Notification{ChannelID: c.ID}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		hook.mu.Lock()
		n := len(hook.got)
		hook.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("not sent")
		}
	}
	cancel()
	<-done
	(*Notifier)(nil).Wake() // consoles without one
}

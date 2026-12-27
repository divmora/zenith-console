package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/notify"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

// withNotifier runs a notifier whose Slack channel posts to the returned
// channel.
func (e *env) withNotifier(t *testing.T, mail *notify.Mailer) chan string {
	t.Helper()
	got := make(chan string, 20)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	vars := map[string]string{"ZENITH_NOTIFY_SLACK": hook.URL, "ZENITH_NOTIFY_URL": hook.URL, "ZENITH_NOTIFY_SECRET": "0123456789abcdef", "GH_TOKEN": "x"}
	e.srv.Getenv = func(k string) string { return vars[k] }
	e.srv.Notifier = &notify.Notifier{Store: e.st, Log: quiet, Getenv: e.srv.Getenv, PublicURL: "https://zenith.example.com", Mail: mail, Allowed: e.srv.Auth.MayNotify}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.Notifier.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; hook.Close() })
	return got
}

func receive(t *testing.T, c chan string) string {
	t.Helper()
	select {
	case s := <-c:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("no message")
		return ""
	}
}

func TestChannelTellsOfAWaitingPlan(t *testing.T) {
	e := setup(t)
	got := e.withNotifier(t, nil)
	e.withRunner(t, executortest.Script{ExitCode: 10, Lines: [][]byte{[]byte(`{"v":1,"seq":1,"type":"task_finished","result":{"status":"awaiting_approval","plan":"SECRETPLAN"}}`)},
		Files: map[string][]byte{"checkpoint.json": []byte(`{"base_sha":"abc"}`)}},
		func(r *tasks.Runner) { r.Notifier = e.srv.Notifier })
	e.srv.Getenv = e.srv.Notifier.Getenv
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepoDirect(t)
	var c channelView
	if code := e.do(t, "POST", "/api/v1/notification-channels", map[string]any{"name": "Team", "kind": "slack", "url_env": "ZENITH_NOTIFY_SLACK", "events": []string{"plan_waiting"}, "repo_ids": []string{repo.ID}}, &c); code != http.StatusCreated || c.Problem != "" {
		t.Fatalf("create channel: %d %+v", code, c)
	}
	var tk store.Task
	if code := e.do(t, "POST", "/api/v1/tasks", map[string]any{"repo_id": repo.ID, "task": "Do it", "approve_plan": true}, &tk); code != http.StatusCreated {
		t.Fatalf("create task: %d", code)
	}
	if s := receive(t, got); !strings.Contains(s, "https://zenith.example.com/tasks/"+tk.ID) || !strings.Contains(s, "waiting for approval") || strings.Contains(s, "SECRETPLAN") || strings.Contains(s, "Do it") {
		t.Errorf("message = %s", s)
	}
	if code := e.do(t, "POST", "/api/v1/notification-channels/"+c.ID+"/test", nil, nil); code != http.StatusAccepted {
		t.Errorf("test: %d", code)
	}
	if s := receive(t, got); !strings.Contains(s, "test message") {
		t.Errorf("test message = %s", s)
	}
	var list []store.Notification
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if e.do(t, "GET", "/api/v1/notification-deliveries?status=sent", nil, &list); len(list) == 2 {
			break
		}
	}
	if len(list) != 2 || list[1].Event != "plan_waiting" || list[1].Recipient != "Team" {
		t.Errorf("deliveries = %+v", list)
	}
	if code := e.do(t, "POST", "/api/v1/notification-deliveries/"+list[0].ID+"/retry", nil, nil); code != http.StatusConflict {
		t.Errorf("retry of a sent one: %d", code)
	}
}

func TestChannelRules(t *testing.T) {
	e := setup(t)
	e.withNotifier(t, nil)
	e.signIn(t, "boss@example.com")
	_, repo := e.addRepoDirect(t)
	body := func(mod map[string]any) map[string]any {
		m := map[string]any{"name": "Hook", "kind": "webhook", "url_env": "ZENITH_NOTIFY_URL", "secret_env": "ZENITH_NOTIFY_SECRET", "events": []string{"task_done"}, "repo_ids": []string{repo.ID}}
		for k, v := range mod {
			m[k] = v
		}
		return m
	}
	const path = "/api/v1/notification-channels"
	for name, mod := range map[string]map[string]any{
		"no name": {"name": " "}, "kind": {"kind": "carrier pigeon"}, "another secret of the console": {"url_env": "GH_TOKEN"}, "same variable": {"secret_env": "ZENITH_NOTIFY_URL"},
		"no secret": {"secret_env": ""}, "unset": {"url_env": "ZENITH_NOTIFY_NONE"}, "event": {"events": []string{"new_findings"}}, "summary": {"summary": "hourly"},
		"repository": {"repo_ids": []string{"x"}}, "Slack with a secret": {"kind": "slack"},
	} {
		if code := e.do(t, "POST", path, body(mod), nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	var c channelView
	if code := e.do(t, "POST", path, body(nil), &c); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	// Its repository is removed: the channel can still be changed, and doesn't
	// start to cover all of them.
	if err := e.st.DeleteRepo(context.Background(), repo.ID); err != nil {
		t.Fatal(err)
	}
	if code := e.do(t, "PUT", path+"/"+c.ID, body(map[string]any{"name": "New", "summary": "daily"}), &c); code != 200 || c.Name != "New" || c.Summary != "daily" || len(c.RepoIDs) != 1 {
		t.Errorf("update: %d %+v", code, c)
	}
	if code := e.do(t, "PUT", path+"/"+c.ID, body(map[string]any{"repo_ids": []string{}}), nil); code != http.StatusBadRequest {
		t.Errorf("limit dropped by an empty list: %d", code)
	}
	if code := e.do(t, "PUT", path+"/nope", body(nil), nil); code != http.StatusNotFound {
		t.Errorf("unknown channel: %d", code)
	}
	if code := e.do(t, "DELETE", path+"/"+c.ID, nil, nil); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	var actions []string
	l, _ := e.st.ListAudit(context.Background(), 3)
	for _, a := range l {
		actions = append(actions, a.Action)
	}
	if s := strings.Join(actions, " "); s != "notification_channel.delete notification_channel.update notification_channel.create" {
		t.Errorf("audit = %s", s)
	}
}

func TestOwnNotifications(t *testing.T) {
	e := setup(t)
	e.withNotifier(t, &notify.Mailer{Addr: "127.0.0.1:1"})
	e.signIn(t, "dev@example.com")
	var mine myNotifications
	if code := e.do(t, "GET", "/api/v1/notifications", nil, &mine); code != 200 || mine.Email != "dev@example.com" || mine.Problem != "" || mine.Events == nil || len(mine.Events) != 0 {
		t.Errorf("nothing chosen yet: %d %+v", code, mine)
	}
	if code := e.do(t, "POST", "/api/v1/notifications/test", nil, nil); code != http.StatusBadRequest {
		t.Errorf("test before saving: %d", code)
	}
	if code := e.do(t, "PUT", "/api/v1/notifications", map[string]any{"events": []string{"task_failed", "plan_waiting"}, "summary": "weekly", "all_tasks": true}, &mine); code != 200 {
		t.Fatalf("save: %d", code)
	}
	if e.do(t, "GET", "/api/v1/notifications", nil, &mine); len(mine.Events) != 2 || mine.Summary != "weekly" || !mine.AllTasks {
		t.Errorf("saved %+v", mine)
	}
	if code := e.do(t, "PUT", "/api/v1/notifications", map[string]any{"events": []string{}, "email": "someone@else.example"}, nil); code != http.StatusBadRequest {
		t.Errorf("another address: %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/notifications/test", nil, nil); code != http.StatusAccepted {
		t.Errorf("test: %d", code)
	}
	for _, p := range []string{"GET /api/v1/notification-channels", "POST /api/v1/notification-channels", "GET /api/v1/notification-deliveries", "POST /api/v1/notification-deliveries/x/retry"} {
		method, path, _ := strings.Cut(p, " ")
		if code := e.do(t, method, path, map[string]any{}, nil); code != http.StatusForbidden {
			t.Errorf("%s as a member: %d", p, code)
		}
	}
	e.srv.Notifier = &notify.Notifier{}
	if e.do(t, "GET", "/api/v1/notifications", nil, &mine); !strings.Contains(mine.Problem, "not set up") {
		t.Errorf("without a mail server: %+v", mine)
	}
}

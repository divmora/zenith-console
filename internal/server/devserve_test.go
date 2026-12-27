package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/auth/authtest"
	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/notify"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

// TestDevServe runs the whole console with a fake identity provider, an
// in-memory store and scripted tasks, for working on the web UI:
//
//	ZENITH_CONSOLE_DEV_SERVE=127.0.0.1:8899 go test -run TestDevServe -timeout 0 ./internal/server/
//
// then open http://127.0.0.1:8899/auth/login (signs in at once as an admin).
func TestDevServe(t *testing.T) {
	addr := os.Getenv("ZENITH_CONSOLE_DEV_SERVE")
	if addr == "" {
		t.Skip("set ZENITH_CONSOLE_DEV_SERVE=host:port to run the console for UI work")
	}
	ctx := context.Background()
	idp := authtest.New(t)
	idp.As(map[string]any{"sub": "dev-1", "email": "asha@example.com", "email_verified": true, "name": "Asha Rao"})
	lic, _ := licensetest.Plan(t, "enterprise")
	st := store.NewMemory()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := &config.Config{PublicURL: "http://" + addr, Secret: []byte(strings.Repeat("d", 32)), SessionTTL: 12 * time.Hour,
		OIDC: config.OIDC{Issuer: idp.URL(), ClientID: "zc", GroupsClaim: "groups", RequireEmailVerified: true, AdminEmails: []string{"asha@example.com"}}}
	a, err := auth.New(ctx, cfg, st, lic, log)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"GITHUB_TOKEN": "x", "GITHUB_WEBHOOK_SECRET": "dev-webhook-secret-123", "ZENITH_REPO_SECRET_NPM": "npm-dev-token-123", "ZENITH_REPO_SECRET_STRIPE": "stripe-dev-key-123"}
	h, _ := st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", TokenEnv: "GITHUB_TOKEN",
		APIURL:           "http://127.0.0.1:1", // no calls to the real API: the pull requests are made up
		WebhookSecretEnv: "GITHUB_WEBHOOK_SECRET", CreatedBy: "asha@example.com"})
	api, _ := st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "acme/payments-api", DefaultBranch: "main", CreatedBy: "asha@example.com"})
	web, _ := st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "acme/storefront", DefaultBranch: "develop", CreatedBy: "asha@example.com"})
	_ = st.SetSetting(ctx, store.SettingSandboxImages, `["registry.example.com/zenith-node:24","registry.example.com/zenith-php:8.5"]`)
	_, _ = st.SetRepoEnvironment(ctx, web.ID, store.RepoEnvironment{Image: "registry.example.com/zenith-node:24", SetupScript: "npm ci\nnpx playwright install chromium\n", Variables: []store.RepoVariable{
		{Name: "NODE_ENV", Value: "test"}, {Name: "NPM_TOKEN", SecretEnv: "ZENITH_REPO_SECRET_NPM"}, {Name: "STRIPE_TEST_KEY", SecretEnv: "ZENITH_REPO_SECRET_STRIPE", Agent: true}}})

	var kindMu sync.Mutex
	kinds := map[string]string{}
	// Thirty days of history for the Metrics page.
	for d := 30; d >= 1; d-- {
		day := time.Now().UTC().AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour)
		n := 2 + (d*7)%5
		for i := range n {
			start := day.Add(time.Duration(i) * 47 * time.Minute)
			st.SetClock(func() time.Time { return start })
			tk, _ := st.CreateTask(ctx, store.Task{RepoID: api.ID, HostID: h.ID, RepoPath: api.Path, BaseBranch: "main", Prompt: "history", CreatedBy: "asha@example.com"})
			_, _ = st.ClaimTask(ctx, "seed", "img", 0)
			end := start.Add(time.Duration(3+(i*5+d)%14) * time.Minute)
			st.SetClock(func() time.Time { return end })
			status := []string{store.TaskDone, store.TaskDone, store.TaskFailed, store.TaskDone, store.TaskAwaitingApproval, store.TaskDone, store.TaskCancelled}[(i+d)%7]
			code := 0
			in := int64(20000 + (i*13+d*7)%9*6000)
			_ = st.FinishTask(ctx, tk.ID, store.Finish{Status: status, ExitCode: &code, CommitSHA: "c", Bundle: []byte("b"),
				Usage: &store.TaskUsage{InputTokens: in, OutputTokens: in / 20, CostUSD: float64(in)*0.45/1e6 + float64(in/20)*1.8/1e6}})
			if status == store.TaskDone && (i+d)%3 == 0 {
				_, _ = st.StartPublish(ctx, tk.ID, "asha@example.com", false)
				_ = st.FinishPublish(ctx, tk.ID, store.PublishOutcome{URL: "https://github.com/acme/payments-api/pull/1", Number: 1})
			}
		}
	}
	st.SetClock(time.Now)
	fake := &executortest.Fake{Script: func(j executor.Job) executortest.Script {
		kindMu.Lock()
		defer kindMu.Unlock()
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{Lines: [][]byte{[]byte(`{"url":"https://github.com/acme/payments-api/pull/128","number":128,"draft":false}`)}}
		}
		if tk, err := st.GetTask(ctx, j.ID); err == nil && tk.Kind == store.KindScan {
			return scripts["scan"]
		} else if err == nil && tk.Kind == store.KindSetup {
			if tk.RepoID == web.ID {
				return executortest.Script{Setup: executor.SetupResult{ExitCode: 1, Output: "npm error code E401\nnpm error Incorrect or missing password for npm-dev-token-123.\n"}}
			}
			return executortest.Script{Setup: executor.SetupResult{Output: "go: downloading github.com/jackc/pgx/v5 v5.7.6\ngo: downloading golang.org/x/sync v0.18.0\n", Reverted: []string{"go.sum"}}}
		} else if err == nil && tk.FindingID != "" {
			return scripts["plan"]
		}
		return scripts[kinds[j.ID]]
	}}
	ms := &models.Service{Store: st, Getenv: func(k string) string { return vars[k] }}
	_, _ = st.PutModelProfile(ctx, store.ModelProfile{Name: "qwen-coder", Provider: "bedrock", Model: "qwen.qwen3-coder-next", Region: "us-east-1", InputPrice: 0.45, OutputPrice: 1.8, CreatedBy: "asha@example.com"})
	_, _ = st.PutModelProfile(ctx, store.ModelProfile{Name: "claude", Provider: "anthropic", Model: "claude-sonnet-5-5", InputPrice: 3, OutputPrice: 15, CachedInputPrice: new(0.3), CacheWritePrice: new(3.75), CreatedBy: "asha@example.com"})
	_, _ = st.PutModelProfile(ctx, store.ModelProfile{Name: "gateway", Provider: "openai-compatible", Model: "kimi-k2.5", APIKeyEnv: "ZENITH_MODEL_KEY_GATEWAY", BaseURL: "https://llm.internal.example.com/v1", CreatedBy: "asha@example.com"})
	_ = ms.SetChoice(ctx, models.Choice{Default: "qwen-coder", Fallback: []string{"claude"}})
	_ = tasks.SaveBudgets(ctx, st, tasks.Budgets{DailyTokens: 200000, RepoDailyTokens: 120000})
	vars["ANTHROPIC_API_KEY"], vars["AWS_ACCESS_KEY_ID"], vars["AWS_SECRET_ACCESS_KEY"] = "x", "x", "x"
	runner := &tasks.Runner{Store: st, Exec: fake, Lic: lic, Log: log, Getenv: func(k string) string { return vars[k] }, Models: ms,
		Cfg: tasks.Config{Image: "ghcr.io/divmora/zenith:0.5.0", MaxConcurrency: 1, TaskTimeout: time.Hour, Poll: 200 * time.Millisecond}}
	srv := &Server{Store: st, Auth: a, License: lic, Log: log, Tasks: runner, Getenv: func(k string) string { return vars[k] }, PublicURL: "http://" + addr, Models: ms}
	devNotifications(t, srv, st, vars, web)
	runner.Notifier = srv.Notifier
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go srv.Notifier.Run(rctx)
	go runner.Run(rctx)

	add := func(r store.Repo, by, prompt, persona string) store.Task {
		kind, _, _ := strings.Cut(prompt, ":")
		tk, _ := st.CreateTask(ctx, store.Task{RepoID: r.ID, HostID: r.HostID, RepoPath: r.Path, BaseBranch: r.DefaultBranch, Prompt: prompt, Persona: persona, CreatedBy: by, ApprovePlan: kind == "plan"})
		kindMu.Lock()
		kinds[tk.ID] = kind
		kindMu.Unlock()
		runner.Wake()
		for {
			got, _ := st.GetTask(ctx, tk.ID)
			if got.Status != store.TaskQueued {
				return got
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	add(web, "ravi@example.com", "fail: Upgrade the checkout page to the new payment widget", "")
	add(api, "asha@example.com", "done: Add a /healthz endpoint that returns 200 and the build version.\nCover it with a test.", "")
	planTask := add(web, "ravi@example.com", "plan: Move the cart totals into a pure function and cover it with tests", "")
	_ = planTask
	add(api, "asha@example.com", "run: Review the webhook handlers for missing signature checks", "sentinel")
	_, _ = st.CreateTask(ctx, store.Task{RepoID: web.ID, HostID: web.HostID, RepoPath: web.Path, BaseBranch: "develop",
		Prompt: "Resolve Issue #57: Coupon applied twice on reload\n\nSteps: apply SAVE10, reload the cart.", CreatedBy: "github:ravi-k",
		Source: store.SourceIssue, IssueNumber: 57, IssueURL: "https://github.com/acme/storefront/issues/57"})

	devFindings(ctx, st, api, web)
	devReview(ctx, st, api)
	nightly := time.Now().Add(20 * time.Hour)
	_, _ = st.CreateSchedule(ctx, store.Schedule{Name: "Nightly security review", RepoID: api.ID, Cron: "0 2 * * *", Persona: "sentinel", Enabled: true, NextRunAt: &nightly, CreatedBy: "asha@example.com"})
	weekly := time.Now().Add(100 * time.Hour)
	_, _ = st.CreateSchedule(ctx, store.Schedule{Name: "Weekly test gaps", RepoID: web.ID, Cron: "0 6 * * MON", Persona: "probe", ApprovePlan: true, Enabled: false, NextRunAt: &weekly, CreatedBy: "asha@example.com"})

	scans, _ := st.CreateSchedule(ctx, store.Schedule{Name: "Rolling scan", RepoID: api.ID, Cron: "0 */6 * * *", Kind: store.KindScan, Personas: []string{"sentinel", "bolt"},
		Areas: []string{"internal/webhooks", "internal/store", "legacy"}, MaxTokens: 1_000_000, Enabled: true, NextRunAt: &nightly, CreatedBy: "asha@example.com"})
	for i, status := range []string{store.TaskDone, store.TaskBudgetExceeded} {
		st.SetClock(func() time.Time { return time.Now().Add(-time.Duration(20-6*i) * time.Hour) })
		a := store.AreaScan{ScheduleID: scans.ID, Persona: "sentinel", Area: scans.Areas[i]}
		tk, _ := st.StartAreaScan(ctx, a, store.Task{RepoID: api.ID, HostID: api.HostID, RepoPath: api.Path, BaseBranch: "main", Kind: store.KindScan, Persona: "sentinel",
			Prompt: "Scan only " + a.Area, MaxTokens: scans.MaxTokens, CreatedBy: "schedule:" + scans.Name, Source: store.SourceSchedule})
		_ = st.FinishTask(ctx, tk.ID, store.Finish{Status: status})
		_ = st.FinishAreaScan(ctx, tk.ID, status, 2*i, i == 0)
		st.SetClock(time.Now)
		if i == 0 {
			_ = st.SkipArea(ctx, a)
		}
	}
	_ = st.SkipArea(ctx, store.AreaScan{ScheduleID: scans.ID, Persona: "sentinel", Area: "legacy", Missing: true})

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(os.Stderr, "\nconsole on http://%s/auth/login\n\n", addr)
	_ = (&http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}).Serve(ln)
}

// devNotifications sets up one channel that works and one that is down; the
// mail server is made up.
func devNotifications(t *testing.T, srv *Server, st store.Store, vars map[string]string, web store.Repo) {
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.Error(w, "channel_is_archived", http.StatusGone)
		}
	}))
	t.Cleanup(hook.Close)
	vars["ZENITH_NOTIFY_SLACK_URL"], vars["ZENITH_NOTIFY_WEBHOOK_URL"], vars["ZENITH_NOTIFY_WEBHOOK_SECRET"] = hook.URL+"/ok", hook.URL+"/down", "dev-notify-secret-123"
	srv.Notifier = &notify.Notifier{Store: st, Log: srv.Log, Getenv: srv.Getenv, PublicURL: srv.PublicURL, Allowed: srv.Auth.MayNotify,
		Mail: &notify.Mailer{Addr: "127.0.0.1:1", From: mail.Address{Address: "zenith@example.com"}, TLS: notify.TLSNone}}
	// Nobody is told about the made-up history.
	for old, _ := st.PendingNotices(context.Background(), 1000); len(old) > 0; old = old[1:] {
		_ = st.AddTaskNotices(context.Background(), old[0], nil)
	}
	_, _ = st.CreateChannel(context.Background(), store.NotificationChannel{Name: "#agents", Kind: store.ChannelSlack, URLEnv: "ZENITH_NOTIFY_SLACK_URL", CreatedBy: "asha@example.com",
		Notices: store.Notices{Events: []string{store.EventPlan, store.EventFailed}, Summary: store.SummaryDaily}})
	_, _ = st.CreateChannel(context.Background(), store.NotificationChannel{Name: "Storefront on-call", Kind: store.ChannelWebhook, URLEnv: "ZENITH_NOTIFY_WEBHOOK_URL", SecretEnv: "ZENITH_NOTIFY_WEBHOOK_SECRET",
		RepoIDs: []string{web.ID}, CreatedBy: "asha@example.com", Notices: store.Notices{Events: []string{store.EventFailed}}})
}

func devEvent(seq int, typ string, extra map[string]any) []byte {
	m := map[string]any{"v": 1, "seq": seq, "type": typ, "time": time.Now().UTC().Format(time.RFC3339)}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

func tool(id, name string, input any) map[string]any {
	in, _ := json.Marshal(input)
	return map[string]any{"tool": map[string]any{"id": id, "name": name, "input": json.RawMessage(in)}}
}

func toolOut(id, name, out string, isErr bool, ms int) map[string]any {
	return map[string]any{"tool": map[string]any{"id": id, "name": name, "output": out, "is_error": isErr, "duration_ms": ms}}
}

func phase(name string, m map[string]any) map[string]any {
	m["phase"] = name
	return m
}

// devChangeReview is zenith's review of the "done" task: after the first
// round, or after the second.
func devChangeReview(second bool) protocol.Review {
	rv := protocol.Review{Status: protocol.ReviewCompleted, Model: "anthropic:claude-sonnet-5-5", Rounds: 1, Remarks: []protocol.ReviewRemark{
		{ID: "R1", Kind: protocol.RemarkBug, Severity: protocol.SeverityHigh, Title: "The liveness probe still calls the removed /ping route", Path: "deploy/k8s/deployment.yaml", Line: 41, Round: 1,
			Detail: "`GET /ping` now returns 404, so Kubernetes restarts every pod after three failed probes. Point the probe at `/healthz`."},
		{ID: "R2", Kind: protocol.RemarkCheckGap, Severity: protocol.SeverityLow, Title: "No test covers the version in the response", Path: "internal/http/health.go", Line: 12, Round: 1,
			Detail: "The task asked for a test. The one that was added only checks the status code, not `version`."}}}
	if second {
		rv.Rounds, rv.SentBack, rv.Remarks[0].Resolved = 2, 1, true
	}
	return rv
}

// devFindings fills the Findings page: one of each status.
func devFindings(ctx context.Context, st *store.Memory, api, web store.Repo) {
	add := func(r store.Repo, ago time.Duration, persona string, f protocol.Finding) string {
		st.SetClock(func() time.Time { return time.Now().Add(-ago) })
		defer st.SetClock(time.Now)
		f.Fingerprint, f.Confidence = "v1-"+f.Title, protocol.ConfidenceHigh
		if f.EndLine == 0 {
			f.EndLine = f.StartLine
		}
		_, _ = st.SaveFindings(ctx, store.Scan{RepoID: r.ID, Persona: persona, BaseBranch: r.DefaultBranch, BaseSHA: "1a2b3c4d5e"}, []protocol.Finding{f})
		l, _, _ := st.ListFindings(ctx, store.FindingFilter{})
		for _, x := range l {
			if x.Fingerprint == f.Fingerprint {
				return x.ID
			}
		}
		return ""
	}
	add(api, 26*time.Hour, "sentinel", devFinding)
	add(api, 26*time.Hour, "sentinel", protocol.Finding{Title: "Adyen webhooks are accepted without a signature check", Category: "security", Severity: "critical",
		Path: "internal/webhooks/adyen.go", StartLine: 31, EndLine: 36, Evidence: "func (h *Adyen) ServeHTTP(w http.ResponseWriter, r *http.Request) {\n\tvar n Notification\n\t_ = json.NewDecoder(r.Body).Decode(&n)",
		Description: "Anyone who knows the address can mark a payment as captured.", SuggestedFix: "Verify the HMAC signature before decoding.", HowToCheck: "Post an unsigned notification: it must get a 401."})
	add(web, 3*time.Hour, "bolt", protocol.Finding{Title: "The cart recalculates every total on each key press", Category: "performance", Severity: "medium", Path: "src/cart/Cart.tsx", StartLine: 42,
		Evidence: "const total = items.reduce(...)", Description: "d", SuggestedFix: "s", HowToCheck: "h"})
	task := func(r store.Repo) store.Task {
		return store.Task{RepoID: r.ID, HostID: r.HostID, RepoPath: r.Path, BaseBranch: r.DefaultBranch, Prompt: "Fix: a finding", CreatedBy: "ravi@example.com"}
	}
	for i, state := range []string{"", store.PRMerged} {
		id := add(web, time.Duration(50+i)*time.Hour, "palette", protocol.Finding{Title: []string{"Icon buttons have no accessible name", "Error messages have too little contrast"}[i],
			Category: "ux", Severity: "low", Path: "src/ui/IconButton.tsx", StartLine: 12 + i, Evidence: "<button>", Description: "d", SuggestedFix: "s", HowToCheck: "h"})
		tk, _ := st.StartFinding(ctx, id, task(web))
		_ = st.FinishTask(ctx, tk.ID, store.Finish{Status: store.TaskDone, CommitSHA: "c", Bundle: []byte("b")})
		_, _ = st.StartPublish(ctx, tk.ID, "ravi@example.com", false)
		url := fmt.Sprintf("https://github.com/acme/storefront/pull/%d", 90+i)
		_ = st.FinishPublish(ctx, tk.ID, store.PublishOutcome{URL: url, Number: 90 + i})
		_ = st.SyncFindings(ctx)
		if state != "" {
			_, _ = st.ClosePullRequest(ctx, id, url, state, time.Now())
		}
	}
	id := add(api, 26*time.Hour, "sentinel", protocol.Finding{Title: "A test key is committed in the fixtures", Category: "security", Severity: "high", Path: "testdata/key.pem", StartLine: 1,
		Evidence: "[REDACTED]", Description: "d", SuggestedFix: "s", HowToCheck: "h"})
	_, _ = st.DismissFinding(ctx, id, "asha@example.com", "A throwaway key that only the tests use.")
}

// devReview adds a finished task for review comments, on the pull request
// that the history opened.
func devReview(ctx context.Context, st *store.Memory, r store.Repo) {
	pr, err := st.FindPullRequest(ctx, r.ID, 1)
	if err != nil {
		return
	}
	comments := []store.ReviewComment{
		{Kind: store.CommentThread, ReplyTo: "1", Comment: protocol.Comment{ID: "1", Author: "ravi-k", Path: "internal/http/router.go", Line: 21, Body: "Return the build version too."}},
		{Kind: store.CommentThread, ReplyTo: "2", Comment: protocol.Comment{ID: "2", Author: "ravi-k", Path: "internal/http/health.go", Line: 9, Body: "Does this need a lock?"}},
		{Kind: store.CommentGeneral, Comment: protocol.Comment{ID: "comment-3", Author: "ravi-k", Body: "Mention it in the README."}},
	}
	tk, _, _ := st.QueueReviewComments(ctx, pr.ID, store.Task{Prompt: "Address the review comments on pull request #1", CreatedBy: "github:ravi-k"}, comments, time.Now())
	verified := true
	res, _ := json.Marshal(protocol.Result{V: 1, Status: protocol.StatusDone, Summary: "`/healthz` returns the build version, and the README lists it.", Task: tk.Prompt,
		Model: "bedrock:qwen.qwen3-coder-next", Branch: "zenith/healthz", CommitSHA: "8c1f0a2b7d", Revision: true, Verified: &verified, Comments: []protocol.HandledComment{
			{ID: "1", Author: "ravi-k", Path: "internal/http/router.go", Line: 21, Outcome: protocol.CommentChanged, Note: "`health` now writes `version.Version`; the test checks it."},
			{ID: "2", Author: "ravi-k", Path: "internal/http/health.go", Line: 9, Outcome: protocol.CommentNotChanged, Note: "The version is set at build time and never written, so reading it needs no lock."},
			{ID: "comment-3", Author: "ravi-k", Outcome: protocol.CommentChanged, Note: "Added to the endpoints table."}}})
	_ = st.FinishTask(ctx, tk.ID, store.Finish{Status: store.TaskDone, Result: res, Branch: "zenith/healthz", CommitSHA: "8c1f0a2b7d", Bundle: []byte("b"), Publish: true})
	_ = st.FinishPublish(ctx, tk.ID, store.PublishOutcome{URL: pr.URL, Number: pr.Number})
}

var devFinding = protocol.Finding{Title: "SQL injection in the payment search", Category: "security", Severity: "high",
	Path: "internal/store/payments.go", StartLine: 88, EndLine: 90,
	Evidence:     "\tq := \"SELECT id, amount FROM payments WHERE reference LIKE '%\" + ref + \"%'\"\n\trows, err := s.db.QueryContext(ctx, q)\n\tif err != nil {",
	Description:  "`ref` comes from the `reference` query parameter of `GET /v1/payments` and is put into the SQL text as it is. A caller can read other merchants' payments with a crafted value.",
	SuggestedFix: "Pass the value as a parameter:\n\n- change the condition to `reference LIKE $1`\n- give `\"%\" + ref + \"%\"` as the argument",
	HowToCheck:   "Search for `' OR 1=1 --`. It must return no payments instead of all of them."}

const devDiff = `diff --git a/internal/http/health.go b/internal/http/health.go
new file mode 100644
index 0000000..3b18e51
--- /dev/null
+++ b/internal/http/health.go
@@ -0,0 +1,14 @@
+package http
+
+import (
+	"encoding/json"
+	"net/http"
+
+	"github.com/acme/payments-api/internal/version"
+)
+
+// health answers load balancer checks with the running version.
+func health(w http.ResponseWriter, _ *http.Request) {
+	w.Header().Set("Content-Type", "application/json")
+	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": version.Version})
+}
diff --git a/internal/http/router.go b/internal/http/router.go
index 9f2c1aa..c41d0e2 100644
--- a/internal/http/router.go
+++ b/internal/http/router.go
@@ -18,6 +18,7 @@ func NewRouter(s *Server) http.Handler {
 	mux := http.NewServeMux()
 	mux.HandleFunc("POST /v1/payments", s.createPayment)
 	mux.HandleFunc("GET /v1/payments/{id}", s.getPayment)
+	mux.HandleFunc("GET /healthz", health)
-	mux.HandleFunc("GET /ping", ping)
 	return withRequestID(mux)
 }
`

var scripts = map[string]executortest.Script{
	"scan": {
		Lines: [][]byte{
			devEvent(1, "task_started", map[string]any{"model": "bedrock:qwen.qwen3-coder-next", "task": map[string]any{"task": "scan", "base_sha": "1a2b3c4d5e"}}),
			devEvent(2, "tool_call", tool("s1", "grep", map[string]any{"pattern": "QueryContext", "path": "internal"})),
			devEvent(3, "tool_result", toolOut("s1", "grep", "internal/store/payments.go:89:\trows, err := s.db.QueryContext(ctx, q)", false, 30)),
			devEvent(4, "finding", map[string]any{"finding": func() protocol.Finding { f := devFinding; f.Fingerprint, f.Confidence = "v1-scan", "high"; return f }()}),
			devEvent(5, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "done", "task": "scan", "model": "bedrock:qwen.qwen3-coder-next",
				"summary": "Read the storage layer and the webhook handlers.", "steps": 4, "usage": map[string]any{"input_tokens": 18200, "output_tokens": 700, "model_calls": 4}, "limits": map[string]any{}}}),
		},
	},
	"plan": {
		Lines: [][]byte{
			devEvent(1, "task_started", map[string]any{"model": "bedrock:qwen.qwen3-coder-next"}),
			devEvent(2, "tool_call", tool("p1", "grep", map[string]any{"pattern": "total", "path": "src/cart"})),
			devEvent(3, "tool_result", toolOut("p1", "grep", "src/cart/Cart.tsx:42:  const total = items.reduce(...)", false, 30)),
			devEvent(4, "plan_proposed", map[string]any{"text": "plan"}),
			devEvent(5, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "awaiting_approval", "task": "Move the cart totals", "model": "bedrock:qwen.qwen3-coder-next",
				"plan":  "1. Add `src/cart/totals.ts` with `cartTotals(items, coupon)`, a pure function returning subtotal, discount, tax and total.\n2. Use it in `Cart.tsx` and `Checkout.tsx` instead of the inline `reduce`.\n3. Add `totals.test.ts`: empty cart, coupon over the subtotal, tax rounding.\n\nVerify with `pnpm test`. Assumes tax stays at 18% as in `config.ts`.",
				"steps": 3, "usage": map[string]any{"input_tokens": 15200, "output_tokens": 900, "model_calls": 3}, "limits": map[string]any{}}}),
		},
		ExitCode: 10,
		Files:    map[string][]byte{"checkpoint.json": []byte(`{"v":1,"base_sha":"1a2b3c4","plan":"..."}`)},
	},
	"done": {
		Lines: [][]byte{
			devEvent(1, "task_started", map[string]any{"model": "bedrock:qwen.qwen3-coder-next"}),
			devEvent(2, "check", map[string]any{"check": map[string]any{"command": "go test ./...", "stage": "baseline", "passed": true, "exit_code": 0, "duration_ms": 8120}}),
			devEvent(3, "assistant_text", map[string]any{"text": "I'll look at how routes are registered, then add the endpoint next to the others."}),
			devEvent(4, "tool_call", tool("t1", "grep", map[string]any{"pattern": "HandleFunc", "path": "internal/http"})),
			devEvent(5, "tool_result", toolOut("t1", "grep", "internal/http/router.go:19:\tmux.HandleFunc(\"POST /v1/payments\", s.createPayment)\ninternal/http/router.go:20:\tmux.HandleFunc(\"GET /v1/payments/{id}\", s.getPayment)", false, 40)),
			devEvent(6, "tool_call", tool("t2", "write_file", map[string]any{"path": "internal/http/health.go", "content": "package http\n..."})),
			devEvent(7, "tool_result", toolOut("t2", "write_file", "Wrote internal/http/health.go (14 lines).", false, 3)),
			devEvent(8, "tool_call", tool("t3", "edit_file", map[string]any{"path": "internal/http/router.go"})),
			devEvent(9, "tool_result", toolOut("t3", "edit_file", "Edited internal/http/router.go.", false, 2)),
			devEvent(10, "tool_call", tool("t4", "run_command", map[string]any{"command": "go test ./internal/http/..."})),
			devEvent(11, "tool_result", toolOut("t4", "run_command", "ok  \tgithub.com/acme/payments-api/internal/http\t0.412s", false, 5230)),
			devEvent(12, "usage", map[string]any{"usage": map[string]any{"input_tokens": 41230, "output_tokens": 2210, "model_calls": 6}}),
			devEvent(13, "check", map[string]any{"check": map[string]any{"command": "go test ./...", "stage": "final", "round": 1, "passed": true, "exit_code": 0, "duration_ms": 9410}}),
			devEvent(14, "model_call", map[string]any{"phase": "review"}),
			devEvent(15, "assistant_text", map[string]any{"phase": "review", "text": "The diff removes a route, so I'll check who still calls it."}),
			devEvent(16, "tool_call", phase("review", tool("r1", "grep", map[string]any{"pattern": "/ping", "path": "."}))),
			devEvent(17, "tool_result", phase("review", toolOut("r1", "grep", "deploy/k8s/deployment.yaml:41:            path: /ping", false, 25))),
			devEvent(18, "tool_call", phase("review", tool("r2", "submit_review", map[string]any{"remarks": []any{}}))),
			devEvent(19, "tool_result", phase("review", toolOut("r2", "submit_review", "ok", false, 1))),
			devEvent(20, "review", map[string]any{"review": devChangeReview(false)}),
			devEvent(21, "tool_call", tool("t5", "edit_file", map[string]any{"path": "deploy/k8s/deployment.yaml"})),
			devEvent(22, "tool_result", toolOut("t5", "edit_file", "Edited deploy/k8s/deployment.yaml.", false, 2)),
			devEvent(23, "tool_call", phase("review", tool("r3", "read_file", map[string]any{"path": "deploy/k8s/deployment.yaml"}))),
			devEvent(24, "tool_result", phase("review", toolOut("r3", "read_file", "path: /healthz", false, 2))),
			devEvent(25, "review", map[string]any{"review": devChangeReview(true)}),
			devEvent(26, "usage", map[string]any{"usage": map[string]any{"input_tokens": 56430, "output_tokens": 2910, "model_calls": 9,
				"review": map[string]any{"input_tokens": 15200, "output_tokens": 700, "model_calls": 3, "cost": 0.0581, "currency": "USD"}}}),
			devEvent(27, "committed", map[string]any{"commit": map[string]any{"sha": "8c41f0e2a9", "branch": "zenith/add-healthz-3f9a1c", "files": []string{"internal/http/health.go", "internal/http/router.go"}}}),
			devEvent(28, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "done", "task": "Add a /healthz endpoint", "model": "bedrock:qwen.qwen3-coder-next",
				"summary": "Added `GET /healthz`, which returns `{\"status\":\"ok\",\"version\":...}` for load balancer checks, and removed the unused `/ping` route.\n\nVerified with `go test ./...` (all packages pass).",
				"branch":  "zenith/add-healthz-3f9a1c", "base_sha": "1a2b3c4", "commit_sha": "8c41f0e2a9", "files": []string{"internal/http/health.go", "internal/http/router.go"}, "verified": true,
				"checks":   []any{map[string]any{"command": "go test ./...", "stage": "final", "round": 1, "passed": true, "exit_code": 0, "duration_ms": 9410}},
				"warnings": []string{"the summary mentions files that are not in the change or the repository: internal/http/ping.go"},
				"review":   devChangeReview(true),
				"steps":    6, "usage": map[string]any{"input_tokens": 56430, "output_tokens": 2910, "model_calls": 9, "cost": 0.0806, "currency": "USD",
					"review": map[string]any{"input_tokens": 15200, "output_tokens": 700, "model_calls": 3, "cost": 0.0581, "currency": "USD"}}, "limits": map[string]any{}}}),
		},
		Diff:   devDiff,
		Bundle: []byte("bundle"),
	},
	"fail": {
		Lines: [][]byte{
			devEvent(1, "task_started", map[string]any{"model": "bedrock:qwen.qwen3-coder-next"}),
			devEvent(2, "assistant_text", map[string]any{"text": "The new widget needs the payments SDK v4, which isn't in package.json."}),
			devEvent(3, "tool_call", tool("t1", "run_command", map[string]any{"command": "pnpm add @acme/pay-widget@4"})),
			devEvent(4, "tool_result", toolOut("t1", "run_command", "ERR_PNPM_FETCH_404  GET https://registry.npmjs.org/@acme%2Fpay-widget: Not Found - 404", true, 2100)),
			devEvent(5, "warning", map[string]any{"text": "checks that could not run, so the change is not verified: pnpm test"}),
			devEvent(6, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "failed", "task": "Upgrade the checkout page", "model": "bedrock:qwen.qwen3-coder-next",
				"error": "The payment widget package is not published to the public registry; the sandbox cannot install it.",
				"steps": 3, "usage": map[string]any{"input_tokens": 9800, "output_tokens": 640, "model_calls": 3}, "limits": map[string]any{}}}),
		},
		ExitCode: 30,
	},
	"run": {
		Lines: [][]byte{
			devEvent(1, "task_started", map[string]any{"model": "bedrock:qwen.qwen3-coder-next"}),
			devEvent(2, "assistant_text", map[string]any{"text": "As Sentinel I'll start with the webhook entry points and how they verify signatures."}),
			devEvent(3, "tool_call", tool("t1", "list_files", map[string]any{"path": "internal/webhooks"})),
			devEvent(4, "tool_result", toolOut("t1", "list_files", "stripe.go\nadyen.go\nverify.go\nverify_test.go", false, 4)),
			devEvent(5, "tool_call", tool("t2", "read_file", map[string]any{"path": "internal/webhooks/adyen.go"})),
			devEvent(6, "usage", map[string]any{"usage": map[string]any{"input_tokens": 12100, "output_tokens": 830, "model_calls": 3}}),
		},
		Block: true,
	},
}

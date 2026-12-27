package tasks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/store"
)

// scanEnv is a running console with a scan schedule and a fake GitHub that
// knows the last commit of each path.
type scanEnv struct {
	*env
	sc store.Schedule

	mu      sync.Mutex
	commits map[string]string // by path; a missing one never existed
	down    bool
}

func (e *scanEnv) set(fn func()) { e.mu.Lock(); defer e.mu.Unlock(); fn() }

func setupScans(t *testing.T, sc store.Schedule) *scanEnv {
	t.Helper()
	lic, _ := licensetest.Plan(t, "enterprise")
	e := &scanEnv{env: setup(t, lic, nil), commits: map[string]string{"": "c1", "api": "c1", "web": "c1"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if r.URL.Path != "/repos/divmora/demo/commits" || r.URL.Query().Get("sha") != "main" || r.Header.Get("Authorization") != "Bearer ghs_secrettoken" {
			t.Errorf("request %s", r.URL)
		}
		if c := e.commits[r.URL.Query().Get("path")]; c != "" {
			_, _ = w.Write([]byte(`[{"sha":"` + c + `"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	h, _ := e.st.CreateHost(context.Background(), store.Host{Platform: store.PlatformGitHub, Name: "GH", BaseURL: "https://github.com", APIURL: srv.URL, TokenEnv: "GH_TOKEN"})
	repo, _ := e.st.CreateRepo(context.Background(), store.Repo{HostID: h.ID, Path: "divmora/demo", DefaultBranch: "main"})
	e.r.Hosts = &hosts.Client{HTTP: srv.Client()}
	sc.Name, sc.RepoID, sc.Cron, sc.Kind = "rolling", repo.ID, "@daily", store.KindScan
	var err error
	if e.sc, err = e.st.CreateSchedule(context.Background(), sc); err != nil {
		t.Fatal(err)
	}
	e.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}
	return e
}

// run starts the schedule and waits for the scan; it returns what was
// scanned as "persona:area", or why nothing was.
func (e *scanEnv) run(t *testing.T, force bool) (string, error) {
	t.Helper()
	ctx := context.Background()
	sc, err := e.st.GetSchedule(ctx, e.sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := e.r.StartSchedule(ctx, sc, force)
	if err != nil {
		return "", err
	}
	e.wait(t, tk.ID, finished)
	for _, a := range e.scans(t) {
		if a.TaskID == tk.ID {
			return a.Persona + ":" + a.Area, nil
		}
	}
	t.Fatal("the scan isn't recorded")
	return "", nil
}

func (e *scanEnv) scans(t *testing.T) []store.AreaScan {
	t.Helper()
	l, err := e.st.ListAreaScans(context.Background(), e.sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *scanEnv) expect(t *testing.T, want string) {
	t.Helper()
	if got, err := e.run(t, false); err != nil || got != want {
		t.Fatalf("scanned %q, %v; want %q", got, err, want)
	}
}

func (e *scanEnv) expectSkip(t *testing.T) {
	t.Helper()
	if got, err := e.run(t, false); !errors.Is(err, ErrUnchanged) {
		t.Fatalf("scanned %q, %v; want nothing", got, err)
	}
}

func TestScanScheduleTakesTurns(t *testing.T) {
	e := setupScans(t, store.Schedule{Personas: []string{"sentinel", "bolt"}, Areas: []string{"api", "web"}, Prompt: "Leave generated code alone.", MaxTokens: 70000})
	e.start(t)
	for _, want := range []string{"sentinel:api", "sentinel:web", "bolt:api", "bolt:web"} {
		e.expect(t, want)
	}
	c := e.fake.CallsSeen()[1].Args
	arg := func(name string) string {
		if i := slices.Index(c, name); i >= 0 {
			return c[i+1]
		}
		return ""
	}
	if c[0] != "scan" || arg("--persona") != "sentinel" || arg("--max-tokens") != "70000" ||
		!strings.HasPrefix(arg("--task"), "Scan only web: ") || !strings.HasSuffix(arg("--task"), "\n\nLeave generated code alone.") {
		t.Errorf("args = %q", c)
	}

	// Nothing changed: nothing runs, and the areas say when that was checked.
	e.expectSkip(t)
	for _, a := range e.scans(t) {
		if a.CheckedAt == nil || a.ScannedAt == nil || !a.Covered {
			t.Errorf("unchanged area = %+v", a)
		}
	}
	// Run now scans all the same.
	if got, err := e.run(t, true); err != nil || got != "sentinel:api" {
		t.Errorf("run now: %q, %v", got, err)
	}
	// Only the area that changed is scanned again, by both personas.
	e.set(func() { e.commits["web"] = "c2" })
	e.expect(t, "sentinel:web")
	e.expect(t, "bolt:web")
	e.expectSkip(t)
	// Other instructions are a reason to look again.
	sc, _ := e.st.GetSchedule(context.Background(), e.sc.ID)
	sc.Prompt = "Look at error handling."
	_, _ = e.st.UpdateSchedule(context.Background(), sc)
	e.expect(t, "bolt:api")
}

func TestScanScheduleAddsNoDuplicates(t *testing.T) {
	ctx := context.Background()
	e := setupScans(t, store.Schedule{MaxTokens: 70000})
	// This model reports the same two problems every time.
	e.fake.Default = executortest.Script{Lines: append(scanLines(finding("v1-a", "SQL injection"), finding("v1-b", "Weak hash")), resultEvent(9, "done", false))}
	e.start(t)
	e.expect(t, ":")
	l := e.findings(t)
	if len(l) != 2 {
		t.Fatalf("findings = %+v", l)
	}
	if _, err := e.st.DismissFinding(ctx, l[0].ID, "dev", "fine here"); err != nil {
		t.Fatal(err)
	}
	e.expectSkip(t)
	if _, err := e.run(t, true); err != nil {
		t.Fatal(err)
	}
	e.set(func() { e.commits[""] = "c2" })
	e.expect(t, ":")
	if l = e.findings(t); len(l) != 2 {
		t.Errorf("%d findings after more scans, want 2", len(l))
	}
	if f, _ := e.st.GetFinding(ctx, e.dismissed(l)); f.Status != store.FindingDismissed {
		t.Errorf("the dismissed finding is %q", f.Status)
	}
}

func (e *scanEnv) dismissed(l []store.Finding) string {
	for _, f := range l {
		if f.Status == store.FindingDismissed {
			return f.ID
		}
	}
	return ""
}

func TestScanStoppedAtItsLimit(t *testing.T) {
	e := setupScans(t, store.Schedule{MaxTokens: 70000})
	e.fake.Default = executortest.Script{Lines: append(scanLines(finding("v1-a", "SQL injection")), resultEvent(9, store.TaskBudgetExceeded, false)), ExitCode: 20}
	e.start(t)
	e.expect(t, ":")
	a := e.scans(t)[0]
	if a.Status != store.TaskBudgetExceeded || a.Found != 1 || a.Covered || a.ScannedAt == nil || len(e.findings(t)) != 1 {
		t.Fatalf("stopped scan = %+v, %d findings", a, len(e.findings(t)))
	}
	// It may not have got through the area, so the next run goes on, until
	// one finds nothing more.
	e.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, store.TaskBudgetExceeded, false)}, ExitCode: 20}
	e.expect(t, ":")
	e.expectSkip(t)
}

func TestScanThatDidNotGetThrough(t *testing.T) {
	for _, c := range []struct {
		name, status string
		found        int
		full, want   bool
	}{
		{"finished", store.TaskDone, 3, true, true},
		{"at its limit of findings", store.TaskDone, maxScanFindings, true, false},
		{"at its token limit, nothing found", store.TaskBudgetExceeded, 0, true, true},
		{"at its token limit with findings", store.TaskBudgetExceeded, 1, true, false},
		{"cut short by the daily budget", store.TaskBudgetExceeded, 0, false, false},
		{"failed", store.TaskFailed, 0, true, false},
		{"cancelled", store.TaskCancelled, 0, true, false},
	} {
		if got := covered(c.status, c.found, c.full); got != c.want {
			t.Errorf("%s: covered = %v", c.name, got)
		}
	}
}

func TestScanLimitWithinTheDailyBudget(t *testing.T) {
	ctx := context.Background()
	e := setupScans(t, store.Schedule{MaxTokens: 70000})
	if err := SaveBudgets(ctx, e.st, Budgets{DailyTokens: 20000}); err != nil {
		t.Fatal(err)
	}
	e.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, store.TaskBudgetExceeded, false)}, ExitCode: 20}
	e.start(t)
	e.expect(t, ":")
	args := e.fake.CallsSeen()[0].Args
	if i := slices.Index(args, "--max-tokens"); i < 0 || args[i+1] != "20000" {
		t.Errorf("args = %q", args)
	}
	if a := e.scans(t)[0]; a.Covered {
		t.Error("a scan cut short by the daily budget counts as covering the area")
	}
}

func TestScanScheduleMissingAreaAndHostDown(t *testing.T) {
	e := setupScans(t, store.Schedule{Areas: []string{"gone", "api"}, MaxTokens: 70000})
	e.start(t)
	e.expect(t, ":api")
	if a := e.scans(t)[1]; a.Area != "gone" || !a.Missing || a.StartedAt != nil {
		t.Errorf("missing area = %+v", a)
	}
	e.expectSkip(t)
	e.set(func() { delete(e.commits, "api") })
	if _, err := e.run(t, true); !errors.Is(err, ErrNoArea) {
		t.Errorf("run now without any area: %v", err)
	}
	// When the code host can't say what changed, the scan runs.
	e.set(func() { e.down = true })
	e.expect(t, ":gone")
}

// A due scan schedule starts by itself.
func TestScanScheduleRunsWhenDue(t *testing.T) {
	ctx := context.Background()
	e := setupScans(t, store.Schedule{MaxTokens: 70000})
	e.r.Cfg.ScheduleEvery = 20 * time.Millisecond
	due := time.Now().Add(-time.Second)
	e.sc.Enabled, e.sc.NextRunAt = true, &due
	if _, err := e.st.UpdateSchedule(ctx, e.sc); err != nil {
		t.Fatal(err)
	}
	e.start(t)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if l := e.scans(t); len(l) == 1 && l[0].Covered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the scan never ran")
		}
	}
}

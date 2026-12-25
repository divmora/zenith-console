package tasks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func TestNextRun(t *testing.T) {
	from := time.Date(2026, 12, 14, 1, 30, 0, 0, time.UTC)
	for expr, want := range map[string]time.Time{
		"0 2 * * *":    time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC),
		"@daily":       time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		"30 9 * * MON": time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC), // 14 Dec 2026 is a Monday
		"@every 6h":    from.Add(6 * time.Hour),
	} {
		if got, err := NextRun(expr, from); err != nil || !got.Equal(want) {
			t.Errorf("NextRun(%q) = %v, %v, want %v", expr, got, err, want)
		}
	}
	for _, bad := range []string{"", "* * * * *", "*/30 * * * *", "@every 10m", "61 * * * *", "TZ=Asia/Kolkata 0 2 * * *", "0 2 * *"} {
		if _, err := NextRun(bad, from); err == nil {
			t.Errorf("NextRun(%q) accepted", bad)
		}
	}
}

func TestSchedulesRun(t *testing.T) {
	ctx := context.Background()
	lic, _ := licensetest.Plan(t, "enterprise")
	e := setup(t, lic, nil)
	now := time.Date(2026, 12, 14, 2, 0, 30, 0, time.UTC)
	e.r.Now = func() time.Time { return now }
	e.r.Cfg.ScheduleEvery = 20 * time.Millisecond
	started := make(chan struct{})
	e.fake.Default = executortest.Script{Block: true, Started: started}
	due := now.Add(-30 * time.Second)
	sc, _ := e.st.CreateSchedule(ctx, store.Schedule{Name: "nightly", RepoID: e.repo.ID, Cron: "0 2 * * *", Persona: "sentinel", Enabled: true, NextRunAt: &due, CreatedBy: "boss"})
	e.start(t)
	<-started
	got, _ := e.st.GetSchedule(ctx, sc.ID)
	if got.LastTaskID == "" || got.NextRunAt == nil || !got.NextRunAt.Equal(time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("schedule after its run = %+v", got)
	}
	tk, _ := e.st.GetTask(ctx, got.LastTaskID)
	if tk.Source != store.SourceSchedule || tk.CreatedBy != "schedule:nightly" || tk.Persona != "sentinel" || tk.RepoPath != "divmora/demo" {
		t.Errorf("scheduled task = %+v", tk)
	}
	// The next due run is skipped while that task still runs; Run now forces it.
	if _, err := e.r.StartSchedule(ctx, got, false); !errors.Is(err, ErrStillRunning) {
		t.Errorf("run while the previous one runs: %v", err)
	}
	if forced, err := e.r.StartSchedule(ctx, got, true); err != nil || forced.ID == "" {
		t.Errorf("run now: %+v, %v", forced, err)
	}
}

func TestSchedulesNeedTheFeature(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil, nil)
	due := time.Now().Add(-time.Minute)
	sc, _ := e.st.CreateSchedule(ctx, store.Schedule{Name: "n", RepoID: e.repo.ID, Cron: "@daily", Enabled: true, NextRunAt: &due})
	e.r.init()
	e.r.runSchedules(ctx)
	if got, _ := e.st.GetSchedule(ctx, sc.ID); got.LastRunAt != nil {
		t.Error("a schedule ran on the free core")
	}
}

// kubeNamed makes the fake executor look like the Kubernetes one.
type kubeNamed struct{ *executortest.Fake }

func (kubeNamed) Name() string { return "kubernetes" }

func TestKubernetesNeedsTheFeature(t *testing.T) {
	e := setup(t, nil, nil)
	e.r.Exec = kubeNamed{e.fake}
	tk := e.task(t, nil)
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskError || !strings.Contains(got.Error, `"kubernetes" feature`) || len(e.fake.JobsSeen()) != 0 {
		t.Errorf("free core on Kubernetes: %s %q, %d sandboxes", got.Status, got.Error, len(e.fake.JobsSeen()))
	}
	lic, _ := licensetest.Plan(t, "enterprise")
	e2 := setup(t, lic, nil)
	e2.r.Exec = kubeNamed{e2.fake}
	e2.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}
	tk2 := e2.task(t, nil)
	e2.start(t)
	if got := e2.wait(t, tk2.ID, finished); got.Status != store.TaskDone {
		t.Errorf("licensed Kubernetes: %s %q", got.Status, got.Error)
	}
}

func TestEgressAllowlistNeedsTheFeature(t *testing.T) {
	e := setup(t, nil, nil)
	e.r.Cfg.EgressLimited = true
	tk := e.task(t, nil)
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskError || !strings.Contains(got.Error, `"egress" feature`) || len(e.fake.JobsSeen()) != 0 {
		t.Errorf("allowlist on the free core: %s %q, %d sandboxes", got.Status, got.Error, len(e.fake.JobsSeen()))
	}
	lic, _ := licensetest.Plan(t, "enterprise")
	e2 := setup(t, lic, nil)
	e2.r.Cfg.EgressLimited = true
	e2.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}
	tk2 := e2.task(t, nil)
	e2.start(t)
	if got := e2.wait(t, tk2.ID, finished); got.Status != store.TaskDone {
		t.Errorf("licensed allowlist: %s %q", got.Status, got.Error)
	}
}

package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/metrics"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
	"github.com/divmora/zenith-console/internal/version"
)

// Metrics are the console's Prometheus metrics. Counters are per replica
// (Prometheus adds replicas up); gauges read the database. Labels never
// carry repository names or people: they would leak what is worked on and
// grow without bound.
type Metrics struct {
	reg       metrics.Registry
	tasks     *metrics.Counter
	duration  *metrics.Histogram
	tokens    *metrics.Counter
	cost      *metrics.Counter
	publishes *metrics.Counter
	schedules *metrics.Counter
	webhooks  *metrics.Counter
}

// taskBuckets cover a quick failure to a long task.
var taskBuckets = []float64{10, 30, 60, 120, 300, 600, 1200, 1800, 3600}

// NewMetrics builds the metrics; st and lic back the gauges.
func NewMetrics(st store.Store, lic *license.Manager) *Metrics {
	m := &Metrics{}
	started := time.Now()
	m.reg.Gauge("zenith_console_build_info", "The console version; always 1.", func() []metrics.Sample {
		return []metrics.Sample{{Labels: metrics.Labels{"version": version.Version}, Value: 1}}
	})
	m.reg.Gauge("zenith_console_start_time_seconds", "When this replica started (Unix time).", func() []metrics.Sample {
		return []metrics.Sample{{Value: float64(started.Unix())}}
	})
	m.reg.Gauge("zenith_console_tasks", "Tasks by status, from the database (all replicas).", func() []metrics.Sample {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		counts, err := st.CountTasks(ctx)
		if err != nil {
			return nil
		}
		var out []metrics.Sample
		for _, s := range []string{store.TaskQueued, store.TaskRunning, store.TaskAwaitingApproval} {
			out = append(out, metrics.Sample{Labels: metrics.Labels{"status": s}, Value: float64(counts[s])})
		}
		return out
	})
	m.tasks = m.reg.Counter("zenith_console_task_runs_total", "Finished task runs by status (done, failed, budget_exceeded, awaiting_approval, usage_error, cancelled, error).")
	m.duration = m.reg.Histogram("zenith_console_task_run_duration_seconds", "How long task runs took, by status.", taskBuckets)
	m.tokens = m.reg.Counter("zenith_console_model_tokens_total", "Model tokens of finished tasks (zenith's count, whole task), by direction (input, output).")
	m.cost = m.reg.Counter("zenith_console_model_cost_usd_total", "Model cost of finished tasks at the profiles' prices, in USD.")
	m.publishes = m.reg.Counter("zenith_console_publishes_total", "Pull requests opened, by outcome (opened, failed).")
	m.schedules = m.reg.Counter("zenith_console_schedule_runs_total", "Schedule runs by outcome (started, skipped).")
	m.webhooks = m.reg.Counter("zenith_console_webhooks_total", "Webhook deliveries by platform and outcome (task, ignored, duplicate, rejected).")
	m.reg.Gauge("zenith_console_license_state", "The Divmora licence state: 1 for the current one (none, active, grace, expired, invalid).", func() []metrics.Sample {
		return []metrics.Sample{{Labels: metrics.Labels{"state": string(lic.Status().State)}, Value: 1}}
	})
	m.reg.Gauge("zenith_console_license_expiry_timestamp_seconds", "When the licence expires (Unix time); absent without one.", func() []metrics.Sample {
		st := lic.Status()
		if st.Expires.IsZero() || st.State == license.None {
			return nil
		}
		return []metrics.Sample{{Value: float64(st.Expires.Unix())}}
	})
	return m
}

var _ tasks.Observer = (*Metrics)(nil)

// TaskFinished counts a finished run.
func (m *Metrics) TaskFinished(status string, ran time.Duration, u *store.TaskUsage) {
	m.tasks.Inc(metrics.Labels{"status": status})
	if ran > 0 {
		m.duration.Observe(metrics.Labels{"status": status}, ran.Seconds())
	}
	if u != nil {
		m.tokens.Add(metrics.Labels{"direction": "input"}, float64(u.InputTokens))
		m.tokens.Add(metrics.Labels{"direction": "output"}, float64(u.OutputTokens))
		m.cost.Add(nil, u.CostUSD)
	}
}

// Published counts a publish.
func (m *Metrics) Published(ok bool) {
	outcome := "opened"
	if !ok {
		outcome = "failed"
	}
	m.publishes.Inc(metrics.Labels{"outcome": outcome})
}

// ScheduleRun counts a schedule run.
func (m *Metrics) ScheduleRun(started bool) {
	outcome := "started"
	if !started {
		outcome = "skipped"
	}
	m.schedules.Inc(metrics.Labels{"outcome": outcome})
}

func (m *Metrics) webhook(platform, outcome string) {
	if m != nil {
		m.webhooks.Inc(metrics.Labels{"platform": platform, "outcome": outcome})
	}
}

// serveMetrics is /metrics: the metrics feature and the bearer token in
// ZENITH_CONSOLE_METRICS_TOKEN; 404 while no token is set.
func (s *Server) serveMetrics(w http.ResponseWriter, r *http.Request) {
	if s.Metrics == nil || s.MetricsToken == "" {
		http.NotFound(w, r)
		return
	}
	got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.MetricsToken)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
		http.Error(w, "a bearer token is required", http.StatusUnauthorized)
		return
	}
	if err := s.License.Require(license.Metrics); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	s.Metrics.reg.Write(w)
}

// dailyMetrics is the metrics page's data: per UTC day over ?days.
func (s *Server) dailyMetrics(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	if err := s.License.Require(license.Metrics); err != nil {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": err.Error(), "feature": string(license.Metrics)})
		return
	}
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := atoiRange(v, 1, 366)
		if err != nil {
			badRequest(w, "days must be 1 to 366")
			return
		}
		days = n
	}
	since := tasks.Today(time.Now()).AddDate(0, 0, -(days - 1))
	stats, err := s.Store.DailyStats(r.Context(), since)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"since": since, "days": days, "stats": stats})
}

func (s *Server) registerMetrics(mux *http.ServeMux) {
	mux.HandleFunc("GET /metrics", s.serveMetrics)
	mux.HandleFunc("GET /api/v1/metrics", s.Auth.Require(auth.RoleMember, s.dailyMetrics))
}

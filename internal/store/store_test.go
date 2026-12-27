package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// stores returns the implementations under test: always the in-memory
// store, plus PostgreSQL when ZENITH_CONSOLE_TEST_DATABASE_URL is set (see
// `make test-db`).
func stores(t *testing.T) map[string]func(t *testing.T) (Store, func(time.Time)) {
	out := map[string]func(t *testing.T) (Store, func(time.Time)){
		"memory": func(t *testing.T) (Store, func(time.Time)) {
			m := NewMemory()
			return m, func(ts time.Time) { m.SetClock(func() time.Time { return ts }) }
		},
	}
	if url := os.Getenv("ZENITH_CONSOLE_TEST_DATABASE_URL"); url != "" {
		out["postgres"] = func(t *testing.T) (Store, func(time.Time)) {
			ctx := context.Background()
			p, err := OpenPostgres(ctx, url)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.pool.Exec(ctx, `TRUNCATE notifications, notification_channels, notification_subscribers, api_tokens, review_comments, pull_requests, findings, sessions, audit_log, settings, task_events, tasks, repos, hosts, webhook_deliveries, model_profiles, schedules, schedule_scans`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			return p, func(ts time.Time) { p.now = func() time.Time { return ts } }
		}
	}
	return out
}

func TestStoreContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
			setClock(base)

			// Sessions
			h1, h2 := []byte("hash-one-32-bytes-long-..........."), []byte("hash-two-32-bytes-long-...........")
			if err := s.CreateSession(ctx, h1, Session{Subject: "sub1", Email: "a@example.com", Name: "A", Groups: []string{"eng"},
				Verified: true, CSRF: "c1", Expires: base.Add(time.Hour), IP: "10.0.0.1", UserAgent: "test"}); err != nil {
				t.Fatal(err)
			}
			if err := s.CreateSession(ctx, h2, Session{Email: "b@example.com", CSRF: "c2", Expires: base.Add(time.Minute)}); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetSession(ctx, h1)
			if err != nil {
				t.Fatal(err)
			}
			if got.Email != "a@example.com" || got.Subject != "sub1" || len(got.Groups) != 1 || !got.Verified || got.CSRF != "c1" ||
				!got.Created.Equal(base) || !got.Expires.Equal(base.Add(time.Hour)) || got.IP != "10.0.0.1" {
				t.Errorf("GetSession = %+v", got)
			}
			if _, err := s.GetSession(ctx, []byte("nope")); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown session: %v", err)
			}

			setClock(base.Add(2 * time.Minute))
			if err := s.TouchSession(ctx, h1, "10.0.0.2"); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetSession(ctx, h1); got.IP != "10.0.0.2" || !got.LastSeen.Equal(base.Add(2*time.Minute)) {
				t.Errorf("after touch: %+v", got)
			}
			if _, err := s.GetSession(ctx, h2); !errors.Is(err, ErrNotFound) {
				t.Errorf("an expired session must not be returned: %v", err)
			}
			if n, err := s.DeleteExpiredSessions(ctx); err != nil || n != 1 {
				t.Errorf("DeleteExpiredSessions = %d, %v", n, err)
			}
			if err := s.DeleteSession(ctx, h1); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetSession(ctx, h1); !errors.Is(err, ErrNotFound) {
				t.Errorf("deleted session: %v", err)
			}

			// Audit
			for i, action := range []string{"login", "license.install", "logout"} {
				setClock(base.Add(time.Duration(i) * time.Minute))
				if err := s.Audit(ctx, "a@example.com", action, "console", map[string]any{"n": i}); err != nil {
					t.Fatal(err)
				}
			}
			entries, err := s.ListAudit(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 2 || entries[0].Action != "logout" || entries[1].Action != "license.install" || entries[0].Details["n"] != float64(2) && entries[0].Details["n"] != 2 {
				t.Errorf("ListAudit = %+v", entries)
			}

			// Settings
			if _, err := s.GetSetting(ctx, SettingLicenseKey); !errors.Is(err, ErrNotFound) {
				t.Errorf("unset setting: %v", err)
			}
			for _, v := range []string{"one", "two"} {
				if err := s.SetSetting(ctx, SettingLicenseKey, v); err != nil {
					t.Fatal(err)
				}
			}
			if v, err := s.GetSetting(ctx, SettingLicenseKey); err != nil || v != "two" {
				t.Errorf("GetSetting = %q, %v", v, err)
			}
			if err := s.DeleteSetting(ctx, SettingLicenseKey); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetSetting(ctx, SettingLicenseKey); !errors.Is(err, ErrNotFound) {
				t.Errorf("deleted setting: %v", err)
			}
			if err := s.Ping(ctx); err != nil {
				t.Error(err)
			}
		})
	}
}

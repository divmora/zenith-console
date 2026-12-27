// Package server assembles the console's HTTP application: health checks,
// sign-in, the /api/v1 API and the web UI.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/hosts"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/notify"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
	"github.com/divmora/zenith-console/internal/version"
)

// The web UI is built from web/ (make web) into ui/ and embedded; only
// ui/.keep is committed, so go:embed compiles before the first build.
//
//go:embed all:ui
var uiFiles embed.FS

// uiMissing is served when the binary was built without the web UI.
var uiMissing = []byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Zenith Console</title></head>
<body><h1>The web UI isn't in this build</h1><p>This binary was built without the console's web app. Run <code>make web</code>
and build again, or use a release binary or image. The API works without it.</p></body></html>`)

// Server is the console's HTTP application.
type Server struct {
	Store   store.Store
	Auth    *auth.Auth
	License *license.Manager
	Log     *slog.Logger
	// LicenseFromEnv: the key comes from the environment, so it can't be
	// changed from the UI.
	LicenseFromEnv bool
	// Tasks is the task runner (woken when a task is created; its hub
	// wakes event streams). Nil in tests that don't run tasks.
	Tasks *tasks.Runner
	// Getenv reads the console's environment (to check host tokens).
	Getenv func(string) string
	// PublicURL is where people open the console (webhook URLs shown to admins).
	PublicURL string
	// TriggerLabel starts a task when added to an issue ("zenith" when empty).
	TriggerLabel string
	// ReviewWait is how long a task for review comments waits for more of
	// them (DefaultReviewWait when 0).
	ReviewWait time.Duration
	// Hosts calls code host APIs (hosts.New() when nil).
	Hosts *hosts.Client
	// Models holds the model profiles (built over Store when nil).
	Models *models.Service
	// Metrics are served at /metrics with MetricsToken (nil or "" = off).
	Metrics      *Metrics
	MetricsToken string
	// Notifier sends notifications (nil in tests that send none).
	Notifier *notify.Notifier
}

// Handler returns the HTTP handler for all routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"version": version.Version})
	})
	s.Auth.Register(mux)
	mux.HandleFunc("GET /api/v1/me", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.me))
	mux.HandleFunc("GET /api/v1/license", s.Auth.Require(auth.RoleMember, s.licenseStatus))
	mux.HandleFunc("PUT /api/v1/license", s.Auth.Require(auth.RoleAdmin, s.putLicense))
	mux.HandleFunc("GET /api/v1/audit", s.Auth.Require(auth.RoleAdmin, s.audit))
	s.registerTokens(mux)
	s.registerNotifications(mux)
	s.registerTasks(mux)
	s.registerEnvironment(mux)
	s.registerFindings(mux)
	mux.HandleFunc("POST /webhooks/{id}", s.webhook)
	s.registerModels(mux)
	s.registerSchedules(mux)
	s.registerMetrics(mux)
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such API"})
	})
	mux.HandleFunc("GET /", s.ui)
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.Store.Ping(ctx); err != nil {
		s.Log.Warn("not ready", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

type meView struct {
	Email   string `json:"email"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	CSRF    string `json:"csrf"`
	Version string `json:"version"`
	License struct {
		State license.State `json:"state"`
		Plan  string        `json:"plan,omitempty"`
	} `json:"license"`
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, sess *store.Session) {
	v := meView{Email: sess.Email, Name: sess.Name, Role: sess.Role, CSRF: sess.CSRF, Version: version.Version}
	st := s.License.Status()
	v.License.State, v.License.Plan = st.State, st.Plan
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) licenseStatus(w http.ResponseWriter, _ *http.Request, _ *store.Session) {
	writeJSON(w, http.StatusOK, s.License.Status())
}

// putLicense installs a key pasted in the UI ({"key": "DIV1..."}) and keeps
// it in the database; an empty key removes it.
func (s *Server) putLicense(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if s.LicenseFromEnv {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the licence key is set by ZENITH_CONSOLE_LICENSE_KEY or _FILE; change it there"})
		return
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must be JSON: {\"key\": \"...\"}"})
		return
	}
	key := strings.TrimSpace(body.Key)
	ctx := r.Context()
	if key == "" {
		if err := s.Store.DeleteSetting(ctx, store.SettingLicenseKey); err != nil {
			s.serverError(w, err)
			return
		}
		_ = s.License.Install("", "")
		_ = s.Store.Audit(ctx, sess.Email, "license.remove", "console", nil)
		writeJSON(w, http.StatusOK, s.License.Status())
		return
	}
	if err := s.License.Verify(key); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "licence key rejected: " + err.Error()})
		return
	}
	if err := s.Store.SetSetting(ctx, store.SettingLicenseKey, key); err != nil {
		s.serverError(w, err)
		return
	}
	if err := s.License.Install(key, "settings"); err != nil {
		s.serverError(w, err)
		return
	}
	st := s.License.Status()
	_ = s.Store.Audit(ctx, sess.Email, "license.install", "console", map[string]any{"id": st.ID, "plan": st.Plan, "expires_at": st.Expires})
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	if err := s.License.Require(license.Audit); err != nil {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": err.Error(), "feature": string(license.Audit)})
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be 1 to 1000"})
			return
		}
		limit = n
	}
	entries, err := s.Store.ListAudit(r.Context(), limit)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

// ui serves the embedded web UI. Paths that aren't files get index.html,
// so the UI's own routes work on reload.
func (s *Server) ui(w http.ResponseWriter, r *http.Request) {
	sub, _ := fs.Sub(uiFiles, "ui")
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || strings.HasPrefix(name, ".") {
		name = "index.html"
	}
	if st, err := fs.Stat(sub, name); err != nil || st.IsDir() {
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
		if _, err := fs.Stat(sub, name); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(uiMissing)
			return
		}
	} else if strings.HasPrefix(name, "assets/index-") {
		// Vite names bundles by content hash: they never change.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, sub, name)
}

func (s *Server) serverError(w http.ResponseWriter, err error) {
	s.Log.Error("request failed", "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// LoadLicense installs the licence key from the environment, or else the
// one stored from the UI. A bad key is logged and the free core runs.
func LoadLicense(ctx context.Context, lic *license.Manager, envKey string, st store.Store, log *slog.Logger) {
	key, source := envKey, "env"
	if key == "" {
		v, err := st.GetSetting(ctx, store.SettingLicenseKey)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Warn("could not read the stored licence key", "error", err)
		}
		key, source = v, "settings"
	}
	if key == "" {
		return
	}
	if err := lic.Install(key, source); err != nil {
		lic.Fail(source, err)
		log.Warn("licence key rejected; running the free core", "source", source, "error", err)
	}
}

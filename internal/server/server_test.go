package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/auth/authtest"
	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	srv    *Server
	app    *httptest.Server
	idp    *authtest.IdP
	st     *store.Memory
	key    *licensetest.Key
	client *http.Client
	csrf   string
}

func setup(t *testing.T) *env {
	t.Helper()
	idp := authtest.New(t)
	app := httptest.NewServer(nil)
	t.Cleanup(app.Close)
	key := licensetest.NewKey(t)
	lic := key.Manager(t)
	st := store.NewMemory()
	cfg := &config.Config{PublicURL: app.URL, Secret: []byte(strings.Repeat("k", 32)), SessionTTL: time.Hour, OIDC: config.OIDC{
		Issuer: idp.URL(), ClientID: "zc", GroupsClaim: "groups", RequireEmailVerified: true,
		AdminEmails: []string{"boss@example.com"}, MemberEmails: []string{"dev@example.com"},
	}}
	a, err := auth.New(context.Background(), cfg, st, lic, quiet)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{Store: st, Auth: a, License: lic, Log: quiet}
	app.Config.Handler = srv.Handler()
	jar, _ := cookiejar.New(nil)
	return &env{srv: srv, app: app, idp: idp, st: st, key: key, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (e *env) signIn(t *testing.T, email string) {
	t.Helper()
	e.idp.As(map[string]any{"sub": "s-" + email, "email": email, "email_verified": true, "name": "Test"})
	resp, err := e.client.Get(e.app.URL + "/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var me meView
	if code := e.do(t, "GET", "/api/v1/me", nil, &me); code != 200 {
		t.Fatalf("/api/v1/me after sign-in: %d", code)
	}
	e.csrf = me.CSRF
}

func (e *env) do(t *testing.T, method, path string, body any, out any) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.app.URL+path, r)
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func TestHealthAndVersion(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/healthz", "/readyz", "/api/v1/version"} {
		if code := e.do(t, "GET", p, nil, nil); code != 200 {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestAPINeedsSignIn(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/api/v1/me", "/api/v1/license", "/api/v1/audit"} {
		if code := e.do(t, "GET", p, nil, nil); code != http.StatusUnauthorized {
			t.Errorf("%s without sign-in: %d", p, code)
		}
	}
	if code := e.do(t, "GET", "/api/v1/nope", nil, nil); code != http.StatusNotFound {
		t.Errorf("unknown API: %d", code)
	}
}

func TestMe(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	var me meView
	e.do(t, "GET", "/api/v1/me", nil, &me)
	if me.Email != "boss@example.com" || me.Role != auth.RoleAdmin || me.License.State != license.None || me.Version == "" {
		t.Errorf("me = %+v", me)
	}
}

func TestLicenseFromUI(t *testing.T) {
	e := setup(t)
	e.signIn(t, "boss@example.com")
	var st license.Status
	if code := e.do(t, "PUT", "/api/v1/license", map[string]string{"key": "DIV1.garbage"}, nil); code != http.StatusBadRequest {
		t.Errorf("bad key: %d", code)
	}
	if code := e.do(t, "PUT", "/api/v1/license", map[string]string{"key": e.key.Issue(t, "enterprise", time.Hour)}, &st); code != 200 {
		t.Fatalf("install: %d", code)
	}
	if st.State != license.Active || st.Source != "settings" || len(st.Features) != len(license.All) {
		t.Errorf("after install: %+v", st)
	}
	stored, err := e.st.GetSetting(context.Background(), store.SettingLicenseKey)
	if err != nil || stored == "" {
		t.Errorf("key not stored: %v", err)
	}

	// Stored keys are loaded on the next start.
	fresh := e.key.Manager(t)
	LoadLicense(context.Background(), fresh, "", e.st, quiet)
	if fresh.Status().State != license.Active {
		t.Errorf("stored key not loaded: %+v", fresh.Status())
	}

	var entries []store.AuditEntry
	if code := e.do(t, "GET", "/api/v1/audit?limit=5", nil, &entries); code != 200 || len(entries) == 0 || entries[0].Action != "license.install" {
		t.Errorf("audit = %d %+v", code, entries)
	}

	if code := e.do(t, "PUT", "/api/v1/license", map[string]string{"key": ""}, &st); code != 200 || st.State != license.None {
		t.Errorf("remove: %d %+v", code, st)
	}
	if _, err := e.st.GetSetting(context.Background(), store.SettingLicenseKey); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("key still stored: %v", err)
	}
	if code := e.do(t, "GET", "/api/v1/audit", nil, nil); code != http.StatusPaymentRequired {
		t.Errorf("audit without a licence: %d", code)
	}
}

func TestLicenseFromEnvIsFixed(t *testing.T) {
	e := setup(t)
	e.srv.LicenseFromEnv = true
	e.signIn(t, "boss@example.com")
	if code := e.do(t, "PUT", "/api/v1/license", map[string]string{"key": ""}, nil); code != http.StatusConflict {
		t.Errorf("PUT with an env key: %d", code)
	}
}

func TestMemberCannotChangeLicense(t *testing.T) {
	e := setup(t)
	e.signIn(t, "dev@example.com")
	if code := e.do(t, "GET", "/api/v1/license", nil, nil); code != 200 {
		t.Errorf("member reads licence: %d", code)
	}
	if code := e.do(t, "PUT", "/api/v1/license", map[string]string{"key": ""}, nil); code != http.StatusForbidden {
		t.Errorf("member changes licence: %d", code)
	}
}

func TestBadEnvKeyRunsFreeCore(t *testing.T) {
	e := setup(t)
	lic := e.key.Manager(t)
	LoadLicense(context.Background(), lic, "DIV1.bad", e.st, quiet)
	if st := lic.Status(); st.State != license.Invalid || st.Source != "env" {
		t.Errorf("status = %+v", st)
	}
}

func TestUI(t *testing.T) {
	e := setup(t)
	built := true
	if _, err := fs.Stat(uiFiles, "ui/index.html"); err != nil {
		built = false
		t.Log("web UI not built (make web): checking the fallback page")
	}
	for _, p := range []string{"/", "/tasks/123", "/repos"} {
		resp, err := e.client.Get(e.app.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		want := []byte(`id="root"`)
		if !built {
			want = []byte("isn't in this build")
		}
		if resp.StatusCode != 200 || !bytes.Contains(b, want) {
			t.Errorf("%s: %d %q", p, resp.StatusCode, b[:min(len(b), 200)])
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s CSP = %q", p, csp)
		}
	}
	for _, p := range []string{"/assets/missing.js", "/.keep"} {
		resp, err := e.client.Get(e.app.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if p == "/assets/missing.js" && resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	if built {
		resp, err := e.client.Get(e.app.URL + "/assets/theme.js")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") {
			t.Errorf("/assets/theme.js: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}

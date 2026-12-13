package auth

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/auth/authtest"
	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/ee/license/licensetest"
	"github.com/divmora/zenith-console/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	a      *Auth
	idp    *authtest.IdP
	app    *httptest.Server
	st     *store.Memory
	client *http.Client
}

func setup(t *testing.T, o config.OIDC, lic *license.Manager) *env {
	t.Helper()
	idp := authtest.New(t)
	app := httptest.NewServer(nil)
	t.Cleanup(app.Close)
	o.Issuer, o.ClientID, o.ClientSecret = idp.URL(), "zc", "secret"
	if o.GroupsClaim == "" {
		o.GroupsClaim = "groups"
	}
	o.RequireEmailVerified = true
	st := store.NewMemory()
	a, err := New(context.Background(), &config.Config{PublicURL: app.URL, Secret: []byte(strings.Repeat("k", 32)), SessionTTL: time.Hour, OIDC: o}, st, lic, quiet)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Register(mux)
	for _, role := range []string{RoleMember, RoleApprover, RoleAdmin} {
		mux.HandleFunc("/api/"+role, a.Require(role, func(w http.ResponseWriter, r *http.Request, s *store.Session) {
			writeJSON(w, http.StatusOK, map[string]string{"email": s.Email, "role": s.Role, "csrf": s.CSRF})
		}))
	}
	app.Config.Handler = mux
	jar, _ := cookiejar.New(nil)
	return &env{a: a, idp: idp, app: app, st: st, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (e *env) login(t *testing.T, claims map[string]any) *http.Response {
	t.Helper()
	e.idp.As(claims)
	resp, err := e.client.Get(e.app.URL + "/auth/login?next=/tasks")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

func (e *env) get(t *testing.T, path string) (int, map[string]string) {
	t.Helper()
	resp, err := e.client.Get(e.app.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func user(email string, extra ...any) map[string]any {
	c := map[string]any{"sub": "sub-" + email, "email": email, "email_verified": true, "name": "Test"}
	for i := 0; i+1 < len(extra); i += 2 {
		c[extra[i].(string)] = extra[i+1]
	}
	return c
}

func TestAdminSignsIn(t *testing.T) {
	e := setup(t, config.OIDC{AdminEmails: []string{"Boss@Example.com"}}, nil)
	resp := e.login(t, user("boss@example.com"))
	if resp.StatusCode != http.StatusNotFound || resp.Request.URL.Path != "/tasks" {
		// /tasks isn't registered here: landing on it (404) means the
		// redirect after sign-in went to next.
		t.Fatalf("after sign-in: %d %s", resp.StatusCode, resp.Request.URL)
	}
	code, me := e.get(t, "/api/admin")
	if code != 200 || me["role"] != RoleAdmin || me["email"] != "boss@example.com" || me["csrf"] == "" {
		t.Errorf("/api/admin = %d %v", code, me)
	}
	entries, _ := e.st.ListAudit(context.Background(), 10)
	if len(entries) != 1 || entries[0].Action != "login" {
		t.Errorf("audit = %+v", entries)
	}
}

func TestMemberRole(t *testing.T) {
	e := setup(t, config.OIDC{AdminEmails: []string{"boss@example.com"}, MemberEmails: []string{"dev@example.com"}}, nil)
	e.login(t, user("dev@example.com"))
	if code, me := e.get(t, "/api/member"); code != 200 || me["role"] != RoleMember {
		t.Errorf("/api/member = %d %v", code, me)
	}
	if code, _ := e.get(t, "/api/admin"); code != http.StatusForbidden {
		t.Errorf("a member reached /api/admin: %d", code)
	}
}

func TestDenied(t *testing.T) {
	o := config.OIDC{AdminEmails: []string{"boss@example.com"}, MemberDomains: []string{"example.com"}, AdminGroups: []string{"ops"}}
	tests := map[string]struct {
		claims map[string]any
		why    string
	}{
		"stranger":     {user("x@other.com"), "admin_emails"},
		"unverified":   {user("boss@example.com", "email_verified", false), "not verified"},
		"no claim":     {map[string]any{"sub": "s", "email": "boss@example.com"}, "email_verified"},
		"domain, free": {user("dev@example.com"), "sso_rules"},
		"group, free":  {user("x@other.com", "groups", []any{"ops"}), "sso_rules"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := setup(t, o, nil)
			if resp := e.login(t, tt.claims); resp.StatusCode != http.StatusForbidden {
				t.Fatalf("sign-in: %d", resp.StatusCode)
			}
			if code, _ := e.get(t, "/api/member"); code != http.StatusUnauthorized {
				t.Errorf("denied user has a session: %d", code)
			}
			entries, _ := e.st.ListAudit(context.Background(), 1)
			if len(entries) != 1 || entries[0].Action != "login.denied" || !strings.Contains(entries[0].Details["reason"].(string), tt.why) {
				t.Errorf("audit = %+v", entries)
			}
		})
	}
}

func TestPaidRules(t *testing.T) {
	lic, _ := licensetest.Plan(t, "enterprise")
	o := config.OIDC{AdminEmails: []string{"boss@example.com"}, ApproverEmails: []string{"lead@example.com"},
		AdminGroups: []string{"ops"}, MemberDomains: []string{"example.com"}}
	tests := map[string]struct {
		claims map[string]any
		role   string
	}{
		"approver": {user("lead@example.com"), RoleApprover},
		"group":    {user("x@other.com", "groups", []any{"eng", "ops"}), RoleAdmin},
		"domain":   {user("dev@example.com"), RoleMember},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := setup(t, o, lic)
			e.login(t, tt.claims)
			if code, me := e.get(t, "/api/member"); code != 200 || me["role"] != tt.role {
				t.Errorf("role = %d %v, want %s", code, me, tt.role)
			}
		})
	}
}

func TestSessionEndsWhenLicenceGoes(t *testing.T) {
	lic, _ := licensetest.Plan(t, "enterprise")
	e := setup(t, config.OIDC{AdminEmails: []string{"boss@example.com"}, MemberDomains: []string{"example.com"}}, lic)
	e.login(t, user("dev@example.com"))
	if code, _ := e.get(t, "/api/member"); code != 200 {
		t.Fatalf("signed in: %d", code)
	}
	if err := lic.Install("", ""); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.get(t, "/api/member"); code != http.StatusUnauthorized {
		t.Errorf("session kept after the licence was removed: %d", code)
	}
}

func TestNonceAndStateChecked(t *testing.T) {
	e := setup(t, config.OIDC{AdminEmails: []string{"boss@example.com"}}, nil)
	e.idp.TamperNonce = true
	if resp := e.login(t, user("boss@example.com")); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("tampered nonce: %d", resp.StatusCode)
	}
	resp, err := e.client.Get(e.app.URL + "/auth/callback?code=x&state=y")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("callback without a flow cookie: %d", resp.StatusCode)
	}
}

func TestCSRFAndLogout(t *testing.T) {
	e := setup(t, config.OIDC{AdminEmails: []string{"boss@example.com"}}, nil)
	e.login(t, user("boss@example.com"))
	_, me := e.get(t, "/api/admin")

	post := func(path, csrf, origin string) int {
		req, _ := http.NewRequest(http.MethodPost, e.app.URL+path, nil)
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("/api/admin", "", ""); code != http.StatusForbidden {
		t.Errorf("POST without CSRF: %d", code)
	}
	if code := post("/api/admin", me["csrf"], "https://evil.example.com"); code != http.StatusForbidden {
		t.Errorf("POST from another origin: %d", code)
	}
	if code := post("/api/admin", me["csrf"], e.app.URL); code != 200 {
		t.Errorf("POST with CSRF: %d", code)
	}
	if code := post("/auth/logout", me["csrf"], ""); code != 200 {
		t.Errorf("logout: %d", code)
	}
	if code, _ := e.get(t, "/api/member"); code != http.StatusUnauthorized {
		t.Errorf("still signed in after logout: %d", code)
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"/tasks?id=1":         "/tasks?id=1",
		"":                    "/",
		"https://evil.com/":   "/",
		"//evil.com/":         "/",
		"/\\evil.com":         "/",
		"/auth/logout":        "/",
		"tasks":               "/",
		"/ok\r\nSet-Cookie:x": "/",
	} {
		if got := SafeNext(in); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAtLeast(t *testing.T) {
	if !AtLeast(RoleAdmin, RoleMember) || AtLeast(RoleMember, RoleApprover) || AtLeast("", RoleMember) || AtLeast(RoleAdmin, "nope") {
		t.Error("AtLeast")
	}
}

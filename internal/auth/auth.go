// Package auth signs people in with OIDC and gives each request a session
// and a role.
//
// Roles, highest first: admin (settings, licence, everything), approver
// (approves other people's plans and publishes; from C2) and member
// (creates tasks and approves their own). Without a licence, admin_emails
// are admins and member_emails members; nobody else signs in. Approver
// lists, group rules and member domains need the sso_rules feature.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/store"
)

// Roles.
const (
	RoleAdmin    = "admin"
	RoleApprover = "approver"
	RoleMember   = "member"
)

var rank = map[string]int{RoleMember: 1, RoleApprover: 2, RoleAdmin: 3}

// AtLeast reports whether role is want or higher.
func AtLeast(role, want string) bool { return rank[role] >= rank[want] && rank[want] > 0 }

const (
	sessionCookie = "zc_session"
	flowCookie    = "zc_oidc"
	callbackPath  = "/auth/callback"
)

// Auth is the sign-in flow and session check.
type Auth struct {
	cfg      config.OIDC
	ttl      time.Duration
	store    store.Store
	lic      *license.Manager
	log      *slog.Logger
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	secret   []byte
	secure   bool
	origin   string
	now      func() time.Time
}

// New discovers the OIDC provider and returns the sign-in flow. lic may be
// nil (the free core).
func New(ctx context.Context, cfg *config.Config, st store.Store, lic *license.Manager, log *slog.Logger) (*Auth, error) {
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("auth: public URL %q is not a URL", cfg.PublicURL)
	}
	if len(cfg.Secret) < 32 {
		return nil, errors.New("auth: secret must be at least 32 bytes")
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(dctx, cfg.OIDC.Issuer)
	if err != nil {
		return nil, fmt.Errorf("auth: OIDC discovery for %s: %w", cfg.OIDC.Issuer, err)
	}
	scopes := slices.Clone(cfg.OIDC.Scopes)
	if !slices.Contains(scopes, oidc.ScopeOpenID) {
		scopes = append([]string{oidc.ScopeOpenID}, scopes...)
	}
	return &Auth{
		cfg: cfg.OIDC, ttl: cfg.SessionTTL, store: st, lic: lic, log: log,
		oauth: oauth2.Config{
			ClientID: cfg.OIDC.ClientID, ClientSecret: cfg.OIDC.ClientSecret, Endpoint: provider.Endpoint(),
			RedirectURL: strings.TrimRight(cfg.PublicURL, "/") + callbackPath, Scopes: scopes,
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.OIDC.ClientID}),
		secret:   cfg.Secret,
		secure:   u.Scheme == "https",
		origin:   u.Scheme + "://" + u.Host,
		now:      time.Now,
	}, nil
}

// Register adds the sign-in routes to mux.
func (a *Auth) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", a.handleLogin)
	mux.HandleFunc("GET "+callbackPath, a.handleCallback)
	mux.HandleFunc("POST /auth/logout", a.handleLogout)
}

// ---- sign-in flow ----

type flowState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
	Next     string `json:"x,omitempty"`
}

// SafeNext keeps only local paths, so the page to return to after sign-in
// can never send someone off-site.
func SafeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") ||
		strings.HasPrefix(next, "/auth/") {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return next
}

func randToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (a *Auth) sign(payload []byte) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write(payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *Auth) unsign(v string) ([]byte, bool) {
	p, s, ok := strings.Cut(v, ".")
	if !ok {
		return nil, false
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(p)
	sig, err2 := base64.RawURLEncoding.DecodeString(s)
	if err1 != nil || err2 != nil {
		return nil, false
	}
	m := hmac.New(sha256.New, a.secret)
	m.Write(payload)
	return payload, hmac.Equal(m.Sum(nil), sig)
}

func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	fs := flowState{State: randToken(24), Nonce: randToken(24), Verifier: oauth2.GenerateVerifier(),
		Expires: a.now().Add(10 * time.Minute).Unix(), Next: SafeNext(r.URL.Query().Get("next"))}
	js, _ := json.Marshal(fs)
	http.SetCookie(w, &http.Cookie{
		Name: flowCookie, Value: a.sign(js), Path: callbackPath, MaxAge: 600,
		HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, a.oauth.AuthCodeURL(fs.State, oidc.Nonce(fs.Nonce), oauth2.S256ChallengeOption(fs.Verifier)), http.StatusFound)
}

func (a *Auth) handleCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, msg string, args ...any) {
		a.log.Warn("sign-in failed", append([]any{"reason", msg}, args...)...)
		http.Error(w, "Sign-in failed: "+msg, status)
	}
	if e := r.URL.Query().Get("error"); e != "" {
		fail(http.StatusUnauthorized, "identity provider returned "+e)
		return
	}
	c, err := r.Cookie(flowCookie)
	if err != nil {
		fail(http.StatusBadRequest, "sign-in expired, start again at /auth/login")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: "", Path: callbackPath, MaxAge: -1, HttpOnly: true, Secure: a.secure})
	raw, ok := a.unsign(c.Value)
	var fs flowState
	if !ok || json.Unmarshal(raw, &fs) != nil || a.now().Unix() > fs.Expires {
		fail(http.StatusBadRequest, "sign-in invalid or expired")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("state")), []byte(fs.State)) != 1 {
		fail(http.StatusBadRequest, "state mismatch")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	tok, err := a.oauth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(fs.Verifier))
	if err != nil {
		fail(http.StatusUnauthorized, "code exchange failed", "error", err)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		fail(http.StatusUnauthorized, "no id_token in the token response")
		return
	}
	idt, err := a.verifier.Verify(ctx, rawID)
	if err != nil {
		fail(http.StatusUnauthorized, "id_token verification failed", "error", err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(fs.Nonce)) != 1 {
		fail(http.StatusUnauthorized, "nonce mismatch")
		return
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		fail(http.StatusUnauthorized, "bad claims")
		return
	}
	id := identityFrom(claims, a.cfg)
	id.Subject = idt.Subject
	// Also when the sign-in is refused below: their tokens then stop too.
	if err := a.store.UpdateTokenOwner(ctx, id.Subject, id.Email, id.Groups, id.Verified); err != nil {
		fail(http.StatusInternalServerError, "could not update your API tokens", "error", err)
		return
	}
	if err := a.store.UpdateSubscriberIdentity(ctx, id.Subject, id.Email, id.Groups, id.Verified); err != nil {
		fail(http.StatusInternalServerError, "could not update your notifications", "error", err)
		return
	}
	if _, reason := a.roleOf(id); reason != "" {
		_ = a.store.Audit(ctx, firstNonEmpty(id.Email, id.Subject), "login.denied", "console", map[string]any{"reason": reason})
		fail(http.StatusForbidden, "your account is not allowed to use this console", "email", id.Email, "why", reason)
		return
	}
	sid := randToken(32)
	err = a.store.CreateSession(ctx, hashOf(sid), store.Session{
		Subject: id.Subject, Email: id.Email, Name: id.Name, Groups: id.Groups, Verified: id.Verified,
		CSRF: randToken(24), Expires: a.now().Add(a.ttl), IP: clientIP(r), UserAgent: r.UserAgent(),
	})
	if err != nil {
		fail(http.StatusInternalServerError, "could not create the session", "error", err)
		return
	}
	_ = a.store.Audit(ctx, firstNonEmpty(id.Email, id.Subject), "login", "console", map[string]any{"subject": id.Subject, "name": id.Name})
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: sid, Path: "/", MaxAge: int(a.ttl.Seconds()),
		HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode,
	})
	a.log.Info("signed in", "email", id.Email)
	http.Redirect(w, r, SafeNext(fs.Next), http.StatusFound)
}

func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s, ok := a.Session(r); ok && a.checkCSRF(r, s) {
		_ = a.store.DeleteSession(r.Context(), sessionHash(r))
		_ = a.store.Audit(r.Context(), firstNonEmpty(s.Email, s.Subject), "logout", "console", nil)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secure})
	writeJSON(w, http.StatusOK, map[string]string{"status": "signed out"})
}

// ---- identity and roles ----

type identity struct {
	Subject  string
	Email    string
	Name     string
	Groups   []string
	Verified bool
	// noVerifiedClaim: the ID token had no email_verified claim.
	noVerifiedClaim bool
}

func identityFrom(claims map[string]any, o config.OIDC) identity {
	var id identity
	id.Email, _ = claims["email"].(string)
	id.Name, _ = claims["name"].(string)
	switch v := claims["email_verified"].(type) {
	case bool:
		id.Verified = v
	case string: // some providers send "true"
		id.Verified = strings.EqualFold(v, "true")
	default:
		id.noVerifiedClaim = true
		id.Verified = !o.RequireEmailVerified
	}
	switch g := claims[o.GroupsClaim].(type) {
	case []any:
		for _, x := range g {
			if s, ok := x.(string); ok {
				id.Groups = append(id.Groups, s)
			}
		}
	case string:
		id.Groups = strings.Fields(strings.ReplaceAll(g, ",", " "))
	}
	return id
}

// roleOf returns the role an identity signs in with, or why it is refused.
func (a *Auth) roleOf(id identity) (role, reason string) {
	o := a.cfg
	email := strings.ToLower(strings.TrimSpace(id.Email))
	hasEmail := func(list []string) bool {
		return email != "" && id.Verified && slices.ContainsFunc(list, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), email) })
	}
	inGroup := func(list []string) bool {
		return slices.ContainsFunc(id.Groups, func(g string) bool { return slices.Contains(list, g) })
	}
	inDomain := func(list []string) bool {
		_, domain, ok := strings.Cut(email, "@")
		return ok && id.Verified && slices.ContainsFunc(list, func(d string) bool { return strings.EqualFold(strings.TrimPrefix(d, "@"), domain) })
	}
	if hasEmail(o.AdminEmails) {
		return RoleAdmin, ""
	}
	paid := a.lic.Has(license.SSORules)
	if paid {
		switch {
		case inGroup(o.AdminGroups):
			return RoleAdmin, ""
		case hasEmail(o.ApproverEmails) || inGroup(o.ApproverGroups):
			return RoleApprover, ""
		}
	}
	if hasEmail(o.MemberEmails) {
		return RoleMember, ""
	}
	if paid && (inGroup(o.MemberGroups) || inDomain(o.MemberDomains)) {
		return RoleMember, ""
	}
	switch {
	case email != "" && !id.Verified && id.noVerifiedClaim:
		return "", "the identity provider sent no email_verified claim, so email rules don't apply (set " +
			config.Prefix + "OIDC_REQUIRE_EMAIL_VERIFIED=false only if this provider verifies every address)"
	case email != "" && !id.Verified:
		return "", "email not verified by the identity provider"
	case !paid && len(o.ApproverEmails)+len(o.AdminGroups)+len(o.ApproverGroups)+len(o.MemberGroups)+len(o.MemberDomains) > 0:
		return "", "not in admin_emails or member_emails (approvers, group and domain rules need a Divmora licence with the sso_rules feature)"
	}
	return "", "not allowed by any sign-in rule"
}

// MayNotify reports whether a person can be sent email: the sign-in rules let
// them in, and the identity provider says that the address is theirs.
func (a *Auth) MayNotify(s store.Subscriber) bool {
	_, reason := a.roleOf(identity{Subject: s.Subject, Email: s.Email, Groups: s.Groups, Verified: s.Verified})
	return reason == "" && s.Verified && s.Email != ""
}

// ---- sessions ----

func hashOf(sid string) []byte {
	sum := sha256.Sum256([]byte(sid))
	return sum[:]
}

func sessionHash(r *http.Request) []byte {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	return hashOf(c.Value)
}

// Session returns the request's session with its role. Every request is
// checked against the current sign-in rules and licence: a session that
// no longer matches them is ended at once.
func (a *Auth) Session(r *http.Request) (*store.Session, bool) {
	h := sessionHash(r)
	if h == nil {
		return nil, false
	}
	s, err := a.store.GetSession(r.Context(), h)
	if err != nil {
		return nil, false
	}
	role, reason := a.roleOf(identity{Subject: s.Subject, Email: s.Email, Name: s.Name, Groups: s.Groups, Verified: s.Verified})
	if reason != "" {
		_ = a.store.DeleteSession(r.Context(), h)
		_ = a.store.Audit(r.Context(), firstNonEmpty(s.Email, s.Subject), "session.ended", "console",
			map[string]any{"reason": "no longer allowed by the sign-in rules: " + reason})
		return nil, false
	}
	s.Role = role
	if a.now().Sub(s.LastSeen) > time.Minute {
		_ = a.store.TouchSession(r.Context(), h, clientIP(r))
	}
	return s, true
}

// checkCSRF requires the session's CSRF token in X-CSRF-Token and, when the
// browser sends one, a same-origin Origin header.
func (a *Auth) checkCSRF(r *http.Request, s *store.Session) bool {
	if o := r.Header.Get("Origin"); o != "" && o != a.origin {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.CSRF)) == 1
}

// Require wraps an API handler: a signed-in session with at least role,
// and the CSRF token for anything but GET and HEAD. API tokens are refused.
func (a *Auth) Require(role string, next func(http.ResponseWriter, *http.Request, *store.Session)) http.HandlerFunc {
	return a.require(role, "", next)
}

// RequireScope is Require for the handlers that API tokens with scope may
// call too. The handler has to respect Session.Token's repositories.
func (a *Auth) RequireScope(scope, role string, next func(http.ResponseWriter, *http.Request, *store.Session)) http.HandlerFunc {
	return a.require(role, scope, next)
}

func (a *Auth) require(role, scope string, next func(http.ResponseWriter, *http.Request, *store.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if raw, ok := bearerToken(r); ok {
			a.withToken(w, r, raw, role, scope, next)
			return
		}
		s, ok := a.Session(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in at /auth/login, or send an API token"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !a.checkCSRF(r, s) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing or invalid CSRF token"})
			return
		}
		if !AtLeast(s.Role, role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "this needs the " + role + " role"})
			return
		}
		next(w, r, s)
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

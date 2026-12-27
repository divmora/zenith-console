package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/store"
)

// tokenPrefix starts every API token, so people and secret scanners
// recognise one.
const tokenPrefix = "zct_"

// NewToken returns a new API token and the hash to store.
func NewToken() (token string, hash []byte) {
	token = tokenPrefix + randToken(32)
	return token, hashOf(token)
}

// bearerToken returns the API token of the request. Other bearer tokens are
// not ours: some proxies in front of the console add their own to every
// request of a signed-in person.
func bearerToken(r *http.Request) (string, bool) {
	scheme, v, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	v = strings.TrimSpace(v)
	return v, strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(v, tokenPrefix)
}

// errToken means the token doesn't work (any more); its text is for the caller.
type errToken string

func (e errToken) Error() string { return string(e) }

// tokenSession is the session an API token stands for. A personal token is
// its owner, checked against the sign-in rules and licence on every request
// like a session; a service token is a member of its own.
func (a *Auth) tokenSession(ctx context.Context, raw string) (*store.Session, error) {
	t, err := a.store.GetToken(ctx, hashOf(raw))
	if errors.Is(err, store.ErrNotFound) {
		return nil, errToken("the API token is wrong, expired or revoked")
	}
	if err != nil {
		return nil, err
	}
	s := &store.Session{Email: t.ServiceActor(), Name: t.Name, Role: RoleMember, Expires: t.ExpiresAt, Token: &t}
	if !t.Service {
		role, reason := a.roleOf(identity{Subject: t.Subject, Email: t.Email, Groups: t.Groups, Verified: t.Verified})
		if reason != "" {
			return nil, errToken("the API token's owner may not use this console any more")
		}
		s.Subject, s.Email, s.Groups, s.Verified, s.Role = t.Subject, t.Email, t.Groups, t.Verified, role
	}
	if t.LastUsedAt == nil || a.now().Sub(*t.LastUsedAt) > time.Minute {
		_ = a.store.TouchToken(ctx, t.ID)
	}
	return s, nil
}

// StillValid reports whether the caller of a long request may go on: an API
// token stops working at once when it expires or is revoked.
func (a *Auth) StillValid(r *http.Request) bool {
	raw, ok := bearerToken(r)
	if !ok {
		return true
	}
	_, err := a.tokenSession(r.Context(), raw)
	return err == nil
}

// withToken is require for a request with an API token. It needs no CSRF
// token, because browsers never add an API token on their own.
func (a *Auth) withToken(w http.ResponseWriter, r *http.Request, raw, role, scope string, next func(http.ResponseWriter, *http.Request, *store.Session)) {
	s, err := a.tokenSession(r.Context(), raw)
	if bad := errToken(""); errors.As(err, &bad) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="zenith-console", error="invalid_token"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": bad.Error()})
		return
	}
	if err != nil {
		a.log.Error("could not check an API token", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	switch {
	case scope == "":
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "API tokens can't do this: sign in to the console"})
	case !slices.Contains(s.Token.Scopes, scope):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "the API token needs the " + scope + " scope"})
	case !AtLeast(s.Role, role):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this needs the " + role + " role"})
	default:
		next(w, r.WithContext(store.WithAuditToken(r.Context(), *s.Token)), s)
	}
}

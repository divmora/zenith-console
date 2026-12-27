package server

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/store"
)

// Limits of an API token.
const (
	maxTokenDays  = 365
	maxTokenRepos = 200
)

// No "@" or ":": a service token's name can't look like a person or a schedule.
var tokenNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,59}$`)

// registerTokens adds the routes to manage API tokens. They are for signed-in
// people only: a token can't make or see others.
func (s *Server) registerTokens(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/tokens", s.Auth.Require(auth.RoleMember, s.listTokens))
	mux.HandleFunc("POST /api/v1/tokens", s.Auth.Require(auth.RoleMember, s.createToken))
	mux.HandleFunc("DELETE /api/v1/tokens/{id}", s.Auth.Require(auth.RoleMember, s.revokeToken))
}

type tokenView struct {
	store.APIToken
	Mine    bool `json:"mine"`
	Expired bool `json:"expired"`
}

func viewToken(t store.APIToken, sess *store.Session) tokenView {
	return tokenView{APIToken: t, Mine: !t.Service && t.Subject == sess.Subject, Expired: !time.Now().Before(t.ExpiresAt)}
}

// visibleTokens is the caller's own tokens; admins see everyone's.
func (s *Server) visibleTokens(r *http.Request, sess *store.Session) ([]tokenView, error) {
	all, err := s.Store.ListTokens(r.Context())
	if err != nil {
		return nil, err
	}
	out := []tokenView{}
	for _, t := range all {
		if v := viewToken(t, sess); v.Mine || auth.AtLeast(sess.Role, auth.RoleAdmin) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	out, err := s.visibleTokens(r, sess)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// createToken answers with the token itself, which can't be read again.
func (s *Server) createToken(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Name          string   `json:"name"`
		Service       bool     `json:"service"`
		Scopes        []string `json:"scopes"`
		RepoIDs       []string `json:"repo_ids"`
		ExpiresInDays int      `json:"expires_in_days"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case !tokenNameRE.MatchString(in.Name):
		badRequest(w, "name must be 1 to 60 letters, digits, spaces, dots, dashes or underscores, and start with a letter or digit")
		return
	case in.Service && !auth.AtLeast(sess.Role, auth.RoleAdmin):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only admins create service tokens"})
		return
	case len(in.Scopes) == 0 || slices.ContainsFunc(in.Scopes, func(v string) bool { return !slices.Contains(store.Scopes, v) }):
		badRequest(w, "scopes must be one or more of "+strings.Join(store.Scopes, ", "))
		return
	case in.ExpiresInDays < 1 || in.ExpiresInDays > maxTokenDays:
		badRequest(w, fmt.Sprintf("expires_in_days must be 1 to %d", maxTokenDays))
		return
	case len(in.RepoIDs) > maxTokenRepos:
		badRequest(w, fmt.Sprintf("at most %d repositories; leave repo_ids out for all of them", maxTokenRepos))
		return
	case in.RepoIDs != nil && len(in.RepoIDs) == 0:
		// An empty list is more likely a script's mistake than a wish for all.
		badRequest(w, "repo_ids is empty: name the repositories, or leave it out for all of them")
		return
	}
	slices.Sort(in.Scopes)
	slices.Sort(in.RepoIDs)
	in.Scopes, in.RepoIDs = slices.Compact(in.Scopes), slices.Compact(in.RepoIDs)
	ctx := r.Context()
	paths := []string{}
	for _, id := range in.RepoIDs {
		repo, err := s.Store.GetRepo(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			badRequest(w, "no such repository: "+id)
			return
		}
		if err != nil {
			s.serverError(w, err)
			return
		}
		paths = append(paths, repo.Path)
	}
	t := store.APIToken{Name: in.Name, Service: in.Service, Scopes: in.Scopes, RepoIDs: in.RepoIDs, CreatedBy: sess.Email,
		ExpiresAt: time.Now().UTC().AddDate(0, 0, in.ExpiresInDays).Truncate(time.Second)}
	if !in.Service {
		t.Subject, t.Email, t.Groups, t.Verified = sess.Subject, sess.Email, sess.Groups, sess.Verified
	}
	token, hash := auth.NewToken()
	t, err := s.Store.CreateToken(ctx, hash, t)
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "token.create", t.ID, map[string]any{"name": t.Name, "service": t.Service, "scopes": t.Scopes, "repos": paths, "expires_at": t.ExpiresAt})
	writeJSON(w, http.StatusCreated, struct {
		tokenView
		Token string `json:"token"`
	}{viewToken(t, sess), token})
}

// revokeToken deletes a token: the caller's own, or any for an admin.
func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	visible, err := s.visibleTokens(r, sess)
	if err != nil {
		s.serverError(w, err)
		return
	}
	i := slices.IndexFunc(visible, func(t tokenView) bool { return t.ID == r.PathValue("id") })
	if i < 0 {
		notFound(w, "token")
		return
	}
	t := visible[i]
	if err := s.Store.DeleteToken(ctx, t.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "token.revoke", t.ID, map[string]any{"name": t.Name, "service": t.Service, "owner": t.Email})
	w.WriteHeader(http.StatusNoContent)
}

// taskOf loads the task in the path. A repository that the caller's token may
// not touch is treated like one that doesn't exist.
func (s *Server) taskOf(w http.ResponseWriter, r *http.Request, sess *store.Session) (store.Task, bool) {
	t, err := s.Store.GetTask(r.Context(), r.PathValue("id"))
	if err == nil && !sess.Token.Allows(t.RepoID) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "task")
		return store.Task{}, false
	}
	if err != nil {
		s.serverError(w, err)
		return store.Task{}, false
	}
	return t, true
}

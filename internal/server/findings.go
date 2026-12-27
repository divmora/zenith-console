package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

// maxFindingNote bounds a dismissal's reason and a note to the agent.
const maxFindingNote = 2000

func (s *Server) registerFindings(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/findings", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.listFindings))
	mux.HandleFunc("GET /api/v1/findings/{id}", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.getFinding))
	mux.HandleFunc("POST /api/v1/findings/{id}/start", s.Auth.RequireScope(store.ScopeCreate, auth.RoleMember, s.startFinding))
	mux.HandleFunc("POST /api/v1/findings/{id}/dismiss", s.Auth.Require(auth.RoleMember, s.dismissFinding))
	mux.HandleFunc("POST /api/v1/findings/{id}/reopen", s.Auth.Require(auth.RoleMember, s.reopenFinding))
}

// filterValues reads a comma-separated filter and checks its values.
func filterValues[T ~string](q url.Values, name string, allowed []T) ([]string, error) {
	var out []string
	for v := range strings.SplitSeq(q.Get(name), ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if !slices.Contains(allowed, T(v)) {
			return nil, fmt.Errorf("%s must be one or more of %v, separated by commas", name, allowed)
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) listFindings(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	q := r.URL.Query()
	f := store.FindingFilter{RepoID: q.Get("repo_id"), RepoIDs: sess.Token.Limit()}
	var errs [3]error
	f.Severities, errs[0] = filterValues(q, "severity", protocol.Severities())
	f.Categories, errs[1] = filterValues(q, "category", protocol.Categories())
	f.Statuses, errs[2] = filterValues(q, "status", store.FindingStatuses)
	if err := errors.Join(errs[:]...); err != nil {
		badRequest(w, err.Error())
		return
	}
	var ok bool
	if f.Limit, f.Offset, ok = page(w, q); !ok {
		return
	}
	list, total, err := s.Store.ListFindings(r.Context(), f)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": list, "total": total})
}

// page reads limit (1 to 200, default 50) and offset.
func page(w http.ResponseWriter, q url.Values) (limit, offset int, ok bool) {
	limit = 50
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			badRequest(w, "limit must be 1 to 200")
			return 0, 0, false
		}
		limit = n
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			badRequest(w, "offset must be 0 or more")
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

// findingError answers a failed finding action; conflict says what state
// it needs.
func (s *Server) findingError(w http.ResponseWriter, err error, conflict string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "finding")
	case errors.Is(err, store.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": conflict})
	default:
		s.serverError(w, err)
	}
}

func (s *Server) getFinding(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	f, err := s.Store.GetFinding(r.Context(), r.PathValue("id"))
	if err == nil && !sess.Token.Allows(f.RepoID) {
		err = store.ErrNotFound
	}
	if err != nil {
		s.findingError(w, err, "")
		return
	}
	writeJSON(w, http.StatusOK, f)
}

// startFinding creates a task that works on the finding, as the specialist
// that found it and with plan review unless the caller turns it off.
func (s *Server) startFinding(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		ApprovePlan *bool  `json:"approve_plan"`
		Note        string `json:"note"`
		Model       string `json:"model"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	in.Note, in.Model = strings.TrimSpace(in.Note), strings.TrimSpace(in.Model)
	if len(in.Note) > maxFindingNote {
		badRequest(w, fmt.Sprintf("the note is longer than %d characters", maxFindingNote))
		return
	}
	if !s.checkModel(w, r, in.Model) {
		return
	}
	ctx := r.Context()
	f, err := s.Store.GetFinding(ctx, r.PathValue("id"))
	if err == nil && !sess.Token.Allows(f.RepoID) {
		err = store.ErrNotFound
	}
	if err != nil {
		s.findingError(w, err, "")
		return
	}
	repo, err := s.Store.GetRepo(ctx, f.RepoID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	t, err := s.Store.StartFinding(ctx, f.ID, store.Task{RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, BaseBranch: f.BaseBranch,
		Prompt: tasks.FindingPrompt(f, in.Note), Persona: f.Persona, Model: in.Model, ApprovePlan: in.ApprovePlan == nil || *in.ApprovePlan,
		CreatedBy: sess.Email, Source: store.SourceFinding})
	if err != nil {
		s.findingError(w, err, "work can start only on an open finding; this one is "+strings.ReplaceAll(f.Status, "_", " "))
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "finding.start", f.ID, map[string]any{"repo": f.RepoPath, "title": f.Title, "task": t.ID})
	_ = s.Store.Audit(ctx, sess.Email, "task.create", t.ID, map[string]any{"repo": repo.Path, "base_branch": t.BaseBranch, "persona": t.Persona, "approve_plan": t.ApprovePlan, "finding": f.ID})
	if s.Tasks != nil {
		s.Tasks.Wake()
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) dismissFinding(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" || len(in.Reason) > maxFindingNote {
		badRequest(w, fmt.Sprintf("say why in reason (1 to %d characters)", maxFindingNote))
		return
	}
	ctx := r.Context()
	f, err := s.Store.DismissFinding(ctx, r.PathValue("id"), sess.Email, in.Reason)
	if err != nil {
		s.findingError(w, err, "the finding is already fixed or dismissed, or its task is still running")
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "finding.dismiss", f.ID, map[string]any{"repo": f.RepoPath, "title": f.Title, "reason": in.Reason})
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) reopenFinding(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	f, err := s.Store.ReopenFinding(ctx, r.PathValue("id"))
	if err != nil {
		s.findingError(w, err, "the finding is already open, or its task is still running")
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "finding.reopen", f.ID, map[string]any{"repo": f.RepoPath, "title": f.Title})
	writeJSON(w, http.StatusOK, f)
}

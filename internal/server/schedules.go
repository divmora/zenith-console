package server

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

func (s *Server) registerSchedules(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/schedules", s.Auth.Require(auth.RoleMember, s.listSchedules))
	mux.HandleFunc("POST /api/v1/schedules", s.Auth.Require(auth.RoleAdmin, s.saveSchedule))
	mux.HandleFunc("PUT /api/v1/schedules/{id}", s.Auth.Require(auth.RoleAdmin, s.saveSchedule))
	mux.HandleFunc("DELETE /api/v1/schedules/{id}", s.Auth.Require(auth.RoleAdmin, s.deleteSchedule))
	mux.HandleFunc("POST /api/v1/schedules/{id}/run", s.Auth.Require(auth.RoleAdmin, s.runSchedule))
}

func (s *Server) needSchedules(w http.ResponseWriter) bool {
	if err := s.License.Require(license.Schedules); err != nil {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": err.Error(), "feature": string(license.Schedules)})
		return false
	}
	return true
}

func (s *Server) listSchedules(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	list, err := s.Store.ListSchedules(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": list, "licensed": s.License.Has(license.Schedules)})
}

func (s *Server) saveSchedule(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if !s.needSchedules(w) {
		return
	}
	var in struct {
		Name        string `json:"name"`
		RepoID      string `json:"repo_id"`
		Cron        string `json:"cron"`
		Task        string `json:"task"`
		Persona     string `json:"persona"`
		Model       string `json:"model"`
		ApprovePlan bool   `json:"approve_plan"`
		Enabled     *bool  `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	in.Name, in.Task, in.Cron = strings.TrimSpace(in.Name), strings.TrimSpace(in.Task), strings.TrimSpace(in.Cron)
	enabled := in.Enabled == nil || *in.Enabled
	switch {
	case in.Name == "" || len(in.Name) > 80 || strings.ContainsAny(in.Name, "\r\n"):
		badRequest(w, "name must be one line of 1 to 80 characters")
		return
	case in.Task == "" && in.Persona == "":
		badRequest(w, "describe the task, or pick a persona to run its default task")
		return
	case len(in.Task) > maxTaskChars:
		badRequest(w, "the task is too long")
		return
	case in.Persona != "" && !personaRE.MatchString(in.Persona):
		badRequest(w, "persona must be a persona name such as sentinel")
		return
	}
	if in.Model != "" {
		if _, err := s.Store.GetModelProfile(ctx, in.Model); err != nil {
			badRequest(w, "no model "+in.Model)
			return
		}
	}
	next, err := tasks.NextRun(in.Cron, time.Now())
	if err != nil {
		badRequest(w, "cron: "+err.Error())
		return
	}
	sc := store.Schedule{Name: in.Name, Cron: in.Cron, Prompt: in.Task, Persona: in.Persona, Model: in.Model,
		ApprovePlan: in.ApprovePlan, Enabled: enabled, CreatedBy: sess.Email}
	if enabled {
		sc.NextRunAt = &next
	}
	action := "schedule.create"
	if id := r.PathValue("id"); id != "" {
		old, err := s.Store.GetSchedule(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "schedule")
			return
		}
		if err != nil {
			s.serverError(w, err)
			return
		}
		sc.ID, sc.RepoID, action = old.ID, old.RepoID, "schedule.update"
		sc, err = s.Store.UpdateSchedule(ctx, sc)
		if err != nil {
			s.serverError(w, err)
			return
		}
	} else {
		sc.RepoID = in.RepoID
		sc, err = s.Store.CreateSchedule(ctx, sc)
		if errors.Is(err, store.ErrNotFound) {
			badRequest(w, "no such repository")
			return
		}
		if err != nil {
			s.serverError(w, err)
			return
		}
	}
	_ = s.Store.Audit(ctx, sess.Email, action, sc.ID, map[string]any{"name": sc.Name, "cron": sc.Cron, "enabled": sc.Enabled})
	status := http.StatusOK
	if action == "schedule.create" {
		status = http.StatusCreated
	}
	writeJSON(w, status, sc)
}

func (s *Server) deleteSchedule(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	id := r.PathValue("id")
	switch err := s.Store.DeleteSchedule(r.Context(), id); {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "schedule")
	case err != nil:
		s.serverError(w, err)
	default:
		_ = s.Store.Audit(r.Context(), sess.Email, "schedule.delete", id, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) runSchedule(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if !s.needSchedules(w) {
		return
	}
	ctx := r.Context()
	sc, err := s.Store.GetSchedule(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "schedule")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if s.Tasks == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "this console runs no tasks"})
		return
	}
	t, err := s.Tasks.StartSchedule(ctx, sc, true)
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "schedule.run", sc.ID, map[string]any{"task": t.ID})
	writeJSON(w, http.StatusCreated, t)
}

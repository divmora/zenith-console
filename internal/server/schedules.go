package server

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	scans, err := s.Store.ListAreaScans(r.Context(), "")
	if err != nil {
		s.serverError(w, err)
		return
	}
	type view struct {
		store.Schedule
		// Scans has every persona and area of a scan schedule, in its order.
		Scans []store.AreaScan `json:"scans,omitempty"`
	}
	out := make([]view, 0, len(list))
	for _, sc := range list {
		v := view{Schedule: sc}
		if sc.Kind == store.KindScan {
			v.Scans = tasks.Areas(sc, scans)
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": out, "licensed": s.License.Has(license.Schedules)})
}

// Limits of a scan schedule.
const (
	maxScanPersonas   = 20
	maxScanAreas      = 50
	maxAreaChars      = 200
	minScanTokens     = 10_000
	defaultScanTokens = 1_000_000
)

type scheduleInput struct {
	Name        string   `json:"name"`
	RepoID      string   `json:"repo_id"`
	Cron        string   `json:"cron"`
	Kind        string   `json:"kind"`
	Task        string   `json:"task"`
	Persona     string   `json:"persona"`
	Personas    []string `json:"personas"`
	Areas       []string `json:"areas"`
	MaxTokens   int64    `json:"max_tokens"`
	Model       string   `json:"model"`
	ApprovePlan bool     `json:"approve_plan"`
	Enabled     *bool    `json:"enabled"`
}

// clean tidies the input and says what is wrong with it. The model and the
// cron expression are checked apart.
func (in *scheduleInput) clean() error {
	in.Name, in.Task, in.Cron = strings.TrimSpace(in.Name), strings.TrimSpace(in.Task), strings.TrimSpace(in.Cron)
	switch {
	case in.Name == "" || len(in.Name) > 80 || strings.ContainsAny(in.Name, "\r\n"):
		return errors.New("name must be one line of 1 to 80 characters")
	case len(in.Task) > maxTaskChars:
		return errors.New("the task is too long")
	case in.Kind == store.KindScan:
		return in.cleanScan()
	case in.Kind != "":
		return errors.New("kind must be scan, or left out")
	case len(in.Personas) > 0 || len(in.Areas) > 0 || in.MaxTokens != 0:
		return errors.New("personas, areas and max_tokens are for schedules of kind scan")
	case in.Task == "" && in.Persona == "":
		return errors.New("describe the task, or pick a persona to run its default task")
	case in.Persona != "" && !personaRE.MatchString(in.Persona):
		return errors.New("persona must be a persona name such as sentinel")
	}
	return nil
}

func (in *scheduleInput) cleanScan() error {
	switch {
	case in.ApprovePlan:
		return errors.New("a scan changes nothing, so it has no plan to review: leave out approve_plan")
	case in.Persona != "":
		return errors.New("a scan schedule takes a list: use personas instead of persona")
	case in.MaxTokens != 0 && in.MaxTokens < minScanTokens:
		return fmt.Errorf("max_tokens must be at least %d", minScanTokens)
	}
	if in.MaxTokens == 0 {
		in.MaxTokens = defaultScanTokens
	}
	var personas, areas []string
	for _, p := range in.Personas {
		if !personaRE.MatchString(p) {
			return errors.New("personas must be persona names such as sentinel")
		}
		if !slices.Contains(personas, p) {
			personas = append(personas, p)
		}
	}
	for _, a := range in.Areas {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		clean, err := cleanArea(a)
		if err != nil {
			return err
		}
		if !slices.Contains(areas, clean) {
			areas = append(areas, clean)
		}
	}
	if len(personas) > maxScanPersonas || len(areas) > maxScanAreas {
		return fmt.Errorf("a schedule takes at most %d personas and %d areas", maxScanPersonas, maxScanAreas)
	}
	in.Personas, in.Areas = personas, areas
	return nil
}

// cleanArea checks a path in a repository, such as internal/api.
func cleanArea(a string) (string, error) {
	p := path.Clean(a)
	if len(a) > maxAreaChars || !utf8.ValidString(a) || strings.ContainsFunc(a, unicode.IsControl) || strings.ContainsAny(a, "*\\") ||
		path.IsAbs(p) || p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", fmt.Errorf("%.80q is not a folder or file of the repository: use a path such as internal/api, without wildcards (no areas at all = the whole repository)", a)
	}
	return p, nil
}

func (s *Server) saveSchedule(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if !s.needSchedules(w) {
		return
	}
	var in scheduleInput
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	var old store.Schedule
	if id != "" {
		var err error
		old, err = s.Store.GetSchedule(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "schedule")
			return
		}
		if err != nil {
			s.serverError(w, err)
			return
		}
		if in.Kind != "" && in.Kind != old.Kind {
			badRequest(w, "a schedule's kind can't change: add another schedule")
			return
		}
		in.Kind = old.Kind
	}
	if err := in.clean(); err != nil {
		badRequest(w, err.Error())
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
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
		Kind: in.Kind, Personas: in.Personas, Areas: in.Areas, MaxTokens: in.MaxTokens, ApprovePlan: in.ApprovePlan, Enabled: enabled, CreatedBy: sess.Email}
	if enabled {
		sc.NextRunAt = &next
	}
	action := "schedule.create"
	if id != "" {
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
	_ = s.Store.Audit(ctx, sess.Email, action, sc.ID, map[string]any{"name": sc.Name, "cron": sc.Cron, "enabled": sc.Enabled, "kind": sc.Kind})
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
	if errors.Is(err, tasks.ErrNoArea) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "schedule.run", sc.ID, map[string]any{"task": t.ID})
	writeJSON(w, http.StatusCreated, t)
}

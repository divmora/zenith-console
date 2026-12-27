package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

// Limits on what people may send.
const (
	maxTaskChars = 20000
	maxBody      = 256 << 10
)

var (
	repoPathRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$`)
	branchRE   = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_./-]{0,199}$`)
	personaRE  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
	modelRE    = regexp.MustCompile(`^[a-z][a-z0-9-]*:[^\s]{1,200}$`)
)

func (s *Server) registerTasks(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/hosts", s.Auth.Require(auth.RoleMember, s.listHosts))
	mux.HandleFunc("POST /api/v1/hosts", s.Auth.Require(auth.RoleAdmin, s.createHost))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}", s.Auth.Require(auth.RoleAdmin, s.deleteHost))
	mux.HandleFunc("GET /api/v1/repos", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.listRepos))
	mux.HandleFunc("POST /api/v1/repos", s.Auth.Require(auth.RoleAdmin, s.createRepo))
	mux.HandleFunc("PATCH /api/v1/repos/{id}", s.Auth.Require(auth.RoleAdmin, s.updateRepo))
	mux.HandleFunc("DELETE /api/v1/repos/{id}", s.Auth.Require(auth.RoleAdmin, s.deleteRepo))
	mux.HandleFunc("GET /api/v1/tasks", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.listTasks))
	mux.HandleFunc("POST /api/v1/tasks", s.Auth.RequireScope(store.ScopeCreate, auth.RoleMember, s.createTask))
	mux.HandleFunc("GET /api/v1/tasks/{id}", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.getTask))
	mux.HandleFunc("GET /api/v1/tasks/{id}/diff", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.taskDiff))
	mux.HandleFunc("GET /api/v1/tasks/{id}/events", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.taskEvents))
	mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.Auth.RequireScope(store.ScopeCreate, auth.RoleMember, s.cancelTask))
	mux.HandleFunc("POST /api/v1/tasks/{id}/approve", s.Auth.RequireScope(store.ScopeApprove, auth.RoleMember, s.approveTask))
	mux.HandleFunc("POST /api/v1/tasks/{id}/feedback", s.Auth.RequireScope(store.ScopeApprove, auth.RoleMember, s.feedbackTask))
	mux.HandleFunc("POST /api/v1/tasks/{id}/publish", s.Auth.RequireScope(store.ScopePublish, auth.RoleMember, s.publishTask))
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		badRequest(w, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func badRequest(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
}

func notFound(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such " + what})
}

func (s *Server) getenv(k string) string {
	if s.Getenv != nil {
		return s.Getenv(k)
	}
	return ""
}

// ---- hosts ----

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	hosts, err := s.Store.ListHosts(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	type view struct {
		store.Host
		TokenSet         bool   `json:"token_set"`
		WebhookURL       string `json:"webhook_url,omitempty"`
		WebhookSecretSet bool   `json:"webhook_secret_set"`
		TriggerLabel     string `json:"trigger_label"`
	}
	out := make([]view, 0, len(hosts))
	for _, h := range hosts {
		v := view{Host: h, TokenSet: s.getenv(h.TokenEnv) != "", TriggerLabel: s.triggerLabel()}
		if h.WebhookSecretEnv != "" {
			v.WebhookURL = strings.TrimRight(s.PublicURL, "/") + "/webhooks/" + h.ID
			v.WebhookSecretSet = s.getenv(h.WebhookSecretEnv) != ""
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Platform         string `json:"platform"`
		Name             string `json:"name"`
		BaseURL          string `json:"base_url"`
		APIURL           string `json:"api_url"`
		TokenEnv         string `json:"token_env"`
		WebhookSecretEnv string `json:"webhook_secret_env"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.APIURL = strings.TrimRight(strings.TrimSpace(in.APIURL), "/")
	if in.APIURL != "" && !validAPIURL(in.APIURL) {
		badRequest(w, "api_url must be an https:// address (leave it empty for github.com, GitHub Enterprise and GitLab at their usual paths)")
		return
	}
	in.Name, in.BaseURL = strings.TrimSpace(in.Name), strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	switch {
	case in.Platform != store.PlatformGitHub && in.Platform != store.PlatformGitLab:
		badRequest(w, "platform must be github or gitlab")
		return
	case in.Name == "" || len(in.Name) > 100:
		badRequest(w, "name must be 1 to 100 characters")
		return
	case !config.EnvName(in.TokenEnv):
		badRequest(w, "token_env must be the name of an environment variable (not one of the console's own ZENITH_CONSOLE_ settings)")
		return
	case s.getenv(in.TokenEnv) == "":
		badRequest(w, in.TokenEnv+" is not set in the console's environment: set it to the code host token, restart, then add the host")
		return
	case in.WebhookSecretEnv != "" && (!config.EnvName(in.WebhookSecretEnv) || in.WebhookSecretEnv == in.TokenEnv):
		badRequest(w, "webhook_secret_env must name another environment variable (not the token's, not a ZENITH_CONSOLE_ setting)")
		return
	case in.WebhookSecretEnv != "" && len(s.getenv(in.WebhookSecretEnv)) < 16:
		badRequest(w, in.WebhookSecretEnv+" must be set in the console's environment to a random secret of 16 or more characters")
		return
	}
	if u, err := url.Parse(in.BaseURL); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		badRequest(w, "base_url must be the code host's https:// web address, e.g. https://github.com")
		return
	}
	ctx := r.Context()
	existing, err := s.Store.ListHosts(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	if limit := s.License.Limits().Hosts; limit > 0 && len(existing) >= limit {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": (&license.Error{Feature: license.Hosts}).Error(), "feature": string(license.Hosts)})
		return
	}
	h, err := s.Store.CreateHost(ctx, store.Host{Platform: in.Platform, Name: in.Name, BaseURL: in.BaseURL, APIURL: in.APIURL, TokenEnv: in.TokenEnv, WebhookSecretEnv: in.WebhookSecretEnv, CreatedBy: sess.Email})
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "host.create", h.ID, map[string]any{"name": h.Name, "platform": h.Platform, "base_url": h.BaseURL})
	writeJSON(w, http.StatusCreated, h)
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	id := r.PathValue("id")
	switch err := s.Store.DeleteHost(r.Context(), id); {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "host")
	case errors.Is(err, store.ErrInUse):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "remove the host's repositories first"})
	case err != nil:
		s.serverError(w, err)
	default:
		_ = s.Store.Audit(r.Context(), sess.Email, "host.delete", id, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- repositories ----

func (s *Server) listRepos(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	repos, err := s.Store.ListRepos(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	repos = slices.DeleteFunc(repos, func(repo store.Repo) bool { return !sess.Token.Allows(repo.ID) })
	writeJSON(w, http.StatusOK, repos)
}

func (s *Server) createRepo(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		HostID        string `json:"host_id"`
		Path          string `json:"path"`
		DefaultBranch string `json:"default_branch"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Path = strings.Trim(strings.TrimSpace(in.Path), "/")
	in.Path = strings.TrimSuffix(in.Path, ".git")
	if in.DefaultBranch == "" {
		in.DefaultBranch = "main"
	}
	switch {
	case !repoPathRE.MatchString(in.Path) || strings.Contains(in.Path, ".."):
		badRequest(w, "path must look like owner/name (or group/subgroup/name)")
		return
	case !validBranch(in.DefaultBranch):
		badRequest(w, "default_branch is not a valid branch name")
		return
	}
	ctx := r.Context()
	repo, err := s.Store.CreateRepo(ctx, store.Repo{HostID: in.HostID, Path: in.Path, DefaultBranch: in.DefaultBranch, CreatedBy: sess.Email})
	switch {
	case errors.Is(err, store.ErrNotFound):
		badRequest(w, "no such host")
		return
	case errors.Is(err, store.ErrInUse):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "that repository is already allowed"})
		return
	case err != nil:
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "repo.create", repo.ID, map[string]any{"path": repo.Path, "host_id": repo.HostID})
	writeJSON(w, http.StatusCreated, repo)
}

// updateRepo changes the settings in the body and keeps the others.
func (s *Server) updateRepo(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	repo, err := s.Store.GetRepo(ctx, r.PathValue("id"))
	if err == nil {
		settings := repo.RepoSettings
		if !decode(w, r, &settings) {
			return
		}
		repo, err = s.Store.UpdateRepo(ctx, repo.ID, settings)
	}
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "repository")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "repo.update", repo.ID, map[string]any{"path": repo.Path, "settings": repo.RepoSettings})
	writeJSON(w, http.StatusOK, repo)
}

func (s *Server) deleteRepo(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	id := r.PathValue("id")
	switch err := s.Store.DeleteRepo(r.Context(), id); {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "repository")
	case err != nil:
		s.serverError(w, err)
	default:
		if s.Tasks != nil {
			s.Tasks.DropCache(id)
		}
		_ = s.Store.Audit(r.Context(), sess.Email, "repo.delete", id, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

// validAPIURL accepts https, and http to the loopback address (tests and
// local fakes), as zenith publish does.
func validAPIURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	h := u.Hostname()
	return u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")
}

func validBranch(b string) bool {
	return branchRE.MatchString(b) && !strings.Contains(b, "..") && !strings.Contains(b, "//") &&
		!strings.HasSuffix(b, "/") && !strings.HasSuffix(b, ".lock") && !strings.HasSuffix(b, ".")
}

// ---- tasks ----

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	limit, offset, ok := page(w, r.URL.Query())
	if !ok {
		return
	}
	list, err := s.Store.ListTasks(r.Context(), limit, offset, sess.Token.Limit()...)
	if err != nil {
		s.serverError(w, err)
		return
	}
	for i := range list {
		list[i].Result = nil // the list stays small; GET /tasks/{id} has it
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Kind        string `json:"kind"`
		RepoID      string `json:"repo_id"`
		BaseBranch  string `json:"base_branch"`
		Task        string `json:"task"`
		Persona     string `json:"persona"`
		Model       string `json:"model"`
		ApprovePlan bool   `json:"approve_plan"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Task, in.BaseBranch, in.Model = strings.TrimSpace(in.Task), strings.TrimSpace(in.BaseBranch), strings.TrimSpace(in.Model)
	switch {
	case in.Kind != "" && in.Kind != store.KindScan:
		badRequest(w, "kind must be scan, or left out")
		return
	case in.Kind == store.KindScan && in.ApprovePlan:
		badRequest(w, "a scan changes nothing, so it has no plan to review: leave out approve_plan")
		return
	case in.Kind != store.KindScan && in.Task == "" && in.Persona == "":
		badRequest(w, "describe the task, or pick a persona to run its default task")
		return
	case len(in.Task) > maxTaskChars:
		badRequest(w, fmt.Sprintf("the task is longer than %d characters", maxTaskChars))
		return
	case in.Persona != "" && !personaRE.MatchString(in.Persona):
		badRequest(w, "persona must be a persona name such as sentinel")
		return
	case in.BaseBranch != "" && !validBranch(in.BaseBranch):
		badRequest(w, "base_branch is not a valid branch name")
		return
	}
	if !s.checkModel(w, r, in.Model) {
		return
	}
	ctx := r.Context()
	repo, err := s.Store.GetRepo(ctx, in.RepoID)
	if err == nil && !sess.Token.Allows(repo.ID) {
		badRequest(w, "the API token isn't for that repository")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		badRequest(w, "no such repository: an admin has to allow it first")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if in.BaseBranch == "" {
		in.BaseBranch = repo.DefaultBranch
	}
	t, err := s.Store.CreateTask(ctx, store.Task{RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, BaseBranch: in.BaseBranch,
		Kind: in.Kind, Prompt: in.Task, Persona: in.Persona, Model: in.Model, ApprovePlan: in.ApprovePlan, CreatedBy: sess.Email})
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "task.create", t.ID, map[string]any{"repo": repo.Path, "base_branch": t.BaseBranch, "persona": t.Persona, "approve_plan": t.ApprovePlan, "kind": t.Kind})
	if s.Tasks != nil {
		s.Tasks.Wake()
	}
	writeJSON(w, http.StatusCreated, t)
}

// checkModel checks the model a person picked: a model profile's name, or
// a raw provider:model spec while no profile exists
// (ZENITH_CONSOLE_DEFAULT_MODEL setups). "" is the default model.
func (s *Server) checkModel(w http.ResponseWriter, r *http.Request, model string) bool {
	if model == "" {
		return true
	}
	if !models.ValidName(model) && !modelRE.MatchString(model) {
		badRequest(w, "model must be the name of a model profile")
		return false
	}
	ctx := r.Context()
	profiles, err := s.Store.ListModelProfiles(ctx)
	if err != nil {
		s.serverError(w, err)
		return false
	}
	_, perr := s.Store.GetModelProfile(ctx, model)
	if len(profiles) > 0 && perr != nil || len(profiles) == 0 && !modelRE.MatchString(model) {
		badRequest(w, "no model "+strconv.Quote(model)+": pick one from the Models page")
		return false
	}
	return true
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if t, ok := s.taskOf(w, r, sess); ok {
		writeJSON(w, http.StatusOK, t)
	}
}

func (s *Server) taskDiff(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if _, ok := s.taskOf(w, r, sess); !ok {
		return
	}
	diff, err := s.Store.TaskDiff(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "diff")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, diff)
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	t, ok := s.taskOf(w, r, sess)
	if !ok {
		return
	}
	if t.CreatedBy != sess.Email && !auth.AtLeast(sess.Role, auth.RoleAdmin) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only the task's author or an admin can cancel it"})
		return
	}
	if store.Finished(t.Status) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the task already finished (" + t.Status + ")"})
		return
	}
	t, err := s.Store.RequestCancel(ctx, t.ID, sess.Email)
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "task.cancel", t.ID, nil)
	if s.Tasks != nil {
		s.Tasks.SyncFinding(ctx, t)
		if t.Status == store.TaskCancelled {
			s.Tasks.CancelledQueued(t) // the runner never sees it
		}
		s.Tasks.Hub.Notify(t.ID)
	}
	writeJSON(w, http.StatusOK, t)
}

// taskEvents streams a task's zenith events as server-sent events: every
// stored event after ?after (or Last-Event-ID), then new ones as they
// arrive. "task" messages carry the task when its status changes; "end"
// closes the stream once the task finished and every event was sent.
func (s *Server) taskEvents(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	t, ok := s.taskOf(w, r, sess)
	if !ok {
		return
	}
	id := t.ID
	after := 0
	for _, v := range []string{r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")} {
		if n, err := strconv.Atoi(v); err == nil && n > after {
			after = n
		}
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		s.serverError(w, errors.New("streaming unsupported"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event, id string, data []byte) {
		if id != "" {
			_, _ = fmt.Fprintf(w, "id: %s\n", id)
		}
		if event != "" {
			_, _ = fmt.Fprintf(w, "event: %s\n", event)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	}
	taskJSON := func(t store.Task) []byte {
		t.Result = nil
		b, _ := json.Marshal(t)
		return b
	}
	// A "task" message goes out whenever what the page shows about the task
	// changes: its status, plan review or publishing.
	state := func(t store.Task) string { return t.Status + "|" + t.ResumeAction + "|" + t.PublishState }
	send("task", "", taskJSON(t))
	fl.Flush()
	lastStatus := state(t)
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		var wake <-chan struct{}
		if s.Tasks != nil {
			wake = s.Tasks.Hub.Wait(id)
		}
		if !s.Auth.StillValid(r) {
			return
		}
		events, err := s.Store.ListEvents(ctx, id, after, 500)
		if err != nil {
			return
		}
		for _, e := range events {
			send("", strconv.Itoa(e.Seq), e.Data)
			after = e.Seq
		}
		if t, err = s.Store.GetTask(ctx, id); err != nil {
			return
		}
		if state(t) != lastStatus {
			send("task", "", taskJSON(t))
			lastStatus = state(t)
		}
		fl.Flush()
		if len(events) == 500 {
			continue
		}
		if store.Finished(t.Status) && t.PublishState != store.PublishRunning {
			// The runner stores every event before it records the outcome,
			// so nothing more will come.
			send("end", "", []byte(`{"status":"`+t.Status+`"}`))
			fl.Flush()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(2 * time.Second):
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
		}
	}
}

// canDecide reports whether sess may approve, give feedback on or publish
// task t: its author, or an approver or admin.
func canDecide(sess *store.Session, t store.Task) bool {
	return t.CreatedBy == sess.Email || auth.AtLeast(sess.Role, auth.RoleApprover)
}

// taskFor loads the task in the path and checks that sess may decide on it.
func (s *Server) taskFor(w http.ResponseWriter, r *http.Request, sess *store.Session) (store.Task, bool) {
	t, ok := s.taskOf(w, r, sess)
	if !ok {
		return t, false
	}
	if !canDecide(sess, t) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only the task's author, an approver or an admin can do this"})
		return t, false
	}
	return t, true
}

func (s *Server) approveTask(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Note string `json:"note"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	s.resume(w, r, sess, store.ResumeApprove, strings.TrimSpace(in.Note))
}

func (s *Server) feedbackTask(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Feedback string `json:"feedback"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Feedback = strings.TrimSpace(in.Feedback)
	if in.Feedback == "" {
		badRequest(w, "say what to change in the plan")
		return
	}
	s.resume(w, r, sess, store.ResumeFeedback, in.Feedback)
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request, sess *store.Session, action, text string) {
	if len(text) > maxTaskChars {
		badRequest(w, fmt.Sprintf("keep it under %d characters", maxTaskChars))
		return
	}
	t, ok := s.taskFor(w, r, sess)
	if !ok {
		return
	}
	ctx := r.Context()
	t, err := s.Store.RequestResume(ctx, t.ID, action, text, sess.Email)
	if errors.Is(err, store.ErrConflict) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the task is not waiting for plan approval"})
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "task."+action, t.ID, map[string]any{"text": text})
	if s.Tasks != nil {
		s.Tasks.SyncFinding(ctx, t)
		s.Tasks.Hub.Notify(t.ID)
		s.Tasks.Wake()
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) publishTask(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Draft        bool   `json:"draft"`
		Title        string `json:"title"`
		AllowSecrets bool   `json:"allow_secrets"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if len(in.Title) > 250 || strings.ContainsAny(in.Title, "\r\n") {
		badRequest(w, "the title must be one line of at most 250 characters")
		return
	}
	t, ok := s.taskFor(w, r, sess)
	if !ok {
		return
	}
	if s.Tasks == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "this console runs no tasks"})
		return
	}
	var res struct {
		SecretFindings []json.RawMessage `json:"secret_findings"`
	}
	_ = json.Unmarshal(t.Result, &res)
	if len(res.SecretFindings) > 0 && !in.AllowSecrets {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the commit adds lines that look like credentials: check them, then publish with allow_secrets", "reason": "secrets"})
		return
	}
	if in.AllowSecrets && sess.Token != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "API tokens can't publish lines that look like credentials: someone has to check them in the console"})
		return
	}
	if in.AllowSecrets && !auth.AtLeast(sess.Role, auth.RoleApprover) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only an approver or an admin can publish lines that look like credentials"})
		return
	}
	ctx := r.Context()
	t, err := s.Store.StartPublish(ctx, t.ID, sess.Email, in.Draft)
	if errors.Is(err, store.ErrConflict) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "only a finished task with a commit can be published, once"})
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "task.publish", t.ID, map[string]any{"draft": in.Draft, "allow_secrets": in.AllowSecrets})
	s.Tasks.SyncFinding(ctx, t)
	s.Tasks.Publish(t, tasks.PublishOptions{Draft: in.Draft, Title: in.Title, AllowSecrets: in.AllowSecrets, By: sess.Email})
	s.Tasks.Hub.Notify(t.ID)
	writeJSON(w, http.StatusAccepted, t)
}

func atoiRange(v string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("out of range")
	}
	return n, nil
}

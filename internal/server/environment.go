package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

func (s *Server) registerEnvironment(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sandbox-images", s.Auth.Require(auth.RoleMember, s.getSandboxImages))
	mux.HandleFunc("PUT /api/v1/sandbox-images", s.Auth.Require(auth.RoleAdmin, s.putSandboxImages))
	mux.HandleFunc("GET /api/v1/repos/{id}/environment", s.Auth.Require(auth.RoleMember, s.getEnvironment))
	mux.HandleFunc("PUT /api/v1/repos/{id}/environment", s.Auth.Require(auth.RoleAdmin, s.putEnvironment))
	mux.HandleFunc("POST /api/v1/repos/{id}/test-setup", s.Auth.Require(auth.RoleAdmin, s.testSetup))
}

// maxImages bounds the list of allowed images.
const maxImages = 50

type sandboxImages struct {
	Default string   `json:"default"` // always allowed
	Images  []string `json:"images"`
}

func (s *Server) sandboxImages(ctx context.Context) (sandboxImages, error) {
	out := sandboxImages{Images: []string{}}
	if s.Tasks != nil {
		out.Default = s.Tasks.Cfg.Image
	}
	v, err := s.Store.GetSetting(ctx, store.SettingSandboxImages)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(v), &out.Images)
	}
	return out, err
}

func (s *Server) getSandboxImages(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	images, err := s.sandboxImages(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, images)
}

// putSandboxImages replaces the list. An image that a repository uses can't
// be taken off it.
func (s *Server) putSandboxImages(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Images []string `json:"images"`
	}
	if !decode(w, r, &in) {
		return
	}
	images := []string{}
	for _, i := range in.Images {
		i = strings.TrimSpace(i)
		if !tasks.ValidImage(i) {
			badRequest(w, fmt.Sprintf("%q is not the name of an image, such as registry.example.com/zenith-java:1.2", i))
			return
		}
		if !slices.Contains(images, i) {
			images = append(images, i)
		}
	}
	if len(images) > maxImages {
		badRequest(w, fmt.Sprintf("at most %d images", maxImages))
		return
	}
	ctx := r.Context()
	repos, err := s.Store.ListRepos(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	for _, repo := range repos {
		if i := repo.Environment.Image; i != "" && !slices.Contains(images, i) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": repo.Path + " uses " + i + ": give it another image first"})
			return
		}
	}
	data, _ := json.Marshal(images)
	if err := s.Store.SetSetting(ctx, store.SettingSandboxImages, string(data)); err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "sandbox_images.update", "", map[string]any{"images": images})
	s.getSandboxImages(w, r, sess)
}

func (s *Server) repoFor(w http.ResponseWriter, r *http.Request) (store.Repo, bool) {
	repo, err := s.Store.GetRepo(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "repository")
		return repo, false
	}
	if err != nil {
		s.serverError(w, err)
		return repo, false
	}
	return repo, true
}

func (s *Server) writeEnvironment(w http.ResponseWriter, repo store.Repo) {
	type variable struct {
		store.RepoVariable
		SecretSet *bool `json:"secret_set,omitempty"`
	}
	vars := make([]variable, 0, len(repo.Environment.Variables))
	for _, v := range repo.Environment.Variables {
		out := variable{RepoVariable: v}
		if v.SecretEnv != "" {
			out.SecretSet = new(s.getenv(v.SecretEnv) != "")
		}
		vars = append(vars, out)
	}
	writeJSON(w, http.StatusOK, map[string]any{"image": repo.Environment.Image, "setup_script": repo.Environment.SetupScript, "variables": vars})
}

func (s *Server) getEnvironment(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	if repo, ok := s.repoFor(w, r); ok {
		s.writeEnvironment(w, repo)
	}
}

func (s *Server) putEnvironment(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	repo, ok := s.repoFor(w, r)
	if !ok {
		return
	}
	var in store.RepoEnvironment
	if !decode(w, r, &in) {
		return
	}
	in.Image = strings.TrimSpace(in.Image)
	in.SetupScript = strings.ReplaceAll(in.SetupScript, "\r\n", "\n")
	if strings.TrimSpace(in.SetupScript) == "" {
		in.SetupScript = ""
	}
	names := []string{}
	for i, v := range in.Variables {
		in.Variables[i].Name, in.Variables[i].SecretEnv = strings.TrimSpace(v.Name), strings.TrimSpace(v.SecretEnv)
		names = append(names, in.Variables[i].Name)
	}
	ctx := r.Context()
	images, err := s.sandboxImages(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	if err := tasks.CheckEnvironment(in, images.Images, s.getenv); err != nil {
		badRequest(w, err.Error())
		return
	}
	hadScript := repo.Environment.SetupScript != ""
	scriptChanged := repo.Environment.SetupScript != in.SetupScript
	if repo, err = s.Store.SetRepoEnvironment(ctx, repo.ID, in); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "repository")
			return
		}
		s.serverError(w, err)
		return
	}
	if hadScript && in.SetupScript == "" && s.Tasks != nil {
		s.Tasks.DropCache(repo.ID)
	}
	// Not the values: someone may have put a secret in a plain one.
	_ = s.Store.Audit(ctx, sess.Email, "repo.environment", repo.ID, map[string]any{"path": repo.Path, "image": in.Image, "script_changed": scriptChanged, "variables": names})
	s.writeEnvironment(w, repo)
}

// testSetup queues a task that prepares the saved environment on the default
// branch, from scratch.
func (s *Server) testSetup(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	repo, ok := s.repoFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	t, err := s.Store.CreateTask(ctx, store.Task{RepoID: repo.ID, HostID: repo.HostID, RepoPath: repo.Path, BaseBranch: repo.DefaultBranch,
		Kind: store.KindSetup, Prompt: "Test the setup of " + repo.Path, CreatedBy: sess.Email})
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, "task.create", t.ID, map[string]any{"repo": repo.Path, "base_branch": t.BaseBranch, "kind": t.Kind})
	if s.Tasks != nil {
		s.Tasks.Wake()
	}
	writeJSON(w, http.StatusCreated, t)
}

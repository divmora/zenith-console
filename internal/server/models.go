package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/ee/license"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
	"github.com/divmora/zenith-console/internal/tasks"
)

func (s *Server) registerModels(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/models", s.Auth.RequireScope(store.ScopeRead, auth.RoleMember, s.listModels))
	mux.HandleFunc("PUT /api/v1/models/{name}", s.Auth.Require(auth.RoleAdmin, s.putModel))
	mux.HandleFunc("DELETE /api/v1/models/{name}", s.Auth.Require(auth.RoleAdmin, s.deleteModel))
	mux.HandleFunc("PUT /api/v1/models", s.Auth.Require(auth.RoleAdmin, s.putModelChoice))
	mux.HandleFunc("PUT /api/v1/review", s.Auth.Require(auth.RoleAdmin, s.putReview))
	mux.HandleFunc("GET /api/v1/usage", s.Auth.Require(auth.RoleMember, s.usage))
	mux.HandleFunc("PUT /api/v1/budgets", s.Auth.Require(auth.RoleAdmin, s.putBudgets))
}

func (s *Server) models() *models.Service {
	if s.Models != nil {
		return s.Models
	}
	return &models.Service{Store: s.Store, Getenv: s.getenv}
}

type modelView struct {
	store.ModelProfile
	KeySet bool `json:"key_set"`
}

func (s *Server) listModels(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	ms := s.models()
	profiles, err := s.Store.ListModelProfiles(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	c, err := ms.Choice(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	rv, err := s.reviewView(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	out := make([]modelView, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, modelView{p, ms.KeySet(p)})
	}
	if c.Fallback == nil {
		c.Fallback = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profiles": out, "default": c.Default, "fallback": c.Fallback, "providers": models.Providers,
		"legacy_default": ms.LegacySpec, "key_prefix": models.ModelKeyPrefix, "review": rv,
	})
}

func (s *Server) putModel(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var in struct {
		Provider    string  `json:"provider"`
		Model       string  `json:"model"`
		APIKeyEnv   string  `json:"api_key_env"`
		APIKey      string  `json:"api_key"`
		BaseURL     string  `json:"base_url"`
		Region      string  `json:"region"`
		InputPrice  float64 `json:"input_price"`
		OutputPrice float64 `json:"output_price"`
		// Left out or null = the input price.
		CachedInputPrice *float64 `json:"cached_input_price"`
		CacheWritePrice  *float64 `json:"cache_write_price"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.APIKey != "" {
		badRequest(w, "API keys are not stored in the console: put the key in an environment variable of the console and set api_key_env to its name")
		return
	}
	p := store.ModelProfile{Name: r.PathValue("name"), Provider: strings.TrimSpace(in.Provider), Model: strings.TrimSpace(in.Model),
		APIKeyEnv: strings.TrimSpace(in.APIKeyEnv), BaseURL: strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"),
		Region: strings.TrimSpace(in.Region), InputPrice: in.InputPrice, OutputPrice: in.OutputPrice,
		CachedInputPrice: in.CachedInputPrice, CacheWritePrice: in.CacheWritePrice, CreatedBy: sess.Email}
	if err := models.Validate(p); err != nil {
		badRequest(w, err.Error())
		return
	}
	ctx := r.Context()
	p, err := s.Store.PutModelProfile(ctx, p)
	if err != nil {
		s.serverError(w, err)
		return
	}
	// The first profile becomes the default.
	ms := s.models()
	if c, err := ms.Choice(ctx); err == nil && c.Default == "" {
		_ = ms.SetChoice(ctx, models.Choice{Default: p.Name})
	}
	_ = s.Store.Audit(ctx, sess.Email, "model.put", p.Name, map[string]any{"spec": p.Spec(), "api_key_env": p.APIKeyEnv, "base_url": p.BaseURL})
	writeJSON(w, http.StatusOK, modelView{p, ms.KeySet(p)})
}

func (s *Server) deleteModel(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	name := r.PathValue("name")
	c, err := s.models().Choice(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	if c.Default == name || containsStr(c.Fallback, name) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "it is the default or a fallback: change those first"})
		return
	}
	if rv, err := s.models().Review(ctx); err != nil {
		s.serverError(w, err)
		return
	} else if rv.Model == name {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "it reviews the changes: choose another model for that first"})
		return
	}
	switch err := s.Store.DeleteModelProfile(ctx, name); {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "model")
	case err != nil:
		s.serverError(w, err)
	default:
		_ = s.Store.Audit(ctx, sess.Email, "model.delete", name, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) putModelChoice(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var c models.Choice
	if !decode(w, r, &c) {
		return
	}
	if err := s.models().SetChoice(r.Context(), c); err != nil {
		badRequest(w, err.Error())
		return
	}
	_ = s.Store.Audit(r.Context(), sess.Email, "model.choice", c.Default, map[string]any{"fallback": c.Fallback})
	writeJSON(w, http.StatusOK, c)
}

// reviewView is the review setting, with the models (Conflicts) whose tasks
// the chosen review model can't review.
type reviewView struct {
	models.ReviewChoice
	Conflicts []string `json:"conflicts"`
}

func (s *Server) reviewView(ctx context.Context) (reviewView, error) {
	c, err := s.models().Review(ctx)
	if err != nil {
		return reviewView{}, err
	}
	conflicts, err := s.models().ReviewConflicts(ctx, c)
	return reviewView{c, conflicts}, err
}

func (s *Server) putReview(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var c models.ReviewChoice
	if !decode(w, r, &c) {
		return
	}
	if err := s.models().SetReview(r.Context(), c); err != nil {
		badRequest(w, err.Error())
		return
	}
	_ = s.Store.Audit(r.Context(), sess.Email, "review.put", c.Model, map[string]any{"off": c.Off})
	v, err := s.reviewView(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// usage sums token use and cost per repository over the last ?days (1 =
// today, UTC), with the budgets and today's use against them.
func (s *Server) usage(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	ctx := r.Context()
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 366 {
			badRequest(w, "days must be 1 to 366")
			return
		}
		days = n
	}
	today := tasks.Today(time.Now())
	since := today.AddDate(0, 0, -(days - 1))
	repos, err := s.Store.UsageByRepo(ctx, since)
	if err != nil {
		s.serverError(w, err)
		return
	}
	b, err := tasks.LoadBudgets(ctx, s.Store)
	if err != nil {
		s.serverError(w, err)
		return
	}
	usedToday, err := s.Store.TokensUsed(ctx, today, "")
	if err != nil {
		s.serverError(w, err)
		return
	}
	todayByRepo, err := s.Store.UsageByRepo(ctx, today)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"since": since, "days": days, "repos": repos,
		"budgets": map[string]any{
			"daily_token_budget": b.DailyTokens, "repo_daily_token_budget": b.RepoDailyTokens,
			"licensed": s.License.Has(license.Budgets), "used_today": usedToday, "today_by_repo": todayByRepo,
		},
	})
}

func (s *Server) putBudgets(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if err := s.License.Require(license.Budgets); err != nil {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": err.Error(), "feature": string(license.Budgets)})
		return
	}
	var b tasks.Budgets
	if !decode(w, r, &b) {
		return
	}
	if err := tasks.SaveBudgets(r.Context(), s.Store, b); err != nil {
		badRequest(w, err.Error())
		return
	}
	_ = s.Store.Audit(r.Context(), sess.Email, "budgets.put", "console", map[string]any{"daily": b.DailyTokens, "repo_daily": b.RepoDailyTokens})
	writeJSON(w, http.StatusOK, b)
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

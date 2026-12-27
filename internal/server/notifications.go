package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/divmora/zenith-console/internal/auth"
	"github.com/divmora/zenith-console/internal/notify"
	"github.com/divmora/zenith-console/internal/store"
)

const (
	maxChannels     = 100
	maxChannelRepos = 200
)

// registerNotifications adds the routes for notifications. They are for
// signed-in people only.
func (s *Server) registerNotifications(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/notifications", s.Auth.Require(auth.RoleMember, s.getNotifications))
	mux.HandleFunc("PUT /api/v1/notifications", s.Auth.Require(auth.RoleMember, s.putNotifications))
	mux.HandleFunc("POST /api/v1/notifications/test", s.Auth.Require(auth.RoleMember, s.testNotifications))
	mux.HandleFunc("GET /api/v1/notification-channels", s.Auth.Require(auth.RoleAdmin, s.listChannels))
	mux.HandleFunc("POST /api/v1/notification-channels", s.Auth.Require(auth.RoleAdmin, s.putChannel))
	mux.HandleFunc("PUT /api/v1/notification-channels/{id}", s.Auth.Require(auth.RoleAdmin, s.putChannel))
	mux.HandleFunc("DELETE /api/v1/notification-channels/{id}", s.Auth.Require(auth.RoleAdmin, s.deleteChannel))
	mux.HandleFunc("POST /api/v1/notification-channels/{id}/test", s.Auth.Require(auth.RoleAdmin, s.testChannel))
	mux.HandleFunc("GET /api/v1/notification-deliveries", s.Auth.Require(auth.RoleAdmin, s.listDeliveries))
	mux.HandleFunc("POST /api/v1/notification-deliveries/{id}/retry", s.Auth.Require(auth.RoleAdmin, s.retryDelivery))
}

// checkNotices checks and tidies what someone chose to hear about; it answers
// the request when something is wrong.
func checkNotices(w http.ResponseWriter, n *store.Notices) bool {
	if slices.ContainsFunc(n.Events, func(e string) bool { return !slices.Contains(store.TaskEvents, e) }) {
		badRequest(w, "events must be some of "+strings.Join(store.TaskEvents, ", "))
		return false
	}
	if n.Summary != "" && n.Summary != store.SummaryDaily && n.Summary != store.SummaryWeekly {
		badRequest(w, "summary must be daily, weekly or empty")
		return false
	}
	slices.Sort(n.Events)
	n.Events = slices.Compact(n.Events)
	return true
}

// ---- a person's own ----

type myNotifications struct {
	store.Subscriber
	Email string `json:"email"`
	// Problem is why the person can't be notified ("" = they can).
	Problem string `json:"problem,omitempty"`
}

func (s *Server) viewMine(sub store.Subscriber, sess *store.Session) myNotifications {
	v := myNotifications{Subscriber: sub, Email: sess.Email}
	switch {
	case s.Notifier == nil || s.Notifier.Mail == nil:
		v.Problem = "Email is not set up on this console."
	case sess.Email == "" || !sess.Verified:
		v.Problem = "Your identity provider doesn't confirm that this email address is yours, so nothing is sent to it."
	}
	return v
}

func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	sub, err := s.Store.GetSubscriber(r.Context(), sess.Subject)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.serverError(w, err)
		return
	}
	if sub.Events == nil {
		sub.Events = []string{}
	}
	writeJSON(w, http.StatusOK, s.viewMine(sub, sess))
}

func (s *Server) putNotifications(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	var sub store.Subscriber
	if !decode(w, r, &sub) || !checkNotices(w, &sub.Notices) {
		return
	}
	sub.Subject, sub.Email, sub.Groups, sub.Verified = sess.Subject, sess.Email, sess.Groups, sess.Verified
	sub, err := s.Store.PutSubscriber(r.Context(), sub)
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), sess.Email, "notifications.update", sess.Email, map[string]any{"events": sub.Events, "summary": sub.Summary, "all_tasks": sub.AllTasks, "include_title": sub.IncludeTitle})
	writeJSON(w, http.StatusOK, s.viewMine(sub, sess))
}

func (s *Server) testNotifications(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	sub, err := s.Store.GetSubscriber(r.Context(), sess.Subject)
	if errors.Is(err, store.ErrNotFound) {
		badRequest(w, "save what you want to be notified of first")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	if v := s.viewMine(sub, sess); v.Problem != "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": v.Problem})
		return
	}
	s.sendTest(w, r, store.Notification{Subject: sub.Subject})
}

func (s *Server) sendTest(w http.ResponseWriter, r *http.Request, to store.Notification) {
	if s.Notifier == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "this console sends no notifications"})
		return
	}
	n, err := s.Notifier.Test(r.Context(), to)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"id": n.ID})
}

// ---- channels ----

type channelView struct {
	store.NotificationChannel
	// Problem is what keeps the channel from working ("" = nothing known).
	Problem string `json:"problem,omitempty"`
}

func (s *Server) viewChannel(c store.NotificationChannel) channelView {
	v := channelView{NotificationChannel: c}
	if err := notify.CheckChannel(c, s.getenv); err != nil {
		v.Problem = err.Error()
	}
	return v
}

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	list, err := s.Store.ListChannels(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	out := []channelView{}
	for _, c := range list {
		out = append(out, s.viewChannel(c))
	}
	writeJSON(w, http.StatusOK, out)
}

// channelOf loads the channel in the path.
func (s *Server) channelOf(w http.ResponseWriter, r *http.Request) (store.NotificationChannel, bool) {
	c, err := s.Store.GetChannel(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "channel")
		return c, false
	}
	if err != nil {
		s.serverError(w, err)
		return c, false
	}
	return c, true
}

// putChannel creates a channel, or replaces the one in the path.
func (s *Server) putChannel(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	ctx := r.Context()
	var old store.NotificationChannel
	if r.PathValue("id") != "" {
		var ok bool
		if old, ok = s.channelOf(w, r); !ok {
			return
		}
	}
	var in struct {
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		URLEnv    string   `json:"url_env"`
		SecretEnv string   `json:"secret_env"`
		RepoIDs   []string `json:"repo_ids"`
		store.Notices
	}
	if !decode(w, r, &in) || !checkNotices(w, &in.Notices) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	const names = " must be the name of a variable that starts with " + notify.EnvPrefix + " (capital letters, digits and underscores)"
	switch {
	case in.Name == "" || len(in.Name) > 100:
		badRequest(w, "name must be 1 to 100 characters")
		return
	case in.Kind != store.ChannelWebhook && in.Kind != store.ChannelSlack:
		badRequest(w, "kind must be webhook or slack")
		return
	case !notify.ValidEnv(in.URLEnv):
		badRequest(w, "url_env"+names)
		return
	case in.Kind == store.ChannelSlack && in.SecretEnv != "":
		badRequest(w, "a Slack channel has no secret: leave out secret_env")
		return
	case in.Kind == store.ChannelWebhook && (!notify.ValidEnv(in.SecretEnv) || in.SecretEnv == in.URLEnv):
		badRequest(w, "secret_env"+names+", other than url_env")
		return
	case len(in.RepoIDs) > maxChannelRepos:
		badRequest(w, fmt.Sprintf("at most %d repositories; leave repo_ids out for all of them", maxChannelRepos))
		return
	case in.RepoIDs != nil && len(in.RepoIDs) == 0 && len(old.RepoIDs) > 0:
		badRequest(w, "repo_ids is empty: name the repositories, or leave it out for all of them")
		return
	}
	slices.Sort(in.RepoIDs)
	in.RepoIDs = slices.Compact(in.RepoIDs)
	for _, id := range in.RepoIDs {
		_, err := s.Store.GetRepo(ctx, id)
		if errors.Is(err, store.ErrNotFound) && !slices.Contains(old.RepoIDs, id) {
			badRequest(w, "no such repository: "+id)
			return
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.serverError(w, err)
			return
		}
	}
	c := store.NotificationChannel{ID: old.ID, Name: in.Name, Kind: in.Kind, URLEnv: in.URLEnv, SecretEnv: in.SecretEnv, RepoIDs: in.RepoIDs, Notices: in.Notices, CreatedBy: sess.Email}
	if err := notify.CheckChannel(c, s.getenv); err != nil {
		badRequest(w, err.Error()+": set it and restart the console first")
		return
	}
	save, action, status := s.Store.UpdateChannel, "notification_channel.update", http.StatusOK
	if old.ID == "" {
		existing, err := s.Store.ListChannels(ctx)
		if err != nil {
			s.serverError(w, err)
			return
		}
		if len(existing) >= maxChannels {
			badRequest(w, fmt.Sprintf("there can be at most %d channels", maxChannels))
			return
		}
		save, action, status = s.Store.CreateChannel, "notification_channel.create", http.StatusCreated
	}
	c, err := save(ctx, c)
	if errors.Is(err, store.ErrNotFound) {
		notFound(w, "channel")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(ctx, sess.Email, action, c.ID, map[string]any{"name": c.Name, "kind": c.Kind, "url_env": c.URLEnv, "events": c.Events, "summary": c.Summary, "repo_ids": c.RepoIDs, "include_title": c.IncludeTitle})
	writeJSON(w, status, s.viewChannel(c))
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	c, ok := s.channelOf(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteChannel(r.Context(), c.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.serverError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), sess.Email, "notification_channel.delete", c.ID, map[string]any{"name": c.Name})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testChannel(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	if c, ok := s.channelOf(w, r); ok {
		s.sendTest(w, r, store.Notification{ChannelID: c.ID})
	}
}

// ---- deliveries ----

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request, _ *store.Session) {
	q := r.URL.Query()
	status, limit := q.Get("status"), 50
	if status != "" && !slices.Contains([]string{store.NotificationQueued, store.NotificationSent, store.NotificationFailed}, status) {
		badRequest(w, "status must be queued, sent or failed")
		return
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			badRequest(w, "limit must be 1 to 200")
			return
		}
		limit = n
	}
	list, err := s.Store.ListNotifications(r.Context(), status, limit)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) retryDelivery(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	id := r.PathValue("id")
	switch err := s.Store.RetryNotification(r.Context(), id); {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "delivery")
	case errors.Is(err, store.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "only a failed delivery can be sent again"})
	case err != nil:
		s.serverError(w, err)
	default:
		s.Notifier.Wake()
		_ = s.Store.Audit(r.Context(), sess.Email, "notification.retry", id, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

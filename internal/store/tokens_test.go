package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
	"github.com/google/uuid"
)

func TestAPITokens(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			repo := uuid.NewString()
			mine, err := s.CreateToken(ctx, []byte("h1"), APIToken{Name: "laptop", Subject: "s1", Email: "a@example.com", Groups: []string{"eng"},
				Verified: true, Scopes: []string{ScopeRead}, RepoIDs: []string{repo}, CreatedBy: "a@example.com", ExpiresAt: base.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			setClock(base.Add(time.Minute))
			svc, err := s.CreateToken(ctx, []byte("h2"), APIToken{Name: "ci", Service: true, Scopes: Scopes, CreatedBy: "a@example.com", ExpiresAt: base.Add(24 * time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.GetToken(ctx, []byte("h1"))
			if err != nil || got.ID != mine.ID || got.Name != "laptop" || got.Subject != "s1" || len(got.Groups) != 1 || !got.Verified ||
				got.LastUsedAt != nil || !got.CreatedAt.Equal(base) || !got.ExpiresAt.Equal(base.Add(time.Hour)) || !got.Allows(repo) || got.Allows(uuid.NewString()) || got.Allows("") {
				t.Errorf("GetToken = %+v, %v", got, err)
			}
			if _, err := s.GetToken(ctx, []byte("h3")); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown token: %v", err)
			}
			if err := s.TouchToken(ctx, mine.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.UpdateTokenOwner(ctx, "s1", "new@example.com", nil, false); err != nil {
				t.Fatal(err)
			}
			got, _ = s.GetToken(ctx, []byte("h1"))
			if got.LastUsedAt == nil || !got.LastUsedAt.Equal(base.Add(time.Minute)) || got.Email != "new@example.com" || len(got.Groups) != 0 || got.Verified {
				t.Errorf("after use and a sign-in: %+v", got)
			}
			// A service token has no subject and belongs to nobody.
			if err := s.UpdateTokenOwner(ctx, "", "x@example.com", nil, true); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetToken(ctx, []byte("h2")); got.Email != "" || !got.Service || len(got.Scopes) != len(Scopes) || !got.Allows(repo) {
				t.Errorf("service token = %+v", got)
			}

			setClock(base.Add(time.Hour))
			if _, err := s.GetToken(ctx, []byte("h1")); !errors.Is(err, ErrNotFound) {
				t.Errorf("an expired token must not be returned: %v", err)
			}
			if l, err := s.ListTokens(ctx); err != nil || len(l) != 2 || l[0].ID != svc.ID {
				t.Errorf("ListTokens = %+v, %v", l, err)
			}
			if err := s.DeleteToken(ctx, svc.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetToken(ctx, []byte("h2")); !errors.Is(err, ErrNotFound) {
				t.Errorf("revoked token: %v", err)
			}
			for _, id := range []string{svc.ID, "not-a-uuid"} {
				if err := s.DeleteToken(ctx, id); !errors.Is(err, ErrNotFound) {
					t.Errorf("delete %s: %v", id, err)
				}
			}

			// The audit log names the token behind an action.
			if err := s.Audit(WithAuditToken(ctx, mine), "a@example.com", "task.create", "t", map[string]any{"repo": "a/b"}); err != nil {
				t.Fatal(err)
			}
			if l, _ := s.ListAudit(ctx, 1); len(l) != 1 || l[0].Details["api_token"] != "laptop" || l[0].Details["api_token_id"] != mine.ID || l[0].Details["repo"] != "a/b" {
				t.Errorf("audit = %+v", l)
			}
		})
	}
}

func TestListsOfSomeRepositories(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, _ := open(t)
			h, err := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "g", BaseURL: "https://github.com", TokenEnv: "T"})
			if err != nil {
				t.Fatal(err)
			}
			var repos []Repo
			for _, p := range []string{"o/a", "o/b"} {
				r, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: p, DefaultBranch: "main"})
				if err != nil {
					t.Fatal(err)
				}
				repos = append(repos, r)
				tk, err := s.CreateTask(ctx, Task{RepoID: r.ID, HostID: h.ID, RepoPath: p, BaseBranch: "main", Kind: KindScan})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.SaveFindings(ctx, Scan{RepoID: r.ID, TaskID: tk.ID, BaseBranch: "main"}, []protocol.Finding{{Fingerprint: "f", Title: "x", Severity: "high", Category: "bug"}}); err != nil {
					t.Fatal(err)
				}
			}
			if l, err := s.ListTasks(ctx, 10, 0, repos[1].ID); err != nil || len(l) != 1 || l[0].RepoID != repos[1].ID {
				t.Errorf("tasks = %+v, %v", l, err)
			}
			if l, n, err := s.ListFindings(ctx, FindingFilter{RepoIDs: []string{repos[1].ID}}); err != nil || n != 1 || len(l) != 1 || l[0].RepoID != repos[1].ID {
				t.Errorf("findings = %+v, %d, %v", l, n, err)
			}
			if l, n, err := s.ListFindings(ctx, FindingFilter{RepoID: repos[0].ID, RepoIDs: []string{repos[1].ID}}); err != nil || n != 0 || len(l) != 0 {
				t.Errorf("findings of another repository = %+v, %d, %v", l, n, err)
			}
		})
	}
}

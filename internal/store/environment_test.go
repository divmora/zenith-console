package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestRepoEnvironmentContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(now)
			h, _ := s.CreateHost(ctx, Host{Platform: PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", TokenEnv: "T"})
			php, err := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "acme/php", DefaultBranch: "main"})
			if err != nil {
				t.Fatal(err)
			}
			goRepo, _ := s.CreateRepo(ctx, Repo{HostID: h.ID, Path: "acme/go", DefaultBranch: "main"})
			if !reflect.DeepEqual(php.Environment, RepoEnvironment{}) {
				t.Errorf("a new repository has %+v", php.Environment)
			}
			env := RepoEnvironment{Image: "zenith-php:1", SetupScript: "composer install\n", Variables: []RepoVariable{
				{Name: "A", Value: "it's \"1\""}, {Name: "B", SecretEnv: "ZENITH_REPO_SECRET_B", Agent: true}}}
			if got, err := s.SetRepoEnvironment(ctx, php.ID, env); err != nil || !reflect.DeepEqual(got.Environment, env) || got.Path != php.Path {
				t.Errorf("SetRepoEnvironment = %+v, %v", got, err)
			}
			// The options and the environment don't overwrite each other.
			if _, err := s.UpdateRepo(ctx, php.ID, RepoSettings{FixCI: true}); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.GetRepo(ctx, php.ID); !reflect.DeepEqual(got.Environment, env) || !got.FixCI {
				t.Errorf("GetRepo = %+v", got)
			}
			if _, err := s.SetRepoEnvironment(ctx, "00000000-0000-0000-0000-000000000000", env); !errors.Is(err, ErrNotFound) {
				t.Errorf("an unknown repository: %v", err)
			}

			// Each repository's tasks run in its own image.
			for i, x := range []struct {
				repo Repo
				kind string
				want string
			}{{php, "", "zenith-php:1"}, {goRepo, "", "zenith:default"}, {php, KindSetup, "zenith-php:1"}} {
				setClock(now.Add(time.Duration(i) * time.Minute))
				tk, err := s.CreateTask(ctx, Task{RepoID: x.repo.ID, HostID: h.ID, RepoPath: x.repo.Path, BaseBranch: "main", Kind: x.kind, CreatedBy: "dev"})
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.ClaimTask(ctx, "r", "zenith:default", 0)
				if err != nil || got == nil || got.ID != tk.ID || got.Image != x.want {
					t.Errorf("%s: claimed %+v, %v; want image %s", x.repo.Path, got, err, x.want)
				}
				if err := s.FinishTask(ctx, tk.ID, Finish{Status: TaskDone}); err != nil {
					t.Fatal(err)
				}
			}
			// Trying a setup is not work done.
			use, _ := s.UsageByRepo(ctx, now)
			days, _ := s.DailyStats(ctx, now)
			if len(use) != 2 || use[0].Tasks != 1 || use[1].Tasks != 1 || len(days) != 1 || days[0].Done != 2 {
				t.Errorf("usage = %+v, days = %+v", use, days)
			}
		})
	}
}

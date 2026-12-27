package executor

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCloneScript runs the clone step with the real git against a local
// remote: 30 commits on main, one more on a branch of its own.
func TestCloneScript(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_COUNT=0",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	git := func(dir string, args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(dir string, args ...string) string {
		t.Helper()
		out, err := git(dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return out
	}
	remote := t.TempDir()
	must(remote, "init", "--quiet", "--initial-branch=main")
	for i := range 30 {
		must(remote, "commit", "--quiet", "--allow-empty", "-m", fmt.Sprintf("c%d", i))
	}
	must(remote, "switch", "--quiet", "--create", "other", "main~3")
	must(remote, "commit", "--quiet", "--allow-empty", "-m", "off main")
	at := func(rev string) string { return must(remote, "rev-parse", rev) }

	for name, c := range map[string]struct {
		depth   int
		commit  string
		commits string // in the clone afterwards
		has     bool   // the clone can check the commit out
	}{
		"all history":             {0, at("main~25"), "30", true},
		"only the tip":            {2, "", "2", true},
		"the commit is there":     {2, at("main~1"), "2", true},
		"a little further back":   {2, at("main~10"), "20", true},
		"far back":                {2, at("main~25"), "30", true},
		"not on the branch":       {2, at("other"), "30", false},
		"off the branch, shorter": {50, at("other"), "30", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "repo")
			args, err := cloneArgs(Job{CloneURL: "file://" + remote, BaseBranch: "main", Depth: c.depth, Commit: c.commit}, dir)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", args...)
			cmd.Env = env
			if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
				t.Fatalf("clone: %v\n%s", err, out)
			}
			if n := must(dir, "rev-list", "--count", "HEAD"); n != c.commits {
				t.Errorf("commits = %s, want %s", n, c.commits)
			}
			if c.commit != "" {
				if out, err := git(dir, "checkout", "--quiet", "--detach", c.commit); (err == nil) != c.has {
					t.Errorf("checkout: %v %s", err, out)
				}
			}
		})
	}

	// A pull request's branch, with the one it merges into: main went on
	// for 3 commits.
	for name, c := range map[string]struct {
		depth  int
		into   string
		commit string
		meet   bool // the clone has the commit the branches have in common
	}{
		"all history":      {0, "main", "", true},
		"shallow":          {50, "main", "", true},
		"needs deepening":  {1, "main", "", true},
		"an older commit":  {1, "main", at("other~9"), true},
		"no longer there":  {1, "deleted", at("other~9"), false},
		"gone, no history": {0, "deleted", "", false},
	} {
		t.Run("into: "+name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "repo")
			args, err := cloneArgs(Job{CloneURL: "file://" + remote, BaseBranch: "other", Into: c.into, Depth: c.depth, Commit: c.commit}, dir)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", args...)
			cmd.Env = env
			if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
				t.Fatalf("clone: %v\n%s", err, out)
			}
			if b := must(dir, "rev-parse", "--abbrev-ref", "HEAD"); b != "other" {
				t.Errorf("checked out %s", b)
			}
			if out, err := git(dir, "merge-base", "HEAD", "refs/remotes/origin/"+c.into); (err == nil) != c.meet || c.meet && out != at("main~3") {
				t.Errorf("merge base: %v %s", err, out)
			}
			if c.commit != "" {
				must(dir, "merge-base", "--is-ancestor", c.commit, "HEAD")
			}
		})
	}

	args, _ := cloneArgs(Job{CloneURL: "file://" + remote, BaseBranch: "gone", Depth: 2}, filepath.Join(t.TempDir(), "repo"))
	cmd := exec.Command("sh", args...)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(lastLine(string(out)), "gone not found") {
		t.Errorf("missing branch: %v %s", err, out)
	}
	if _, err := cloneArgs(Job{BaseBranch: "main", Commit: "--upload-pack=evil"}, "x"); err == nil {
		t.Error("an unsafe commit must be refused")
	}
	if _, err := cloneArgs(Job{BaseBranch: "main", Into: "a:b"}, "x"); err == nil {
		t.Error("an unsafe branch must be refused")
	}
}

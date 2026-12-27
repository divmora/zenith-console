// Package executor runs zenith for one task in a sandbox.
//
// A sandbox lives for one step of a task: Prepare clones the repository
// into it (the clone sees the code host token), WriteFile and Git set it up
// (a checkpoint, a bundle, a checkout), Run starts zenith and streams what
// it writes, ReadFile, Diff and Bundle read results back out, and Close
// removes everything. The agent's sandbox never gets the host token; the
// publish sandbox passes it to `zenith publish` only.
package executor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/divmora/zenith-console/internal/egress"
)

// Job is one task for a sandbox.
type Job struct {
	ID         string // unique, used in container and volume names
	Image      string // the zenith image
	CloneURL   string // https://host/owner/name.git
	AuthHeader string // "Authorization: Basic ..." for the clone; "" for public repositories
	BaseBranch string // the branch to check out
	// Depth is how many commits of the branch's history to clone (0 = all).
	Depth int
	// Commit is a commit the task needs, such as the one a plan was made
	// at ("" = the branch's tip will do). A shallow clone that lacks it
	// fetches more of the branch. It stays missing when it is no longer on
	// the branch: using it is up to the caller.
	Commit string
	// Into is a second branch to fetch, as origin/<Into>, if it exists: the one
	// that the pull request of BaseBranch merges into.
	Into string
	// Setup: the job calls Setup or RestoreCache, so what they leave in the home
	// directory has to reach Run.
	Setup bool
	// Cache names the store of the job's prepared environment ("" = none).
	// Jobs with the same name share it.
	Cache string
	// SaveCache: the job may call SaveCache.
	SaveCache bool
}

// cloneScript clones the branch. It runs in one step, so fetching more
// history has the same environment (the host token, the proxy) as the
// clone. With a second branch, enough means that the two meet: zenith tells the
// agent what a pull request changed. Only branches are ever fetched, never the commit by its SHA: a
// host still serves commits that were force-pushed away.
const cloneScript = `set -e
url=$1 branch=$2 depth=$3 commit=$4 dir=$5 into=$6
if [ "$depth" -eq 0 ]; then
	git clone --quiet --no-tags --single-branch --branch "$branch" -- "$url" "$dir"
else
	git clone --quiet --no-tags --single-branch --depth "$depth" --branch "$branch" -- "$url" "$dir"
fi
[ -n "$commit$into" ] || exit 0
cd "$dir"
shallow() { [ "$(git rev-parse --is-shallow-repository)" = true ]; }
get() { git fetch --quiet --no-tags "$@" origin "$branch" ${into:+"+refs/heads/$into:refs/remotes/origin/$into"}; }
if [ -n "$into" ]; then
	if shallow; then set -- --depth "$depth"; else set --; fi
	get "$@" 2>/dev/null || into=
fi
enough() {
	shallow || return 0
	[ -z "$commit" ] || git merge-base --is-ancestor "$commit" HEAD 2>/dev/null || return 1
	[ -z "$into" ] || git merge-base HEAD "refs/remotes/origin/$into" >/dev/null
}
enough || get --depth "$((depth * 10))"
enough || get --unshallow
`

// cloneArgs are the arguments for sh that clone the job's repository into
// dir.
func cloneArgs(job Job, dir string) ([]string, error) {
	if err := safeRef(job.BaseBranch); err != nil {
		return nil, err
	}
	for _, ref := range []string{job.Commit, job.Into} {
		if ref == "" {
			continue
		}
		if err := safeRef(ref); err != nil {
			return nil, err
		}
	}
	return []string{"-c", cloneScript, "clone", job.CloneURL, job.BaseBranch, strconv.Itoa(max(job.Depth, 0)), job.Commit, dir, job.Into}, nil
}

// Egress limits what sandboxes reach to an allowlist. Each sandbox then gets
// a proxy of its own (`zenith-console egress-proxy`, which sees no secret but
// an upstream proxy's login) and no other way out.
type Egress struct {
	Allow egress.Allowlist
	// Image has the zenith-console binary: the console's own image.
	Image string
	// Lifetime ends a proxy whose console stopped before removing it.
	Lifetime time.Duration
}

// check refuses a job whose code host isn't allowed, with a clearer message
// than the clone's.
func (e *Egress) check(job Job) error {
	u, err := url.Parse(job.CloneURL)
	if err != nil {
		return &RunError{Step: "egress allowlist", Message: "the clone URL is not valid"}
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	if !e.Allow.Allows(u.Hostname(), port) {
		return &RunError{Step: "egress allowlist", Message: fmt.Sprintf("the code host %s is not in the allowlist, so the repository can't be cloned", u.Host)}
	}
	return nil
}

// proxyEnv is the egress proxy's own environment; extra holds the variables
// of the proxy it goes through, if any.
func (e *Egress) proxyEnv(extra map[string]string) map[string]string {
	env := map[string]string{egress.EnvAllow: e.Allow.String()}
	if e.Lifetime > 0 {
		env[egress.EnvLifetime] = e.Lifetime.String()
	}
	maps.Copy(env, extra)
	return env
}

// sandboxProxy is the environment that points the sandbox's programs at its
// egress proxy on host. It replaces any other proxy variables.
func sandboxProxy(host string) map[string]string {
	proxy := "http://" + net.JoinHostPort(host, egress.Port)
	local := "localhost,127.0.0.1,::1"
	return map[string]string{"HTTP_PROXY": proxy, "HTTPS_PROXY": proxy, "NO_PROXY": local,
		"http_proxy": proxy, "https_proxy": proxy, "no_proxy": local}
}

// Executor creates sandboxes.
type Executor interface {
	Name() string
	// Prepare creates the sandbox and clones the repository into it.
	Prepare(ctx context.Context, job Job) (Sandbox, error)
}

// Sandbox is one task's isolated workspace. The repository is at
// Workspace; files written with WriteFile sit next to it in /workspace.
type Sandbox interface {
	// WriteFile writes /workspace/<name> (outside the repository).
	WriteFile(ctx context.Context, name string, data []byte) error
	// ReadFile reads /workspace/<name>, failing beyond max bytes.
	ReadFile(ctx context.Context, name string, max int) ([]byte, error)
	// Git runs git in the repository without network access and returns
	// its output.
	Git(ctx context.Context, args ...string) (string, error)
	// Setup runs script with bash in the repository, with env and network access but
	// without zenith's. What it leaves in the repository and the home directory
	// stays; changes to tracked files are undone and new files are hidden from
	// git, so they don't end up in the agent's commit. Needs Job.Setup.
	Setup(ctx context.Context, script string, env map[string]string) (SetupResult, error)
	// RestoreCache puts back what Setup left when the environment was saved
	// under key. It reports false when there is none.
	RestoreCache(ctx context.Context, key string) (bool, error)
	// SaveCache keeps what Setup left under key, and drops the cache's other
	// keys. Call it before Run: the agent must not get to change it.
	SaveCache(ctx context.Context, key string) error
	// Run runs zenith with args and env (values never appear in a command
	// line) and calls onLine with each line it writes to stdout. It
	// returns zenith's exit code and the end of its stderr.
	Run(ctx context.Context, args []string, env map[string]string, onLine func([]byte)) (exitCode int, logs string, err error)
	// Diff returns `git diff base..commit`, cut at max bytes.
	Diff(ctx context.Context, base, commit string, max int) (diff string, truncated bool, err error)
	// Bundle returns a git bundle of branch with base excluded, or an
	// error when it is larger than max bytes.
	Bundle(ctx context.Context, branch, base string, max int) ([]byte, error)
	// Close removes the sandbox. It is safe to call more than once.
	Close(ctx context.Context) error
}

// ErrTooLarge is returned by Bundle when the bundle exceeds the limit.
var ErrTooLarge = errors.New("executor: too large")

// RunError is a sandbox step that failed (not zenith's own exit code).
type RunError struct {
	Step    string
	Message string
}

func (e *RunError) Error() string { return e.Step + ": " + e.Message }

// tail keeps the last n bytes written to it.
type tail struct {
	mu  sync.Mutex
	n   int
	buf []byte
	cut bool // the start is missing
}

func newTail(n int) *tail { return &tail{n: n} }

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.n {
		t.buf, t.cut = append([]byte(nil), t.buf[len(t.buf)-t.n:]...), true
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// lastLine returns the last non-empty line of s, for error messages.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return "no output"
}

// redact removes secret values from text that may be shown to people.
func redact(s string, secrets ...string) string {
	for _, v := range secrets {
		if len(v) >= 8 {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return s
}

// redactEnv removes the values of env that carry a password (a proxy URL
// such as http://user:password@proxy:3128) from text shown to people.
func redactEnv(s string, env map[string]string) string {
	for _, v := range env {
		if strings.Contains(v, "@") {
			s = redact(s, v)
		}
	}
	return s
}

var fileName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// SafeName reports whether name can be a file in /workspace.
func SafeName(name string) error {
	if !fileName.MatchString(name) || name == "repo" {
		return fmt.Errorf("executor: unsafe file name %q", name)
	}
	return nil
}

// safeRef reports whether s can be passed to git as a ref or SHA without
// being read as an option.
func safeRef(s string) error {
	if s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t\n\\:~^?*[") || strings.Contains(s, "..") {
		return fmt.Errorf("executor: unsafe git ref %q", s)
	}
	return nil
}

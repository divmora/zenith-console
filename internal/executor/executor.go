// Package executor runs zenith for one task in a sandbox.
//
// A sandbox lives for one task: Prepare clones the repository into it
// (the only step that sees the code host token), Run starts `zenith run`
// with no host credentials and streams its events, Diff and Bundle read
// the result back out, and Close removes everything.
package executor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Job is one task for a sandbox.
type Job struct {
	ID         string // unique, used in container and volume names
	Image      string // the zenith image
	CloneURL   string // https://host/owner/name.git
	AuthHeader string // "Authorization: Basic ..." for the clone; "" for public repositories
	BaseBranch string
	// Args are zenith's arguments ("run", ...).
	Args []string
	// Env is passed to zenith (model credentials). Values never appear in
	// a command line.
	Env map[string]string
}

// Executor creates sandboxes.
type Executor interface {
	Name() string
	// Prepare creates the sandbox and clones the repository into it.
	Prepare(ctx context.Context, job Job) (Sandbox, error)
}

// Sandbox is one task's isolated workspace.
type Sandbox interface {
	// Run runs zenith and calls onLine with each line it writes to
	// stdout (one JSON event per line). It returns zenith's exit code and
	// the end of its stderr.
	Run(ctx context.Context, onLine func([]byte)) (exitCode int, logs string, err error)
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
}

func newTail(n int) *tail { return &tail{n: n} }

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.n {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.n:]...)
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

// safeRef reports whether s can be passed to git as a ref or SHA without
// being read as an option.
func safeRef(s string) error {
	if s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t\n\\:~^?*[") || strings.Contains(s, "..") {
		return fmt.Errorf("executor: unsafe git ref %q", s)
	}
	return nil
}

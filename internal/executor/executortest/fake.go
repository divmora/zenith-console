// Package executortest is a scripted executor for tests.
package executortest

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/divmora/zenith-console/internal/executor"
)

// Script is what one fake sandbox does.
type Script struct {
	// PrepareErr fails Prepare (for example a clone error).
	PrepareErr error
	// Lines are written as zenith's stdout, in order.
	Lines [][]byte
	// ExitCode is zenith's exit code.
	ExitCode int
	Logs     string
	RunErr   error
	// Block makes Run wait until its context ends (for cancel tests).
	Block bool
	// Zenith picks what a run of zenith does from its arguments (optional).
	Zenith func(args []string) Script
	// Started is closed when Run starts (optional).
	Started chan struct{}
	Diff    string
	Bundle  []byte
	// Files can be read with ReadFile (for example checkpoint.json).
	Files  map[string][]byte
	GitErr error
	// GitOut is what git prints.
	GitOut string
	// Setup is what the setup script does; Cached: there is a saved environment.
	Setup    executor.SetupResult
	SetupErr error
	Cached   bool
}

// SetupCall is one run of a setup script.
type SetupCall struct {
	JobID  string
	Script string
	Env    map[string]string
}

// Call is one zenith invocation.
type Call struct {
	JobID string
	Args  []string
	Env   map[string]string
	// Written are the files written before the call.
	Written map[string][]byte
	// Git are the git commands run before the call.
	Git [][]string
}

// Fake runs Scripts. Script picks the script for a job; it defaults to
// Default.
type Fake struct {
	Default Script
	Script  func(job executor.Job) Script

	mu     sync.Mutex
	Jobs   []executor.Job
	Calls  []Call
	Setups []SetupCall
	// Restored and Saved are the cache keys that were restored and saved.
	Restored, Saved []string
	Closed          int
}

// Name is the executor's name.
func (f *Fake) Name() string { return "fake" }

// Prepare records the job and returns a scripted sandbox.
func (f *Fake) Prepare(_ context.Context, job executor.Job) (executor.Sandbox, error) {
	f.mu.Lock()
	f.Jobs = append(f.Jobs, job)
	f.mu.Unlock()
	s := f.Default
	if f.Script != nil {
		s = f.Script(job)
	}
	if s.PrepareErr != nil {
		return nil, s.PrepareErr
	}
	return &sandbox{f: f, s: s, job: job, written: map[string][]byte{}}, nil
}

// JobsSeen returns the jobs prepared so far.
func (f *Fake) JobsSeen() []executor.Job {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]executor.Job(nil), f.Jobs...)
}

// CallsSeen returns the zenith invocations so far.
func (f *Fake) CallsSeen() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.Calls...)
}

// SetupsSeen returns the setup scripts run so far, and the cache keys saved.
func (f *Fake) SetupsSeen() (setups []SetupCall, restored, saved []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SetupCall(nil), f.Setups...), append([]string(nil), f.Restored...), append([]string(nil), f.Saved...)
}

// ClosedCount returns how many sandboxes were closed.
func (f *Fake) ClosedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Closed
}

type sandbox struct {
	f       *Fake
	s       Script
	job     executor.Job
	written map[string][]byte
	git     [][]string
	closed  bool
}

func (s *sandbox) WriteFile(_ context.Context, name string, data []byte) error {
	if err := executor.SafeName(name); err != nil {
		return err
	}
	s.written[name] = append([]byte(nil), data...)
	return nil
}

func (s *sandbox) ReadFile(_ context.Context, name string, limit int) ([]byte, error) {
	b, ok := s.s.Files[name]
	if !ok {
		return nil, errors.New("no such file " + name)
	}
	if len(b) > limit {
		return nil, executor.ErrTooLarge
	}
	return b, nil
}

func (s *sandbox) Git(_ context.Context, args ...string) (string, error) {
	s.git = append(s.git, args)
	return s.s.GitOut, s.s.GitErr
}

func (s *sandbox) Setup(ctx context.Context, script string, env map[string]string) (executor.SetupResult, error) {
	s.f.mu.Lock()
	s.f.Setups = append(s.f.Setups, SetupCall{JobID: s.job.ID, Script: script, Env: maps.Clone(env)})
	s.f.mu.Unlock()
	if errors.Is(s.s.SetupErr, context.DeadlineExceeded) {
		<-ctx.Done()
		return executor.SetupResult{}, ctx.Err()
	}
	return s.s.Setup, s.s.SetupErr
}

func (s *sandbox) RestoreCache(_ context.Context, key string) (bool, error) {
	if s.s.Cached {
		s.f.mu.Lock()
		s.f.Restored = append(s.f.Restored, key)
		s.f.mu.Unlock()
	}
	return s.s.Cached, nil
}

func (s *sandbox) SaveCache(_ context.Context, key string) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.Saved = append(s.f.Saved, key)
	return nil
}

func (s *sandbox) Run(ctx context.Context, args []string, env map[string]string, onLine func([]byte)) (int, string, error) {
	s.f.mu.Lock()
	s.f.Calls = append(s.f.Calls, Call{JobID: s.job.ID, Args: args, Env: maps.Clone(env), Written: maps.Clone(s.written), Git: s.git})
	s.f.mu.Unlock()
	sc := s.s
	if sc.Zenith != nil {
		sc = sc.Zenith(args)
	}
	if s.s.Started != nil {
		// Scripts are copied per sandbox but share the channel: close once.
		s.f.mu.Lock()
		select {
		case <-s.s.Started:
		default:
			close(s.s.Started)
		}
		s.f.mu.Unlock()
	}
	for _, l := range sc.Lines {
		onLine(l)
	}
	if sc.Block {
		<-ctx.Done()
		return 0, sc.Logs, ctx.Err()
	}
	return sc.ExitCode, sc.Logs, sc.RunErr
}

func (s *sandbox) Diff(_ context.Context, _, _ string, limit int) (string, bool, error) {
	if len(s.s.Diff) > limit {
		return s.s.Diff[:limit], true, nil
	}
	return s.s.Diff, false, nil
}

func (s *sandbox) Bundle(_ context.Context, _, _ string, limit int) ([]byte, error) {
	if len(s.s.Bundle) > limit {
		return nil, executor.ErrTooLarge
	}
	return s.s.Bundle, nil
}

func (s *sandbox) Close(context.Context) error {
	if !s.closed {
		s.closed = true
		s.f.mu.Lock()
		s.f.Closed++
		s.f.mu.Unlock()
	}
	return nil
}

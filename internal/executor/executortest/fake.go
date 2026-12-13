// Package executortest is a scripted executor for tests.
package executortest

import (
	"context"
	"sync"

	"github.com/divmora/zenith-console/internal/executor"
)

// Script is what one fake run does.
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
	// Started is closed when Run starts (optional).
	Started chan struct{}
	Diff    string
	Bundle  []byte
}

// Fake runs Scripts. Script picks the script for a job; it defaults to
// Default.
type Fake struct {
	Default Script
	Script  func(job executor.Job) Script

	mu     sync.Mutex
	Jobs   []executor.Job
	Closed int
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
	return &sandbox{f: f, s: s}, nil
}

// JobsSeen returns the jobs prepared so far.
func (f *Fake) JobsSeen() []executor.Job {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]executor.Job(nil), f.Jobs...)
}

// ClosedCount returns how many sandboxes were closed.
func (f *Fake) ClosedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Closed
}

type sandbox struct {
	f      *Fake
	s      Script
	closed bool
}

func (s *sandbox) Run(ctx context.Context, onLine func([]byte)) (int, string, error) {
	if s.s.Started != nil {
		close(s.s.Started)
	}
	for _, l := range s.s.Lines {
		onLine(l)
	}
	if s.s.Block {
		<-ctx.Done()
		return 0, s.s.Logs, ctx.Err()
	}
	return s.s.ExitCode, s.s.Logs, s.s.RunErr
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

package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Docker runs each task in containers that share a per-task volume.
//
//   - Prepare: `docker volume create`, then a short-lived container clones
//     the repository into the volume. Only this container gets the code host
//     token, through git's environment config (never in .git/config).
//   - Run: the zenith container, with the volume, no host token, all
//     capabilities dropped, no-new-privileges and CPU, memory and process
//     limits.
//   - Diff and Bundle: short-lived git containers on the volume.
//   - Close: removes the containers and the volume.
type Docker struct {
	Binary  string // docker CLI, default "docker"
	Network string // docker network ("" = default bridge)
	CPUs    string
	Memory  string
	PIDs    int
}

// Name is the executor's name.
func (d *Docker) Name() string { return "docker" }

var safeName = regexp.MustCompile(`[^a-zA-Z0-9_.-]`)

// Workspace is where the repository is cloned inside the sandbox.
const Workspace = "/workspace/repo"

type dockerSandbox struct {
	d      *Docker
	job    Job
	name   string // container and volume name
	volume string
	closed bool
}

func (d *Docker) bin() string {
	if d.Binary == "" {
		return "docker"
	}
	return d.Binary
}

// cmd builds a docker command. env holds values passed through the docker
// client's environment ("-e NAME" without a value in the arguments), so
// they never show in the process list.
func (d *Docker) cmd(ctx context.Context, env map[string]string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, d.bin(), args...)
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	for _, k := range []string{"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY"} {
		if v, ok := os.LookupEnv(k); ok {
			c.Env = append(c.Env, k+"="+v)
		}
	}
	for k, v := range env {
		c.Env = append(c.Env, k+"="+v)
	}
	c.WaitDelay = 10 * time.Second
	return c
}

func envFlags(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		out = append(out, "-e", k)
	}
	return out
}

// Prepare creates the volume and clones the repository into it.
func (d *Docker) Prepare(ctx context.Context, job Job) (Sandbox, error) {
	if err := safeRef(job.BaseBranch); err != nil {
		return nil, err
	}
	name := "zc-" + safeName.ReplaceAllString(job.ID, "-")
	s := &dockerSandbox{d: d, job: job, name: name, volume: name}
	if out, err := d.cmd(ctx, nil, "volume", "create", "--label", "zenith-console.task="+job.ID, s.volume).CombinedOutput(); err != nil {
		return nil, &RunError{Step: "create volume", Message: lastLine(string(out))}
	}
	env := map[string]string{"GIT_TERMINAL_PROMPT": "0"}
	n := 0
	setGit := func(k, v string) {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(n)], env["GIT_CONFIG_VALUE_"+strconv.Itoa(n)] = k, v
		n++
	}
	setGit("http.followRedirects", "false")
	if job.AuthHeader != "" {
		setGit("http.extraHeader", job.AuthHeader)
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n)
	args := []string{"run", "--rm", "--name", name + "-clone", "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"-v", s.volume + ":/workspace", "--entrypoint", "git"}
	if d.Network != "" {
		args = append(args, "--network", d.Network)
	}
	args = append(args, envFlags(env)...)
	args = append(args, job.Image, "clone", "--quiet", "--no-tags", "--single-branch", "--branch", job.BaseBranch, "--", job.CloneURL, Workspace)
	if out, err := d.cmd(ctx, env, args...).CombinedOutput(); err != nil {
		_ = s.Close(context.WithoutCancel(ctx))
		msg := redact(lastLine(string(out)), job.AuthHeader)
		if ctx.Err() != nil {
			msg = ctx.Err().Error()
		}
		return nil, &RunError{Step: "clone", Message: msg}
	}
	return s, nil
}

// Run runs zenith in the sandbox.
func (s *dockerSandbox) Run(ctx context.Context, onLine func([]byte)) (int, string, error) {
	d := s.d
	args := []string{"run", "--rm", "--name", s.name, "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"-v", s.volume + ":/workspace", "-w", Workspace, "--label", "zenith-console.task=" + s.job.ID}
	if d.Network != "" {
		args = append(args, "--network", d.Network)
	}
	if d.CPUs != "" {
		args = append(args, "--cpus", d.CPUs)
	}
	if d.Memory != "" {
		args = append(args, "--memory", d.Memory)
	}
	if d.PIDs > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(d.PIDs))
	}
	args = append(args, envFlags(s.job.Env)...)
	args = append(args, s.job.Image)
	args = append(args, s.job.Args...)

	// The docker client is not tied to ctx: killing it would leave the
	// container running. On cancel the container is removed instead.
	cmd := d.cmd(context.WithoutCancel(ctx), s.job.Env, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, "", err
	}
	stderr := newTail(32 << 10)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return 0, "", &RunError{Step: "start zenith", Message: err.Error()}
	}
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = d.cmd(context.Background(), nil, "rm", "-f", s.name).Run()
		case <-stop:
		}
	}()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			onLine(append([]byte(nil), line...))
		}
	}
	// Drain anything left after an over-long line, so docker can exit.
	_, _ = io.Copy(io.Discard, stdout)
	werr := cmd.Wait()
	close(stop)
	logs := stderr.String()
	if ctx.Err() != nil {
		return 0, logs, ctx.Err()
	}
	if werr != nil {
		var ee *exec.ExitError
		if !errors.As(werr, &ee) {
			return 0, logs, werr
		}
		// 125-127 are docker's own failures (could not start the container).
		if c := ee.ExitCode(); c >= 125 && c <= 127 {
			return c, logs, &RunError{Step: "start zenith", Message: lastLine(logs)}
		}
		return ee.ExitCode(), logs, nil
	}
	return 0, logs, nil
}

// git runs git in a short-lived container on the volume.
func (s *dockerSandbox) git(ctx context.Context, w io.Writer, args ...string) error {
	full := []string{"run", "--rm", "--network", "none", "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"-v", s.volume + ":/workspace", "-w", Workspace, "--entrypoint", "git", s.job.Image}
	full = append(full, args...)
	c := s.d.cmd(ctx, nil, full...)
	errBuf := newTail(4 << 10)
	c.Stdout, c.Stderr = w, errBuf
	if err := c.Run(); err != nil {
		if errors.Is(err, errLimit) {
			return err
		}
		return &RunError{Step: "git " + args[0], Message: lastLine(errBuf.String())}
	}
	return nil
}

var errLimit = errors.New("output limit reached")

// limitWriter keeps up to n bytes and then fails, which stops the copy.
type limitWriter struct {
	buf       bytes.Buffer
	n         int
	truncated bool
	failAt    bool // fail the write instead of dropping the rest
}

func (l *limitWriter) Write(p []byte) (int, error) {
	room := l.n - l.buf.Len()
	if len(p) <= room {
		return l.buf.Write(p)
	}
	l.buf.Write(p[:max(room, 0)])
	l.truncated = true
	if l.failAt {
		return 0, errLimit
	}
	return len(p), nil
}

// Diff returns the change between base and commit.
func (s *dockerSandbox) Diff(ctx context.Context, base, commit string, limit int) (string, bool, error) {
	if err := safeRef(base); err != nil {
		return "", false, err
	}
	if err := safeRef(commit); err != nil {
		return "", false, err
	}
	w := &limitWriter{n: limit}
	if err := s.git(ctx, w, "diff", "--no-color", "--no-ext-diff", "--find-renames", base, commit, "--"); err != nil {
		return "", false, err
	}
	return w.buf.String(), w.truncated, nil
}

// Bundle returns a git bundle of branch without base's history.
func (s *dockerSandbox) Bundle(ctx context.Context, branch, base string, limit int) ([]byte, error) {
	if err := safeRef(branch); err != nil {
		return nil, err
	}
	if err := safeRef(base); err != nil {
		return nil, err
	}
	w := &limitWriter{n: limit, failAt: true}
	err := s.git(ctx, w, "bundle", "create", "--quiet", "-", "refs/heads/"+branch, "^"+base)
	if w.truncated || errors.Is(err, errLimit) {
		return nil, fmt.Errorf("%w: bundle over %d bytes", ErrTooLarge, limit)
	}
	if err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}

// Close removes the containers and the volume.
func (s *dockerSandbox) Close(ctx context.Context) error {
	if s.closed {
		return nil
	}
	s.closed = true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	// Every container on the volume goes: zenith, the clone, and any git
	// container stopped early (an oversized bundle).
	names := []string{s.name, s.name + "-clone"}
	if out, err := s.d.cmd(ctx, nil, "ps", "-aq", "--filter", "volume="+s.volume).Output(); err == nil {
		names = append(names, strings.Fields(string(out))...)
	}
	_ = s.d.cmd(ctx, nil, append([]string{"rm", "-f"}, names...)...).Run()
	if out, err := s.d.cmd(ctx, nil, "volume", "rm", "-f", s.volume).CombinedOutput(); err != nil {
		return &RunError{Step: "remove volume", Message: lastLine(string(out))}
	}
	return nil
}

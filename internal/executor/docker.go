package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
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
//   - Setup: a container like Run's, but with bash and the setup script. The home
//     directory is then a second volume, which the zenith container gets too.
//   - Run: the zenith container, with the volume, no host token, all
//     capabilities dropped, no-new-privileges and CPU, memory and process
//     limits.
//   - Diff and Bundle: short-lived git containers on the volume.
//   - Close: removes the containers and the volume.
//
// With Egress, the clone and zenith containers join a network of the task's
// own that leads nowhere but to the task's egress proxy.
type Docker struct {
	Binary  string // docker CLI, default "docker"
	Network string // docker network ("" = default bridge)
	CPUs    string
	Memory  string
	PIDs    int
	// ExtraEnv is added to the clone and zenith containers: the proxy
	// variables, for example. Never credentials the agent or git shouldn't
	// see; the values are kept out of clone errors.
	ExtraEnv map[string]string
	// Egress limits what sandboxes reach (nil = no limit). Network and the
	// proxy variables in ExtraEnv are then the egress proxy's way out, not
	// the sandbox's.
	Egress *Egress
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
	// network and env (the proxy variables) of the clone and zenith
	// containers.
	network string
	env     map[string]string
	closed  bool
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
	clone, err := cloneArgs(job, Workspace)
	if err != nil {
		return nil, err
	}
	if d.Egress != nil {
		if err := d.Egress.check(job); err != nil {
			return nil, err
		}
	}
	name := "zc-" + safeName.ReplaceAllString(job.ID, "-")
	s := &dockerSandbox{d: d, job: job, name: name, volume: name, network: d.Network, env: d.ExtraEnv}
	volumes := []string{s.volume}
	if job.Setup {
		volumes = append(volumes, s.homeVolume())
	}
	for _, v := range volumes {
		if out, err := d.cmd(ctx, nil, "volume", "create", "--label", "zenith-console.task="+job.ID, v).CombinedOutput(); err != nil {
			_ = s.Close(context.WithoutCancel(ctx))
			return nil, &RunError{Step: "create volume", Message: lastLine(string(out))}
		}
	}
	if d.Egress != nil {
		if err := s.startEgress(ctx); err != nil {
			_ = s.Close(context.WithoutCancel(ctx))
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return nil, err
		}
	}
	env := map[string]string{"GIT_TERMINAL_PROMPT": "0"}
	for k, v := range s.env {
		env[k] = v
	}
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
		"-v", s.volume + ":/workspace", "--entrypoint", "sh"}
	if s.network != "" {
		args = append(args, "--network", s.network)
	}
	args = append(args, envFlags(env)...)
	args = append(append(args, job.Image), clone...)
	if out, err := d.cmd(ctx, env, args...).CombinedOutput(); err != nil {
		_ = s.Close(context.WithoutCancel(ctx))
		msg := redact(redactEnv(lastLine(string(out)), d.ExtraEnv), job.AuthHeader)
		if ctx.Err() != nil {
			msg = ctx.Err().Error()
		}
		return nil, &RunError{Step: "clone", Message: msg}
	}
	return s, nil
}

// egressAlias is the egress proxy's name on the task's network.
const egressAlias = "egress-proxy"

// minDockerForEgress is the first Docker Engine that can keep an internal
// network's containers from the host itself (gateway mode "isolated").
const minDockerForEgress = 28

// startEgress creates the task's network and its proxy, and points the
// sandbox at them.
func (s *dockerSandbox) startEgress(ctx context.Context) error {
	d := s.d
	docker := func(env map[string]string, args ...string) (string, error) {
		out, err := d.cmd(ctx, env, args...).CombinedOutput()
		if err != nil {
			return "", &RunError{Step: "egress proxy", Message: redactEnv(lastLine(string(out)), d.ExtraEnv)}
		}
		return strings.TrimSpace(string(out)), nil
	}
	// An older engine ignores the gateway mode without a word.
	v, err := docker(nil, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(v, ".")
	if n, err := strconv.Atoi(major); err != nil || n < minDockerForEgress {
		return &RunError{Step: "egress proxy", Message: fmt.Sprintf("the egress allowlist needs Docker Engine %d or newer, this one is %q", minDockerForEgress, v)}
	}
	label := "zenith-console.task=" + s.job.ID
	if _, err := docker(nil, "network", "create", "--internal", "--ipv6=false", "--label", label,
		"--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated", s.name); err != nil {
		return err
	}
	env := d.Egress.proxyEnv(d.ExtraEnv)
	args := []string{"run", "--rm", "-d", "--name", s.name + "-egress", "--label", label, "--security-opt", "no-new-privileges",
		"--cap-drop", "ALL", "--read-only", "--memory", "256m", "--pids-limit", "256"}
	if d.Network != "" {
		args = append(args, "--network", d.Network)
	}
	args = append(append(args, envFlags(env)...), "--entrypoint", "zenith-console", d.Egress.Image, "egress-proxy")
	if _, err := docker(env, args...); err != nil {
		return err
	}
	if _, err := docker(nil, "network", "connect", "--alias", egressAlias, s.name, s.name+"-egress"); err != nil {
		return err
	}
	if _, err := docker(nil, "exec", s.name+"-egress", "zenith-console", "egress-proxy", "wait"); err != nil {
		return err
	}
	s.network, s.env = s.name, sandboxProxy(egressAlias)
	return nil
}

// Run runs zenith in the sandbox.
func (s *dockerSandbox) Run(ctx context.Context, zargs []string, zenv map[string]string, onLine func([]byte)) (int, string, error) {
	d := s.d
	env := map[string]string{}
	for k, v := range s.env {
		env[k] = v
	}
	for k, v := range zenv {
		env[k] = v
	}
	if d.Egress != nil {
		// zenv may carry the console's own proxy variables.
		maps.Copy(env, s.env)
	}
	args := []string{"run", "--rm", "--name", s.name, "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"-v", s.volume + ":/workspace", "-w", Workspace, "--label", "zenith-console.task=" + s.job.ID}
	args = append(append(args, s.agentFlags()...), envFlags(env)...)
	args = append(args, s.job.Image)
	args = append(args, zargs...)

	// The docker client is not tied to ctx: killing it would leave the
	// container running. On cancel the container is removed instead.
	cmd := d.cmd(context.WithoutCancel(ctx), env, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, "", err
	}
	stderr := newTail(32 << 10)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return 0, "", &RunError{Step: "start zenith", Message: err.Error()}
	}
	stop := s.removeOnCancel(ctx, s.name)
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
	stop()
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

// agentFlags are the docker flags that the setup and zenith containers share.
func (s *dockerSandbox) agentFlags() []string {
	d := s.d
	args := s.homeFlags()
	if s.network != "" {
		args = append(args, "--network", s.network)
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
	return args
}

// removeOnCancel removes the container when ctx ends, until stop is called.
func (s *dockerSandbox) removeOnCancel(ctx context.Context, container string) (stop func()) {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = s.d.cmd(context.Background(), nil, "rm", "-f", container).Run()
		case <-done:
		}
	}()
	return func() { close(done) }
}

// tool runs a command in a short-lived container on the volume, without
// network access.
func (s *dockerSandbox) tool(ctx context.Context, in io.Reader, w io.Writer, step, entrypoint string, args ...string) error {
	return s.toolWith(ctx, nil, in, w, step, entrypoint, args...)
}

// toolWith is tool with extra docker flags.
func (s *dockerSandbox) toolWith(ctx context.Context, flags []string, in io.Reader, w io.Writer, step, entrypoint string, args ...string) error {
	full := append([]string{"run", "--rm", "--network", "none", "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"-v", s.volume + ":/workspace", "-w", Workspace, "--entrypoint", entrypoint}, flags...)
	if in != nil {
		full = append(full, "-i")
	}
	full = append(full, s.job.Image)
	full = append(full, args...)
	c := s.d.cmd(ctx, nil, full...)
	errBuf := newTail(4 << 10)
	c.Stdin, c.Stdout, c.Stderr = in, w, errBuf
	if err := c.Run(); err != nil {
		if errors.Is(err, errLimit) {
			return err
		}
		return &RunError{Step: step, Message: lastLine(errBuf.String())}
	}
	return nil
}

func (s *dockerSandbox) git(ctx context.Context, w io.Writer, args ...string) error {
	return s.tool(ctx, nil, w, "git "+args[0], "git", args...)
}

// Git runs git in the repository.
func (s *dockerSandbox) Git(ctx context.Context, args ...string) (string, error) {
	for _, a := range args {
		if strings.HasPrefix(a, "--upload-pack") || strings.HasPrefix(a, "--exec") || strings.HasPrefix(a, "-c") {
			return "", fmt.Errorf("executor: git option %q is not allowed", a)
		}
	}
	w := &limitWriter{n: 1 << 20}
	err := s.git(ctx, w, args...)
	return w.buf.String(), err
}

// WriteFile writes /workspace/<name>.
func (s *dockerSandbox) WriteFile(ctx context.Context, name string, data []byte) error {
	if err := SafeName(name); err != nil {
		return err
	}
	return s.tool(ctx, bytes.NewReader(data), io.Discard, "write "+name, "sh", "-c", `cat > "/workspace/$0"`, name)
}

// ReadFile reads /workspace/<name>.
func (s *dockerSandbox) ReadFile(ctx context.Context, name string, limit int) ([]byte, error) {
	if err := SafeName(name); err != nil {
		return nil, err
	}
	w := &limitWriter{n: limit, failAt: true}
	err := s.tool(ctx, nil, w, "read "+name, "cat", "/workspace/"+name)
	if w.truncated || errors.Is(err, errLimit) {
		return nil, fmt.Errorf("%w: %s over %d bytes", ErrTooLarge, name, limit)
	}
	if err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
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
	names := []string{s.name, s.name + "-clone", s.name + "-setup"}
	if s.d.Egress != nil {
		names = append(names, s.name+"-egress")
	}
	if out, err := s.d.cmd(ctx, nil, "ps", "-aq", "--filter", "volume="+s.volume).Output(); err == nil {
		names = append(names, strings.Fields(string(out))...)
	}
	_ = s.d.cmd(ctx, nil, append([]string{"rm", "-f"}, names...)...).Run()
	if s.d.Egress != nil {
		// Fails when Prepare stopped before creating it; anything else shows
		// as the next task's error.
		_ = s.d.cmd(ctx, nil, "network", "rm", s.name).Run()
	}
	volumes := []string{s.volume}
	if s.job.Setup {
		volumes = append(volumes, s.homeVolume())
	}
	if out, err := s.d.cmd(ctx, nil, append([]string{"volume", "rm", "-f"}, volumes...)...).CombinedOutput(); err != nil {
		return &RunError{Step: "remove volume", Message: lastLine(string(out))}
	}
	return nil
}

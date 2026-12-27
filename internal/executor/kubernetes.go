package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/streaming/pkg/httpstream"
	utilexec "k8s.io/utils/exec"

	"github.com/divmora/zenith-console/internal/egress"
)

// Kubernetes runs each task step in its own pod: one container from the
// zenith image that only sleeps, with an emptyDir at /workspace. Every step
// (clone, git, files, zenith) runs in it through the exec API.
//
// Secrets never appear in a pod spec or an exec command (the API server's
// audit log records both): they are written to the exec's stdin, where a
// small shell wrapper exports them and execs git or zenith, so only that
// process has them.
type Kubernetes struct {
	Client    kubernetes.Interface
	Config    *rest.Config // for exec
	Namespace string
	// ServiceAccount runs sandbox pods ("" = the namespace's default); its
	// token is never mounted.
	ServiceAccount string
	CPU, Memory    string // requests and limits, Kubernetes quantities
	// EphemeralStorage caps the workspace and the container's writable layer.
	EphemeralStorage string
	NodeSelector     map[string]string
	Tolerations      []corev1.Toleration
	// MaxLifetime ends a pod that outlives it (activeDeadlineSeconds), a
	// safety net should the console stop before removing it.
	MaxLifetime time.Duration
	// StartTimeout bounds pulling the image and starting the pod.
	StartTimeout time.Duration
	// ExtraEnv is added to the clone and zenith steps, as in Docker.
	ExtraEnv map[string]string
	// Egress limits what sandboxes reach (nil = no limit). The limit is the
	// namespace's NetworkPolicy (sandbox pods may only connect to the egress
	// proxies' pods); Prepare refuses to go on when it isn't in force.
	Egress *Egress
	// CacheClaim is a PersistentVolumeClaim in the namespace that keeps prepared
	// environments, a folder per cache ("" = every task runs its setup script).
	CacheClaim string
	// exec runs a command in a pod; replaced in tests.
	exec func(ctx context.Context, pod string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) error
}

// NewKubernetes connects with the kubeconfig at path, or in-cluster when
// path is empty.
func NewKubernetes(path string) (*Kubernetes, error) {
	var rc *rest.Config
	var err error
	if path != "" {
		rc, err = clientcmd.BuildConfigFromFlags("", path)
	} else {
		rc, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("kubernetes executor: %w", err)
	}
	cs, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, fmt.Errorf("kubernetes executor: %w", err)
	}
	return &Kubernetes{Client: cs, Config: rc}, nil
}

// Name is the executor's name.
func (k *Kubernetes) Name() string { return "kubernetes" }

// Labels on every sandbox pod.
const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelTask      = "zenith-console/task"
	// LabelComponent tells sandboxes from their egress proxies: network
	// policies select on it.
	LabelComponent       = "zenith-console/component"
	componentSandbox     = "sandbox"
	componentEgressProxy = "egress-proxy"
)

var dnsUnsafe = regexp.MustCompile(`[^a-z0-9-]`)

// podName is a valid, unique-per-step pod name.
func podName(id string) string {
	n := "zc-" + strings.Trim(dnsUnsafe.ReplaceAllString(strings.ToLower(id), "-"), "-")
	if len(n) > 63 {
		n = strings.TrimRight(n[:63], "-")
	}
	return n
}

// Quantity reads a Docker-style size ("4g", "512m") or a Kubernetes one
// ("4Gi", "2", "500m" CPU) as a Kubernetes quantity.
func Quantity(s string, memory bool) (resource.Quantity, error) {
	s = strings.TrimSpace(s)
	if memory && len(s) > 1 {
		switch s[len(s)-1] {
		case 'g', 'G':
			s = s[:len(s)-1] + "Gi"
		case 'm', 'M':
			s = s[:len(s)-1] + "Mi"
		case 'k', 'K':
			s = s[:len(s)-1] + "Ki"
		}
	}
	return resource.ParseQuantity(s)
}

// PodSpec is the sandbox pod for a job.
func (k *Kubernetes) PodSpec(job Job) (*corev1.Pod, error) {
	no, yes := false, true
	uid := int64(10001)
	res := corev1.ResourceRequirements{Requests: corev1.ResourceList{}, Limits: corev1.ResourceList{}}
	for _, q := range []struct {
		name   corev1.ResourceName
		v      string
		memory bool
	}{{corev1.ResourceCPU, k.CPU, false}, {corev1.ResourceMemory, k.Memory, true}, {corev1.ResourceEphemeralStorage, k.EphemeralStorage, true}} {
		if q.v == "" {
			continue
		}
		qty, err := Quantity(q.v, q.memory)
		if err != nil {
			return nil, fmt.Errorf("kubernetes executor: %s %q: %w", q.name, q.v, err)
		}
		res.Requests[q.name], res.Limits[q.name] = qty, qty
	}
	var sizeLimit *resource.Quantity
	if q, ok := res.Limits[corev1.ResourceEphemeralStorage]; ok {
		sizeLimit = &q
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: podName(job.ID), Namespace: k.Namespace,
			Labels: map[string]string{LabelManagedBy: "zenith-console", LabelTask: podName(job.ID), LabelComponent: componentSandbox},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			ServiceAccountName:           k.ServiceAccount,
			AutomountServiceAccountToken: &no,
			EnableServiceLinks:           &no,
			NodeSelector:                 k.NodeSelector,
			Tolerations:                  k.Tolerations,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: &yes, RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Volumes: []corev1.Volume{{Name: "workspace", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: sizeLimit}}}},
			Containers: []corev1.Container{{
				Name: "sandbox", Image: job.Image, ImagePullPolicy: corev1.PullIfNotPresent,
				// The image's entrypoint is zenith: this container only
				// waits; every step is an exec.
				Command:      []string{"/bin/sh", "-c", "trap 'exit 0' TERM; while :; do sleep 3600 & wait $!; done"},
				WorkingDir:   "/workspace",
				Resources:    res,
				VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}},
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &no,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
			}},
		},
	}
	if k.CacheClaim != "" && job.Cache != "" {
		pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{Name: "cache",
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: k.CacheClaim}}})
		// Read-only where the agent runs: later tasks trust what is in it. Only
		// a container of its own, which the agent can't get into, writes.
		sandbox := &pod.Spec.Containers[0]
		if job.SaveCache {
			w := *sandbox
			w.Name = cacheContainer
			w.VolumeMounts = []corev1.VolumeMount{{Name: "cache", MountPath: cacheDir, SubPath: job.Cache}}
			w.Resources = corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("256Mi")},
			}
			pod.Spec.Containers = append(pod.Spec.Containers, w)
			sandbox = &pod.Spec.Containers[0]
		}
		sandbox.VolumeMounts = append(sandbox.VolumeMounts, corev1.VolumeMount{Name: "cache", MountPath: cacheDir, SubPath: job.Cache, ReadOnly: true})
	}
	if k.MaxLifetime > 0 {
		s := int64(k.MaxLifetime.Seconds())
		pod.Spec.ActiveDeadlineSeconds = &s
	}
	return pod, nil
}

// egressPod is the pod of a job's egress proxy. It waits for its settings
// (an upstream proxy's URL may hold a password) as a file written through
// exec, like every other secret.
func (k *Kubernetes) egressPod(job Job) (*corev1.Pod, error) {
	pod, err := k.PodSpec(Job{ID: "egress-" + job.ID, Image: k.Egress.Image})
	if err != nil {
		return nil, err
	}
	yes := true
	pod.Labels[LabelComponent] = componentEgressProxy
	size := resource.MustParse("1Mi")
	pod.Spec.Volumes[0].EmptyDir = &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: &size}
	c := &pod.Spec.Containers[0] // still named "sandbox", the container run execs into
	c.Command = []string{"/bin/sh", "-c", "until [ -f /workspace/env ]; do sleep 0.2; done; . /workspace/env; exec zenith-console egress-proxy"}
	c.SecurityContext.ReadOnlyRootFilesystem = &yes
	c.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("256Mi")},
	}
	return pod, nil
}

// confinedScript runs in the sandbox before anything else: it waits for the
// proxy ($1) to answer on its port ($2), then until the proxy's canary port
// ($3) and the code host's own address ($4 and $5, "" = unknown) can't be
// reached. Network plugins may apply a policy moments after a pod starts, so
// both get a while.
const confinedScript = `
reach() { timeout 2 bash -c 'exec 3<>"/dev/tcp/$0/$1"' "$1" "$2" 2>/dev/null; }
n=0
until reach "$1" "$2"; do n=$((n+1)); [ $n -lt 20 ] || exit 10; sleep 1; done
n=0
while reach "$1" "$3" || { [ -n "$4" ] && reach "$4" "$5"; }; do n=$((n+1)); [ $n -lt 20 ] || exit 11; sleep 1; done
`

// startEgress configures the job's egress proxy, points the sandbox at it
// and checks that the sandbox can reach nothing else.
func (s *kubeSandbox) startEgress(ctx context.Context) error {
	k := s.k
	p, err := k.waitRunning(ctx, s.egressPod)
	if err != nil {
		return err
	}
	ip := p.Status.PodIP
	if ip == "" {
		return &RunError{Step: "egress proxy", Message: "its pod has no address"}
	}
	env := bytes.NewReader(envScript(k.Egress.proxyEnv(k.ExtraEnv)))
	errBuf := newTail(4 << 10)
	if err := k.run(ctx, s.egressPod, []string{"/bin/sh", "-c", "cat > /workspace/env.new && mv /workspace/env.new /workspace/env"}, env, io.Discard, errBuf); err != nil {
		return &RunError{Step: "egress proxy", Message: err.Error() + ": " + lastLine(errBuf.String())}
	}
	hostIP, hostPort := directAddress(ctx, s.job.CloneURL)
	err = k.run(ctx, s.pod, []string{"/bin/sh", "-c", confinedScript, "confined", ip, egress.Port, egress.CanaryPort, hostIP, hostPort}, nil, io.Discard, io.Discard)
	var ee *ExitError
	switch {
	case errors.As(err, &ee) && ee.Code == 10:
		return &RunError{Step: "egress proxy", Message: "the sandbox can't connect to it: check the network policies of the sandboxes' namespace"}
	case errors.As(err, &ee) && ee.Code == 11:
		return &RunError{Step: "egress allowlist", Message: "the sandbox can get past the egress proxy: the sandboxes' namespace needs the allowlist's NetworkPolicy, and a network plugin that enforces it"}
	case err != nil:
		return &RunError{Step: "egress allowlist", Message: "could not check the sandbox's network: " + err.Error()}
	}
	s.env = sandboxProxy(ip)
	return nil
}

// directAddress is an address of the clone URL's host, or "" when the
// console can't resolve it (it may be behind a proxy itself).
func directAddress(ctx context.Context, cloneURL string) (ip, port string) {
	u, err := url.Parse(cloneURL)
	if err != nil {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(ctx, u.Hostname())
	if err != nil || len(addrs) == 0 {
		return "", ""
	}
	port = u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return addrs[0], port
}

// envScript renders env as shell exports for the wrapper to read from
// stdin: every value single-quoted, keys sorted.
func envScript(env map[string]string) []byte {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s='%s'\n", k, strings.ReplaceAll(env[k], "'", `'\''`))
	}
	return b.Bytes()
}

// withEnv wraps a command: read exports from stdin, then exec it in dir.
func withEnv(dir string, cmd ...string) []string {
	return append([]string{"/bin/sh", "-c", `. /dev/stdin; cd "$0" && shift && exec "$@"`, dir, "_"}, cmd...)
}

type kubeSandbox struct {
	k   *Kubernetes
	job Job
	pod string
	// egressPod is the egress proxy's pod ("" = none).
	egressPod string
	env       map[string]string // the proxy variables of the clone and zenith
	closed    bool
}

// Prepare creates the pod, waits for it to run and clones the repository.
func (k *Kubernetes) Prepare(ctx context.Context, job Job) (Sandbox, error) {
	clone, err := cloneArgs(job, Workspace)
	if err != nil {
		return nil, err
	}
	pod, err := k.PodSpec(job)
	if err != nil {
		return nil, err
	}
	pods := []*corev1.Pod{pod}
	s := &kubeSandbox{k: k, job: job, pod: pod.Name, env: k.ExtraEnv}
	if k.Egress != nil {
		if err := k.Egress.check(job); err != nil {
			return nil, err
		}
		p, err := k.egressPod(job)
		if err != nil {
			return nil, err
		}
		pods, s.egressPod = append(pods, p), p.Name
	}
	for i, p := range pods {
		if _, err := k.Client.CoreV1().Pods(k.Namespace).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			if i > 0 {
				_ = s.Close(context.WithoutCancel(ctx))
			}
			return nil, &RunError{Step: "create pod", Message: err.Error()}
		}
	}
	_, err = k.waitRunning(ctx, s.pod)
	if err == nil && k.Egress != nil {
		err = s.startEgress(ctx)
	}
	if err != nil {
		_ = s.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	env := map[string]string{"GIT_TERMINAL_PROMPT": "0", "GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "http.followRedirects", "GIT_CONFIG_VALUE_0": "false"}
	for k, v := range s.env {
		env[k] = v
	}
	if job.AuthHeader != "" {
		env["GIT_CONFIG_COUNT"], env["GIT_CONFIG_KEY_1"], env["GIT_CONFIG_VALUE_1"] = "2", "http.extraHeader", job.AuthHeader
	}
	var out bytes.Buffer
	cmd := withEnv("/workspace", append([]string{"/bin/sh"}, clone...)...)
	if err := k.run(ctx, s.pod, cmd, bytes.NewReader(envScript(env)), &out, &out); err != nil {
		_ = s.Close(context.WithoutCancel(ctx))
		msg := redact(redactEnv(lastLine(out.String()), k.ExtraEnv), job.AuthHeader)
		if ctx.Err() != nil {
			msg = ctx.Err().Error()
		}
		return nil, &RunError{Step: "clone", Message: msg}
	}
	return s, nil
}

func (k *Kubernetes) waitRunning(ctx context.Context, pod string) (*corev1.Pod, error) {
	timeout := k.StartTimeout
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		p, err := k.Client.CoreV1().Pods(k.Namespace).Get(ctx, pod, metav1.GetOptions{})
		if err != nil && ctx.Err() == nil {
			return nil, &RunError{Step: "start pod", Message: err.Error()}
		}
		if err == nil {
			switch p.Status.Phase {
			case corev1.PodRunning:
				return p, nil
			case corev1.PodFailed, corev1.PodSucceeded:
				return nil, &RunError{Step: "start pod", Message: "the pod stopped: " + p.Status.Reason + " " + p.Status.Message}
			}
			for _, cs := range p.Status.ContainerStatuses {
				if w := cs.State.Waiting; w != nil && (w.Reason == "ErrImagePull" || w.Reason == "ImagePullBackOff" || w.Reason == "InvalidImageName" || w.Reason == "CreateContainerConfigError") {
					return nil, &RunError{Step: "start pod", Message: w.Reason + ": " + w.Message}
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, &RunError{Step: "start pod", Message: fmt.Sprintf("not running after %s", timeout)}
		case <-time.After(time.Second):
		}
	}
}

// run executes cmd in the pod; a non-zero exit is an *ExitError.
func (k *Kubernetes) run(ctx context.Context, pod string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return k.runIn(ctx, pod, "sandbox", cmd, stdin, stdout, stderr)
}

// runIn is run in one of the pod's containers.
func (k *Kubernetes) runIn(ctx context.Context, pod, container string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if k.exec != nil {
		if container != "sandbox" {
			pod += "/" + container
		}
		return k.exec(ctx, pod, cmd, stdin, stdout, stderr)
	}
	req := k.Client.CoreV1().RESTClient().Post().Resource("pods").Namespace(k.Namespace).Name(pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Container: container, Command: cmd, Stdin: stdin != nil, Stdout: true, Stderr: true}, scheme.ParameterCodec)
	ws, err := remotecommand.NewWebSocketExecutor(k.Config, "GET", req.URL().String())
	if err != nil {
		return err
	}
	sp, err := remotecommand.NewSPDYExecutor(k.Config, "POST", req.URL())
	if err != nil {
		return err
	}
	ex, err := remotecommand.NewFallbackExecutor(ws, sp, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return err
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	err = ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: stdin, Stdout: stdout, Stderr: stderr})
	var ce utilexec.CodeExitError
	if errors.As(err, &ce) {
		return &ExitError{Code: ce.ExitStatus()}
	}
	return err
}

// ExitError is a command in the sandbox that exited non-zero.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

func (s *kubeSandbox) tool(ctx context.Context, step string, in io.Reader, w io.Writer, cmd ...string) error {
	errBuf := newTail(4 << 10)
	if err := s.k.run(ctx, s.pod, cmd, in, w, errBuf); err != nil {
		if errors.Is(err, errLimit) {
			return err
		}
		var ee *ExitError
		if errors.As(err, &ee) {
			return &RunError{Step: step, Message: lastLine(errBuf.String())}
		}
		return &RunError{Step: step, Message: err.Error()}
	}
	return nil
}

func (s *kubeSandbox) git(ctx context.Context, w io.Writer, args ...string) error {
	return s.tool(ctx, "git "+args[0], nil, w, append([]string{"git", "-C", Workspace}, args...)...)
}

// Git runs git in the repository.
func (s *kubeSandbox) Git(ctx context.Context, args ...string) (string, error) {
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
func (s *kubeSandbox) WriteFile(ctx context.Context, name string, data []byte) error {
	if err := SafeName(name); err != nil {
		return err
	}
	return s.tool(ctx, "write "+name, bytes.NewReader(data), io.Discard, "/bin/sh", "-c", `cat > "/workspace/$0"`, name)
}

// ReadFile reads /workspace/<name>.
func (s *kubeSandbox) ReadFile(ctx context.Context, name string, limit int) ([]byte, error) {
	if err := SafeName(name); err != nil {
		return nil, err
	}
	w := &limitWriter{n: limit, failAt: true}
	err := s.tool(ctx, "read "+name, nil, w, "cat", "/workspace/"+name)
	if w.truncated || errors.Is(err, errLimit) {
		return nil, fmt.Errorf("%w: %s over %d bytes", ErrTooLarge, name, limit)
	}
	if err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}

// Run runs zenith with args; env reaches it through stdin, never the API.
func (s *kubeSandbox) Run(ctx context.Context, args []string, zenv map[string]string, onLine func([]byte)) (int, string, error) {
	env := map[string]string{}
	for k, v := range s.env {
		env[k] = v
	}
	for k, v := range zenv {
		env[k] = v
	}
	if s.k.Egress != nil {
		// zenv may carry the console's own proxy variables.
		maps.Copy(env, s.env)
	}
	pr, pw := io.Pipe()
	stderr := newTail(32 << 10)
	done := make(chan error, 1)
	go func() {
		err := s.k.run(ctx, s.pod, withEnv(Workspace, append([]string{"/usr/local/bin/zenith"}, args...)...), bytes.NewReader(envScript(env)), pw, stderr)
		_ = pw.Close()
		done <- err
	}()
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			onLine(append([]byte(nil), line...))
		}
	}
	_, _ = io.Copy(io.Discard, pr)
	err := <-done
	logs := stderr.String()
	if ctx.Err() != nil {
		// Stop zenith: removing the pod is the only sure way.
		_ = s.Close(context.WithoutCancel(ctx))
		return 0, logs, ctx.Err()
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code, logs, nil
	}
	if err != nil {
		return 0, logs, &RunError{Step: "run zenith", Message: err.Error()}
	}
	return 0, logs, nil
}

// Diff returns the change between base and commit.
func (s *kubeSandbox) Diff(ctx context.Context, base, commit string, limit int) (string, bool, error) {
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
func (s *kubeSandbox) Bundle(ctx context.Context, branch, base string, limit int) ([]byte, error) {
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

// Close deletes the pod, and its egress proxy's, at once.
func (s *kubeSandbox) Close(ctx context.Context) error {
	if s.closed {
		return nil
	}
	s.closed = true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	zero := int64(0)
	var errs []error
	for _, pod := range []string{s.pod, s.egressPod} {
		if pod == "" {
			continue
		}
		err := s.k.Client.CoreV1().Pods(s.k.Namespace).Delete(ctx, pod, metav1.DeleteOptions{GracePeriodSeconds: &zero})
		if err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, &RunError{Step: "delete pod", Message: err.Error()})
		}
	}
	return errors.Join(errs...)
}

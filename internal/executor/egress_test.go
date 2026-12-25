package executor

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/divmora/zenith-console/internal/egress"
)

func allow(t *testing.T, hosts ...string) *Egress {
	t.Helper()
	a, err := egress.Parse(hosts)
	if err != nil {
		t.Fatal(err)
	}
	return &Egress{Allow: a, Image: "zenith-console:test", Lifetime: time.Hour}
}

func TestEgressChecksTheCodeHost(t *testing.T) {
	job := Job{ID: "x", CloneURL: "https://gitlab.example.com/a/b.git", BaseBranch: "main"}
	for name, x := range map[string]Executor{
		"docker":     &Docker{Binary: "/nonexistent/docker", Egress: allow(t, "github.com")},
		"kubernetes": &Kubernetes{Client: fake.NewClientset(), Egress: allow(t, "github.com")},
	} {
		if _, err := x.Prepare(t.Context(), job); err == nil || !strings.Contains(err.Error(), "gitlab.example.com is not in the allowlist") {
			t.Errorf("%s: %v", name, err)
		}
	}
	e := allow(t, "gitlab.example.com:8443")
	job.CloneURL = "https://gitlab.example.com:8443/a/b.git"
	if err := e.check(job); err != nil {
		t.Errorf("with a port: %v", err)
	}
}

// TestKubernetesEgress runs Prepare and Run against the fake API: the
// sandbox is used only after it proved confined, and only ever knows its
// egress proxy.
func TestKubernetesEgress(t *testing.T) {
	upstream := "http://user:proxy-password@corp:3128"
	for name, tt := range map[string]struct {
		confined error
		want     string
	}{
		"confined":        {nil, ""},
		"no proxy":        {&ExitError{Code: 10}, "can't connect to it"},
		"policy missing":  {&ExitError{Code: 11}, "get past the egress proxy"},
		"check not run":   {&ExitError{Code: 126}, "could not check"},
		"exec went wrong": {io.ErrUnexpectedEOF, "could not check"},
	} {
		t.Run(name, func(t *testing.T) {
			cs := fake.NewClientset()
			pods := cs.CoreV1().Pods("zenith")
			k := &Kubernetes{Client: cs, Namespace: "zenith", StartTimeout: 3 * time.Second, Egress: allow(t, "git.invalid"),
				ExtraEnv: map[string]string{"HTTPS_PROXY": upstream}}
			type call struct{ pod, cmd, in string }
			var calls []call
			k.exec = func(_ context.Context, pod string, cmd []string, stdin io.Reader, _, _ io.Writer) error {
				c := call{pod: pod, cmd: strings.Join(cmd, " ")}
				if stdin != nil {
					b, _ := io.ReadAll(stdin)
					c.in = string(b)
				}
				calls = append(calls, c)
				if strings.Contains(c.cmd, "reach()") {
					return tt.confined
				}
				return nil
			}
			var wg sync.WaitGroup
			for i, n := range []string{"zc-t1", "zc-egress-t1"} {
				wg.Go(func() {
					for range 100 {
						if p, err := pods.Get(context.Background(), n, metav1.GetOptions{}); err == nil {
							p.Status.Phase, p.Status.PodIP = corev1.PodRunning, fmt.Sprintf("10.1.1.%d", i+1)
							_, _ = pods.UpdateStatus(context.Background(), p, metav1.UpdateOptions{})
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
				})
			}
			defer wg.Wait()
			left := func() int {
				l, _ := pods.List(context.Background(), metav1.ListOptions{})
				return len(l.Items)
			}
			sb, err := k.Prepare(t.Context(), Job{ID: "t1", Image: "zenith:test", CloneURL: "https://git.invalid/a/b.git", BaseBranch: "main"})
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("Prepare = %v", err)
				}
				if len(calls) != 2 || left() != 0 {
					t.Errorf("%d steps ran, %d pods left", len(calls), left())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p, _ := pods.Get(t.Context(), "zc-egress-t1", metav1.GetOptions{})
			c := p.Spec.Containers[0]
			if p.Labels[LabelComponent] != "egress-proxy" || p.Labels[LabelManagedBy] != "zenith-console" || c.Image != "zenith-console:test" ||
				!*c.SecurityContext.ReadOnlyRootFilesystem || len(c.Env) != 0 || strings.Contains(p.String(), "proxy-password") {
				t.Errorf("proxy pod = %+v", p)
			}
			if p, _ := pods.Get(t.Context(), "zc-t1", metav1.GetOptions{}); p.Labels[LabelComponent] != "sandbox" {
				t.Errorf("sandbox labels = %v", p.Labels)
			}
			if len(calls) != 3 || calls[0].pod != "zc-egress-t1" || calls[1].pod != "zc-t1" || calls[2].pod != "zc-t1" {
				t.Fatalf("calls = %+v", calls)
			}
			if in := calls[0].in; !strings.Contains(in, "export EGRESS_ALLOW='git.invalid'") || !strings.Contains(in, upstream) || !strings.Contains(in, "export EGRESS_LIFETIME='1h0m0s'") {
				t.Errorf("proxy settings = %q", in)
			}
			if !strings.Contains(calls[1].cmd, "10.1.1.2 3128 3129") {
				t.Errorf("check = %q", calls[1].cmd)
			}
			// The console's own proxy settings don't reach the sandbox.
			if _, _, err := sb.Run(t.Context(), []string{"run"}, map[string]string{"HTTPS_PROXY": upstream, "NO_PROXY": "*"}, func([]byte) {}); err != nil {
				t.Fatal(err)
			}
			for _, c := range calls[2:] {
				if !strings.Contains(c.in, "export HTTPS_PROXY='http://10.1.1.2:3128'") || !strings.Contains(c.in, "export https_proxy='http://10.1.1.2:3128'") ||
					strings.Contains(c.in, "corp") || strings.Contains(c.in, "'*'") {
					t.Errorf("sandbox environment = %q", c.in)
				}
			}
			if err := sb.Close(t.Context()); err != nil || left() != 0 {
				t.Errorf("Close = %v, %d pods left", err, left())
			}
		})
	}
}

// TestConfinedScript runs the check with the real shell: it passes only when
// the proxy's port is open and the others are closed.
func TestConfinedScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	port := func(open bool) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, p, _ := net.SplitHostPort(ln.Addr().String())
		if !open {
			_ = ln.Close()
			return p
		}
		t.Cleanup(func() { _ = ln.Close() })
		return p
	}
	open, closed := port(true), port(false)
	// Twenty tries a second apart are too slow for a test.
	script := strings.ReplaceAll(strings.ReplaceAll(confinedScript, "-lt 20", "-lt 2"), "sleep 1", "sleep 0.1")
	for name, tt := range map[string]struct {
		proxy, canary, ip, host string
		want                    int
	}{
		"confined":            {open, closed, "127.0.0.1", closed, 0},
		"address unknown":     {open, closed, "", "", 0},
		"no proxy":            {closed, closed, "", "", 10},
		"canary reached":      {open, open, "", "", 11},
		"code host reachable": {open, closed, "127.0.0.1", open, 11},
	} {
		c := exec.Command("/bin/sh", "-c", script, "confined", "127.0.0.1", tt.proxy, tt.canary, tt.ip, tt.host)
		out, _ := c.CombinedOutput()
		if got := c.ProcessState.ExitCode(); got != tt.want {
			t.Errorf("%s: exit %d, want %d: %s", name, got, tt.want, out)
		}
	}
}

// TestDockerEgress runs a sandbox limited to an allowlist on a real Docker
// Engine: clone and model call go through the proxy, nothing else gets out,
// and nothing is left behind (ZENITH_CONSOLE_TEST_DOCKER=1, and
// ZENITH_CONSOLE_TEST_EGRESS_IMAGE: an image of this console).
func TestDockerEgress(t *testing.T) {
	consoleImage := os.Getenv("ZENITH_CONSOLE_TEST_EGRESS_IMAGE")
	if os.Getenv("ZENITH_CONSOLE_TEST_DOCKER") == "" || consoleImage == "" {
		t.Skip("set ZENITH_CONSOLE_TEST_DOCKER=1 and ZENITH_CONSOLE_TEST_EGRESS_IMAGE to run against Docker")
	}
	image := os.Getenv("ZENITH_CONSOLE_TEST_IMAGE")
	if image == "" {
		image = "ghcr.io/divmora/zenith:0.4.2"
	}
	out, err := exec.Command("docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	hostIP := strings.TrimSpace(string(out))
	ln, err := net.Listen("tcp", hostIP+":0")
	if err != nil {
		t.Fatal(err)
	}
	model := ln.Addr().String()
	srv := &http.Server{Handler: &fakeModel{}, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	limit := allow(t, "github.com", model)
	limit.Image = consoleImage
	d := &Docker{CPUs: "1", Memory: "1g", PIDs: 512, Egress: limit}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	sb, err := d.Prepare(ctx, Job{ID: fmt.Sprintf("it-egress-%d", time.Now().UnixNano()), Image: image,
		CloneURL: "https://github.com/octocat/Hello-World.git", BaseBranch: "master"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Close(context.Background()) }()
	s := sb.(*dockerSandbox)

	code, logs, err := sb.Run(ctx, []string{"run", "--events", "-", "--result", "/tmp/r.json", "--timeout", "2m", "--task", "Add HELLO.md", "--model", "openai-compatible:fake"},
		map[string]string{"OPENAI_COMPATIBLE_BASE_URL": "http://" + model + "/v1", "OPENAI_COMPATIBLE_API_KEY": "fake-model-key-123"}, func([]byte) {})
	if err != nil || code != 0 {
		t.Errorf("zenith through the proxy: exit %d, %v\n%s", code, err, logs)
	}

	// What the agent's commands could try, in a container set up like zenith's.
	sh := func(script string) string {
		args := append([]string{"run", "--rm", "--network", s.network, "--entrypoint", "bash"}, envFlags(s.env)...)
		out, _ := d.cmd(ctx, s.env, append(args, image, "-c", script)...).CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	if got := sh("curl -sS -m 20 -o /dev/null -w '%{http_code}' https://github.com/"); got != "200" {
		t.Errorf("an allowed host: %s", got)
	}
	if got := sh("curl -sS -m 20 https://example.com/ 2>&1; curl -sS -m 20 http://example.com/"); !strings.Contains(got, "403") || !strings.Contains(got, "not in this sandbox's egress allowlist") {
		t.Errorf("a host that isn't listed: %s", got)
	}
	proxyIP, _ := exec.Command("docker", "inspect", s.name+"-egress", "--format", "{{.NetworkSettings.Networks.bridge.IPAddress}}").Output()
	for what, script := range map[string]string{
		"an allowed host without the proxy": "curl --noproxy '*' -sS -m 5 https://github.com/",
		"an address":                        "timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443'",
		"the model on the host":             "timeout 5 bash -c 'exec 3<>/dev/tcp/" + strings.Replace(model, ":", "/", 1) + "'",
		"the proxy's outer address":         "timeout 5 bash -c 'exec 3<>/dev/tcp/" + strings.TrimSpace(string(proxyIP)) + "/3128'",
		"outside DNS":                       "timeout 5 getent hosts github.com",
	} {
		if got := sh("if " + script + " >/dev/null 2>&1; then echo reached; else echo blocked; fi"); got != "blocked" {
			t.Errorf("%s: %s", what, got)
		}
	}

	if err := sb.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"network", "volume"} {
		if out, err := exec.Command("docker", kind, "inspect", s.name).CombinedOutput(); err == nil {
			t.Errorf("the %s still exists: %s", kind, out)
		}
	}
	if out, _ := exec.Command("docker", "ps", "-aq", "--filter", "name="+s.name).Output(); len(bytes.TrimSpace(out)) > 0 {
		t.Errorf("containers are left: %s", out)
	}
}

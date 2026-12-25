package executor

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodSpec(t *testing.T) {
	k := &Kubernetes{Namespace: "zenith", ServiceAccount: "zenith-sandbox", CPU: "2", Memory: "4g", EphemeralStorage: "10Gi",
		NodeSelector: map[string]string{"pool": "agents"}, Tolerations: []corev1.Toleration{{Key: "agents", Operator: corev1.TolerationOpExists}}, MaxLifetime: 2 * time.Hour}
	pod, err := k.PodSpec(Job{ID: "8F0E7C9A-1111-4a52-9d1e-2b8f0a9c1d11-publish", Image: "ghcr.io/divmora/zenith:0.4.2"})
	if err != nil {
		t.Fatal(err)
	}
	if pod.Name != "zc-8f0e7c9a-1111-4a52-9d1e-2b8f0a9c1d11-publish" || len(pod.Name) > 63 || pod.Namespace != "zenith" {
		t.Errorf("name = %q", pod.Name)
	}
	s := pod.Spec
	if *s.AutomountServiceAccountToken || *s.EnableServiceLinks || s.RestartPolicy != corev1.RestartPolicyNever || s.ServiceAccountName != "zenith-sandbox" ||
		*s.ActiveDeadlineSeconds != 7200 || s.NodeSelector["pool"] != "agents" ||
		len(s.Tolerations) != 1 || s.Tolerations[0].Key != "agents" {
		t.Errorf("pod spec = %+v", s)
	}
	if sc := s.SecurityContext; !*sc.RunAsNonRoot || *sc.RunAsUser != 10001 || *sc.FSGroup != 10001 || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("pod security = %+v", sc)
	}
	c := s.Containers[0]
	if *c.SecurityContext.AllowPrivilegeEscalation || c.SecurityContext.Capabilities.Drop[0] != "ALL" {
		t.Errorf("container security = %+v", c.SecurityContext)
	}
	if got := c.Resources.Limits[corev1.ResourceMemory]; got.String() != "4Gi" {
		t.Errorf("memory = %s", got.String())
	}
	if *s.Volumes[0].EmptyDir.SizeLimit != c.Resources.Limits[corev1.ResourceEphemeralStorage] {
		t.Error("the workspace is not capped by ephemeral storage")
	}
	for _, e := range c.Env {
		t.Errorf("the pod spec carries env %s", e.Name)
	}
	if strings.Contains(strings.Join(c.Command, " "), "zenith ") {
		t.Errorf("command = %q", c.Command)
	}
	long := podName(strings.Repeat("a", 80))
	if len(long) > 63 || strings.HasSuffix(long, "-") {
		t.Errorf("long name = %q", long)
	}
	if _, err := (&Kubernetes{Memory: "lots"}).PodSpec(Job{ID: "x"}); err == nil {
		t.Error("a bad quantity was accepted")
	}
}

func TestQuantity(t *testing.T) {
	for in, want := range map[string]string{"4g": "4Gi", "512m": "512Mi", "4Gi": "4Gi", "2G": "2Gi"} {
		if q, err := Quantity(in, true); err != nil || q.String() != want {
			t.Errorf("Quantity(%q) = %s, %v", in, q.String(), err)
		}
	}
	if q, _ := Quantity("500m", false); q.String() != "500m" {
		t.Errorf("CPU 500m = %s", q.String())
	}
}

// TestEnvWrapper runs the wrapper in a real /bin/sh: values with quotes,
// spaces and newlines arrive intact, and never in the command line.
func TestEnvWrapper(t *testing.T) {
	env := map[string]string{"A": "it's a 'quoted' value", "B": "line1\nline2 $HOME `x`", "TOKEN": "secret-123"}
	dir := t.TempDir()
	cmd := withEnv(dir, "/bin/sh", "-c", `printf '%s|%s|%s|%s' "$A" "$B" "$TOKEN" "$(pwd)"`)
	if strings.Contains(strings.Join(cmd, " "), "secret-123") {
		t.Fatal("a value is in the command line")
	}
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Stdin = bytes.NewReader(envScript(env))
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if want := "it's a 'quoted' value|line1\nline2 $HOME `x`|secret-123|" + dir; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestKubeSandboxSteps(t *testing.T) {
	cs := fake.NewClientset()
	var calls [][]string
	var stdins []string
	k := &Kubernetes{Client: cs, Namespace: "zenith", StartTimeout: 3 * time.Second,
		ExtraEnv: map[string]string{"HTTPS_PROXY": "http://proxy:3128"}}
	k.exec = func(_ context.Context, pod string, cmd []string, stdin io.Reader, stdout, _ io.Writer) error {
		calls = append(calls, cmd)
		in := ""
		if stdin != nil {
			b, _ := io.ReadAll(stdin)
			in = string(b)
		}
		stdins = append(stdins, in)
		if cmd[len(cmd)-1] == "/workspace/checkpoint.json" {
			_, _ = stdout.Write([]byte(`{"v":1}`))
		}
		if len(cmd) > 5 && cmd[5] == "/usr/local/bin/zenith" {
			_, _ = stdout.Write([]byte("{\"seq\":1,\"type\":\"task_started\"}\n"))
			return &ExitError{Code: 30}
		}
		return nil
	}
	// The fake API never runs pods: mark it running once created.
	go func() {
		for range 100 {
			if p, err := cs.CoreV1().Pods("zenith").Get(context.Background(), "zc-t1", metav1.GetOptions{}); err == nil {
				p.Status.Phase = corev1.PodRunning
				_, _ = cs.CoreV1().Pods("zenith").UpdateStatus(context.Background(), p, metav1.UpdateOptions{})
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	ctx := context.Background()
	sb, err := k.Prepare(ctx, Job{ID: "t1", Image: "zenith:test", CloneURL: "https://github.com/acme/demo.git", AuthHeader: "Authorization: Basic c2VjcmV0", BaseBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(calls[0], " "), "c2VjcmV0") || !strings.Contains(stdins[0], "export GIT_CONFIG_VALUE_1='Authorization: Basic c2VjcmV0'") {
		t.Errorf("clone: cmd %q, stdin %q", calls[0], stdins[0])
	}
	if !strings.Contains(stdins[0], "export HTTPS_PROXY='http://proxy:3128'") {
		t.Errorf("the clone has no proxy: stdin %q", stdins[0])
	}
	if err := sb.WriteFile(ctx, "checkpoint.json", []byte("cp")); err != nil || stdins[1] != "cp" {
		t.Errorf("WriteFile: %v %q", err, stdins[1])
	}
	if b, err := sb.ReadFile(ctx, "checkpoint.json", 100); err != nil || string(b) != `{"v":1}` {
		t.Errorf("ReadFile = %q, %v", b, err)
	}
	var lines []string
	code, _, err := sb.Run(ctx, []string{"run", "--task", "x"}, map[string]string{"ANTHROPIC_API_KEY": "sk-ant"}, func(l []byte) { lines = append(lines, string(l)) })
	if err != nil || code != 30 || len(lines) != 1 {
		t.Errorf("Run = %d, %v, %q", code, err, lines)
	}
	run := calls[len(calls)-1]
	if strings.Contains(strings.Join(run, " "), "sk-ant") || !strings.Contains(stdins[len(stdins)-1], "sk-ant") || run[3] != Workspace {
		t.Errorf("run: cmd %q", run)
	}
	if err := sb.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CoreV1().Pods("zenith").Get(ctx, "zc-t1", metav1.GetOptions{}); err == nil {
		t.Error("the pod was not deleted")
	}
}

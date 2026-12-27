package executor

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// setupShell runs the setup's scripts for real, with a temporary folder in
// place of /workspace, /cache and the home directory.
type setupShell struct {
	t    *testing.T
	root string
}

func newSetupShell(t *testing.T) *setupShell {
	t.Helper()
	for _, tool := range []string{"bash", "git", "tar", "gzip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	s := &setupShell{t: t, root: t.TempDir()}
	for _, d := range []string{"cache", "home", "workspace/repo"} {
		if err := os.MkdirAll(filepath.Join(s.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.must(`git init -q -b main && git config user.email a@example.com && git config user.name A && git config commit.gpgsign false &&
echo one > tracked && echo lock > app.lock && printf 'ignored/\n' > .gitignore && git add . && git commit -qm one`)
	s.write("home/.profile", "from the image\n")
	return s
}

func (s *setupShell) path(p string) string { return filepath.Join(s.root, p) }

func (s *setupShell) write(p, data string) {
	s.t.Helper()
	if err := os.WriteFile(s.path(p), []byte(data), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *setupShell) read(p string) string {
	b, _ := os.ReadFile(s.path(p))
	return string(b)
}

func (s *setupShell) run(script string, args ...string) (string, int) {
	s.t.Helper()
	script = strings.NewReplacer("/workspace", s.path("workspace"), cacheDir, s.path("cache")).Replace(script)
	cmd := exec.Command("bash", append([]string{"-c", script, "_"}, args...)...)
	cmd.Dir = s.path("workspace/repo")
	cmd.Env = append(os.Environ(), "HOME="+s.path("home"))
	out, err := cmd.Output()
	if err != nil && cmd.ProcessState == nil {
		s.t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (s *setupShell) must(script string, args ...string) string {
	s.t.Helper()
	out, code := s.run(script, args...)
	if code != 0 {
		s.t.Fatalf("exit %d: %s", code, out)
	}
	return out
}

func TestSetupScripts(t *testing.T) {
	s := newSetupShell(t)
	s.write("workspace/"+setupFile, `echo out; echo err >&2
echo two > tracked
mkdir -p vendor ignored 'odd [dir]'
echo dep > vendor/dep; echo dep > ignored/dep; echo x > 'odd [dir]/a*b'; echo x > 'new file'
mkdir -p "$HOME/.cache/m" && echo mod > "$HOME/.cache/m/x"
git commit -qam "a commit by the script"
`)
	if out := s.must(setupScript); out != "out\nerr\n" {
		t.Errorf("output = %q", out)
	}
	// Even a commit by the script doesn't reach the agent's branch.
	if out := s.must(sealScript); strings.TrimSpace(out) != "tracked" {
		t.Errorf("put back %q", out)
	}
	clean := func(when string) {
		t.Helper()
		if out := s.must("git status --porcelain; git log --format=%s"); out != "one\n" {
			t.Errorf("%s: %q", when, out)
		}
		for p, want := range map[string]string{"tracked": "one\n", "vendor/dep": "dep\n", "ignored/dep": "dep\n", "odd [dir]/a*b": "x\n", "new file": "x\n"} {
			if got := s.read("workspace/repo/" + p); got != want {
				t.Errorf("%s: %s = %q", when, p, got)
			}
		}
		if s.read("home/.cache/m/x") != "mod\n" {
			t.Errorf("%s: the home directory's file is missing", when)
		}
	}
	clean("after the script")
	// The agent's own new files must still be seen.
	s.must("echo x > agent.go; git status --porcelain | grep -q agent.go && rm agent.go")

	s.write("cache/old.tgz", "old")
	pack := s.must(packScript)
	s.write("cache/t1.tmp", pack)
	s.must(commitScript, "k1", "t1.tmp")
	if out := s.must("ls " + cacheDir); out != "k1.tgz\n" {
		t.Errorf("cache = %q", out)
	}
	if out := s.must("tar -tzf " + cacheDir + "/k1.tgz"); strings.Contains(out, ".profile") || strings.Contains(out, "tracked") || strings.Contains(out, ".git/") {
		t.Errorf("the archive has more than the script's work:\n%s", out)
	}
	s.write("cache/bad.tmp", pack[:len(pack)/2])
	if _, code := s.run(commitScript, "k2", "bad.tmp"); code == 0 || s.read("cache/k1.tgz") == "" || s.read("cache/k2.tgz") != "" {
		t.Error("half an archive was kept")
	}

	// A new task: a fresh clone and home.
	s.must(`git clean -fdxq; rm -rf "$HOME/.cache"; : > .git/info/exclude`)
	if _, code := s.run(restoreScript, "other"); code != 3 {
		t.Errorf("no archive: exit %d", code)
	}
	s.must(restoreScript, "k1")
	if out := s.must(sealScript); strings.TrimSpace(out) != "" {
		t.Errorf("put back %q", out)
	}
	clean("after the restore")
}

func TestSetupScriptStopsAtTheFirstError(t *testing.T) {
	s := newSetupShell(t)
	s.write("workspace/"+setupFile, "echo before\nfalse | cat\necho after\n")
	if out, code := s.run(setupScript); code != 1 || out != "before\n" {
		t.Errorf("exit %d, %q", code, out)
	}
}

func TestSafeCache(t *testing.T) {
	for _, bad := range []string{"", "../x", "a b", "-rf", "A"} {
		if safeCache("ok-1", bad) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestPodSpecCache(t *testing.T) {
	spec := func(claim string, job Job) *corev1.Pod {
		t.Helper()
		pod, err := (&Kubernetes{Namespace: "zenith", CacheClaim: claim}).PodSpec(job)
		if err != nil {
			t.Fatal(err)
		}
		return pod
	}
	for name, pod := range map[string]*corev1.Pod{"no claim": spec("", Job{ID: "t", Cache: "r1", SaveCache: true}), "no cache": spec("c", Job{ID: "t"})} {
		if len(pod.Spec.Containers) != 1 || len(pod.Spec.Volumes) != 1 {
			t.Errorf("%s: %+v", name, pod.Spec)
		}
	}
	mount := func(c corev1.Container) *corev1.VolumeMount {
		for i, m := range c.VolumeMounts {
			if m.MountPath == cacheDir {
				return &c.VolumeMounts[i]
			}
		}
		return nil
	}
	// The container that runs the script and the agent can only read.
	pod := spec("claim", Job{ID: "t", Image: "i", Cache: "r1", SaveCache: true})
	if len(pod.Spec.Containers) != 2 || pod.Spec.Containers[1].Name != cacheContainer {
		t.Fatalf("containers = %+v", pod.Spec.Containers)
	}
	read, write := mount(pod.Spec.Containers[0]), mount(pod.Spec.Containers[1])
	if read == nil || !read.ReadOnly || read.SubPath != "r1" || write == nil || write.ReadOnly || write.SubPath != "r1" {
		t.Errorf("mounts = %+v, %+v", read, write)
	}
	if sc := pod.Spec.Containers[1].SecurityContext; *sc.AllowPrivilegeEscalation || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("security = %+v", sc)
	}
	if pod.Spec.ShareProcessNamespace != nil && *pod.Spec.ShareProcessNamespace {
		t.Error("the containers share their processes")
	}
	if pod = spec("claim", Job{ID: "t", Cache: "r1"}); len(pod.Spec.Containers) != 1 || mount(pod.Spec.Containers[0]) == nil {
		t.Errorf("a job that only reads: %+v", pod.Spec.Containers)
	}
}

// TestKubeSetup: the flow in a pod, with the scripts run by a real shell.
func TestKubeSetup(t *testing.T) {
	s := newSetupShell(t)
	cs := fake.NewClientset()
	var mu sync.Mutex // the archive is read and written at the same time
	var cmds []string
	k := &Kubernetes{Client: cs, Namespace: "zenith", StartTimeout: 3 * time.Second, CacheClaim: "claim"}
	cloned := false
	k.exec = func(ctx context.Context, pod string, cmd []string, stdin io.Reader, stdout, _ io.Writer) error {
		line := pod + ": " + strings.Join(cmd, " ")
		mu.Lock()
		cmds = append(cmds, line)
		skip := !cloned || strings.Contains(line, "kill -9 -1") // don't: this is the test's own machine
		cloned = true
		mu.Unlock()
		if skip {
			return nil
		}
		args := slices.Clone(cmd)
		for i := range args {
			args[i] = strings.NewReplacer("/workspace", s.path("workspace"), cacheDir, s.path("cache")).Replace(args[i])
		}
		c := exec.CommandContext(ctx, args[0], args[1:]...)
		c.Env = append(os.Environ(), "HOME="+s.path("home"))
		c.Stdout = stdout
		if stdin != nil {
			in, err := io.ReadAll(stdin)
			if err != nil {
				return err
			}
			c.Stdin = bytes.NewReader(in)
		}
		if err := c.Run(); err != nil {
			return &ExitError{Code: c.ProcessState.ExitCode()}
		}
		return nil
	}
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
	sb, err := k.Prepare(ctx, Job{ID: "t1", Image: "i", CloneURL: "https://github.com/a/b.git", BaseBranch: "main", Setup: true, Cache: "r1", SaveCache: true})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := sb.RestoreCache(ctx, "k1"); ok || err != nil {
		t.Errorf("RestoreCache = %v, %v", ok, err)
	}
	res, err := sb.Setup(ctx, "echo \"token $NPM_TOKEN $CI\"\necho x > tracked\necho dep > dep\n", map[string]string{"NPM_TOKEN": "s3cret-value"})
	if err != nil || res.ExitCode != 0 || res.Output != "token s3cret-value true\n" || !slices.Equal(res.Reverted, []string{"tracked"}) {
		t.Errorf("Setup = %+v, %v", res, err)
	}
	if err := sb.SaveCache(ctx, "k1"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(cmds, "\n")
	if strings.Contains(all, "s3cret-value") || !strings.Contains(all, "kill -9 -1") {
		t.Errorf("commands:\n%s", all)
	}
	for _, c := range cmds {
		if writes := strings.Contains(c, `cat > "$0"`) && strings.Contains(c, cacheDir); writes && !strings.HasPrefix(c, "zc-t1/cache: ") {
			t.Errorf("written outside the cache container: %s", c)
		}
	}
	s.must(`git clean -fdxq; : > .git/info/exclude`)
	if ok, err := sb.RestoreCache(ctx, "k1"); !ok || err != nil || s.read("workspace/repo/dep") != "dep\n" {
		t.Errorf("RestoreCache = %v, %v", ok, err)
	}
	if res, err := sb.Setup(ctx, "echo no; exit 7", nil); err != nil || res.ExitCode != 7 || res.Output != "no\n" {
		t.Errorf("a failing script = %+v, %v", res, err)
	}
}

// TestDockerSetup prepares a real sandbox, keeps the environment and finds it
// in the next one.
func TestDockerSetup(t *testing.T) {
	if os.Getenv("ZENITH_CONSOLE_TEST_DOCKER") == "" {
		t.Skip("set ZENITH_CONSOLE_TEST_DOCKER=1 to run against Docker")
	}
	image := os.Getenv("ZENITH_CONSOLE_TEST_IMAGE")
	if image == "" {
		image = "ghcr.io/divmora/zenith:0.5.0"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	d := &Docker{Network: "host", CPUs: "1", Memory: "1g", PIDs: 512}
	id := fmt.Sprintf("%d", time.Now().UnixNano())
	cache := "it-" + id
	defer func() {
		if err := d.DropCache(context.Background(), cache); err != nil {
			t.Error(err)
		}
		if out, _ := exec.Command("docker", "volume", "ls", "-q", "--filter", "name="+id).Output(); len(out) != 0 {
			t.Errorf("volumes left: %s", out)
		}
		if out, _ := exec.Command("docker", "ps", "-aq", "--filter", "name="+id).Output(); len(out) != 0 {
			t.Errorf("containers left: %s", out)
		}
	}()
	prepare := func(n string) Sandbox {
		t.Helper()
		sb, err := d.Prepare(ctx, Job{ID: "it-" + n + "-" + id, Image: image, CloneURL: "https://github.com/octocat/Hello-World.git", BaseBranch: "master",
			Setup: true, Cache: cache, SaveCache: true})
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	one := prepare("one")
	if ok, err := one.RestoreCache(ctx, "k1"); ok || err != nil {
		t.Errorf("RestoreCache with none = %v, %v", ok, err)
	}
	res, err := one.Setup(ctx, `id -u; echo "$TOKEN"; echo dep > dep; echo changed > README; mkdir -p ~/.cache/x; echo mod > ~/.cache/x/y; sleep 300 &`, map[string]string{"TOKEN": "s3cret-value"})
	if err != nil || res.ExitCode != 0 || !strings.HasSuffix(res.Output, "\ns3cret-value\n") || strings.HasPrefix(res.Output, "0\n") || !slices.Equal(res.Reverted, []string{"README"}) {
		t.Fatalf("Setup = %+v, %v", res, err)
	}
	if err := one.SaveCache(ctx, "k1"); err != nil {
		t.Fatal(err)
	}
	if res, err := one.Setup(ctx, "echo no; exit 7", nil); err != nil || res.ExitCode != 7 || res.Output != "no\n" {
		t.Errorf("a failing script = %+v, %v", res, err)
	}
	short, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	start := time.Now()
	if res, err := one.Setup(short, "echo started; sleep 300", nil); err == nil || res.Output != "started\n" || time.Since(start) > 20*time.Second {
		t.Errorf("a slow script = %+v, %v after %s", res, err, time.Since(start))
	}
	_ = one.Close(ctx)

	two := prepare("two")
	defer func() { _ = two.Close(context.Background()) }()
	if ok, err := two.RestoreCache(ctx, "k1"); !ok || err != nil {
		t.Fatalf("RestoreCache = %v, %v", ok, err)
	}
	res, err = two.Setup(ctx, "cat dep ~/.cache/x/y README; git status --porcelain; ls -d /cache 2>/dev/null || :", nil)
	if err != nil || res.Output != "dep\nmod\nHello World!\n" {
		t.Errorf("the kept environment = %+v, %v", res, err)
	}
}

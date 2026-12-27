package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

// Home is the home directory of zenith's image. The setup script's work is kept
// there and in the repository, nowhere else.
const Home = "/home/zenith"

// cacheDir is where a cache is mounted, and cacheContainer the container
// of a Kubernetes sandbox that may write to it.
const (
	cacheDir       = "/cache"
	cacheContainer = "cache"
)

// maxSetupOutput is how much of the end of a setup script's output is kept.
const maxSetupOutput = 64 << 10

// SetupResult is how a setup script ended.
type SetupResult struct {
	ExitCode int
	// Output is the end of what it wrote, stdout and stderr together. With
	// Truncated, the start is missing.
	Output    string
	Truncated bool
	// Reverted are the tracked files it had changed.
	Reverted []string
}

// setupFile is the script's name in /workspace.
const setupFile = "setup.sh"

// setupScript runs the script. The empty file marks the time: packScript
// takes what changed after it.
const setupScript = `git rev-parse HEAD > /workspace/.setup-head && : > /workspace/.setup-start && sleep 0.05 && exec bash -eo pipefail /workspace/` + setupFile + ` 2>&1`

// sealScript makes the work tree clean again, as zenith needs it: tracked
// files go back to the commit, new ones are ignored in this clone. It
// prints the files it put back.
const sealScript = `set -e
head=$(cat /workspace/.setup-head)
changed=$(git -c core.quotePath=false diff --name-only --no-ext-diff "$head" --)
[ -z "$changed" ] || git reset --quiet --hard "$head"
exclude=$(git rev-parse --git-path info/exclude)
mkdir -p "$(dirname "$exclude")"
git -c core.quotePath=false ls-files --others --exclude-standard --directory --no-empty-directory |
	sed 's/[][\\*?]/\\&/g; s|^|/|' >> "$exclude"
printf '%s\n' "$changed"
`

// packScript writes an archive of what the setup script left to stdout: the
// files of the home directory that changed since (by ctime, which archives
// that were unpacked can't set back) and everything in the repository that
// git doesn't track.
const packScript = `set -eo pipefail
{
	find "$HOME" -cnewer /workspace/.setup-start ! -type d -print0
	git ls-files -z --others --directory | sed -z 's|^|` + Workspace + `/|'
} | sed -z 's|^/*||' | tar -C / --null --files-from=- -cf - | gzip -1
`

// restoreScript unpacks the archive with key $1; exit 3: there is none.
const restoreScript = `f=` + cacheDir + `/$1.tgz
[ -f "$f" ] || exit 3
git rev-parse HEAD > /workspace/.setup-head && tar -xzf "$f" -C /
`

// commitScript makes the unfinished file $2 the archive with key $1, if it is
// complete, and removes the others.
const commitScript = `set -e
cd ` + cacheDir + `
gzip -t < "$2" || { rm -f "$2"; exit 1; }
mv "$2" "$1.tgz"
find . -maxdepth 1 -type f ! -name "$1.tgz" \( -name '*.tgz' -o -name '*.tmp' -mmin +1440 \) -delete
`

var cacheName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

func safeCache(names ...string) error {
	for _, n := range names {
		if !cacheName.MatchString(n) {
			return fmt.Errorf("executor: unsafe cache name %q", n)
		}
	}
	return nil
}

func lines(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '\n' })
}

// ---- Docker ----

func (s *dockerSandbox) homeVolume() string { return s.volume + "-home" }

// homeFlags mount the home directory's volume. Docker fills a new volume with
// what the image has there.
func (s *dockerSandbox) homeFlags() []string {
	if !s.job.Setup {
		return nil
	}
	return []string{"-v", s.homeVolume() + ":" + Home}
}

// Setup runs the setup script.
func (s *dockerSandbox) Setup(ctx context.Context, script string, env map[string]string) (SetupResult, error) {
	if !s.job.Setup {
		return SetupResult{}, errors.New("executor: the job has no setup")
	}
	if err := s.WriteFile(ctx, setupFile, []byte(script)); err != nil {
		return SetupResult{}, err
	}
	all := mergeEnv(env, s.env)
	name := s.name + "-setup"
	args := []string{"run", "--rm", "--name", name, "--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"-v", s.volume + ":/workspace", "-w", Workspace, "--label", "zenith-console.task=" + s.job.ID, "--entrypoint", "bash"}
	args = append(append(args, s.agentFlags()...), envFlags(all)...)
	args = append(args, s.job.Image, "-c", setupScript)
	out := newTail(maxSetupOutput)
	// As in Run: killing the client would leave the container running.
	cmd := s.d.cmd(context.WithoutCancel(ctx), all, args...)
	cmd.Stdout, cmd.Stderr = out, out
	stop := s.removeOnCancel(ctx, name)
	err := cmd.Run()
	stop()
	res := SetupResult{Output: out.String(), Truncated: out.cut}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee) && ee.ExitCode() != 125: // 125 is docker's own
		res.ExitCode = ee.ExitCode()
		return res, nil
	case err != nil:
		return res, &RunError{Step: "start the setup script", Message: lastLine(out.String())}
	}
	res.Reverted, err = s.seal(ctx)
	return res, err
}

func (s *dockerSandbox) seal(ctx context.Context) ([]string, error) {
	var out bytes.Buffer
	err := s.toolWith(ctx, s.homeFlags(), nil, &out, "clean up after the setup script", "sh", "-c", sealScript)
	return lines(out.String()), err
}

// dockerCache is the volume of a cache.
func dockerCache(name string) string { return "zc-cache-" + name }

// RestoreCache unpacks the saved environment.
func (s *dockerSandbox) RestoreCache(ctx context.Context, key string) (bool, error) {
	if s.job.Cache == "" {
		return false, nil
	}
	if err := safeCache(s.job.Cache, key); err != nil {
		return false, err
	}
	volume := dockerCache(s.job.Cache)
	if s.d.cmd(ctx, nil, "volume", "inspect", volume).Run() != nil {
		return false, ctx.Err()
	}
	flags := append(s.homeFlags(), "-v", volume+":"+cacheDir+":ro")
	// The exit code tells "none" from a failure.
	var out bytes.Buffer
	err := s.toolWith(ctx, flags, nil, &out, "restore the environment", "sh", "-c", `sh -c "$0" restore "$1" && echo ok || { [ $? = 3 ] && echo none; }`, restoreScript, key)
	if err != nil || strings.TrimSpace(out.String()) != "ok" {
		return false, err
	}
	_, err = s.seal(ctx)
	return err == nil, err
}

// SaveCache keeps the environment in the cache's volume, which the setup and
// zenith containers never mount.
func (s *dockerSandbox) SaveCache(ctx context.Context, key string) error {
	if s.job.Cache == "" || !s.job.SaveCache {
		return nil
	}
	if err := safeCache(s.job.Cache, key); err != nil {
		return err
	}
	const step = "save the environment"
	volume := dockerCache(s.job.Cache)
	if out, err := s.d.cmd(ctx, nil, "volume", "create", "--label", "zenith-console.cache="+s.job.Cache, volume).CombinedOutput(); err != nil {
		return &RunError{Step: step, Message: lastLine(string(out))}
	}
	// A new volume belongs to root. Mounted at /workspace once, it gets that
	// folder's owner from the image: the user the containers run as.
	if out, err := s.d.cmd(ctx, nil, "run", "--rm", "--network", "none", "--cap-drop", "ALL", "-v", volume+":/workspace",
		"--entrypoint", "true", s.job.Image).CombinedOutput(); err != nil {
		return &RunError{Step: step, Message: lastLine(string(out))}
	}
	flags := append(s.homeFlags(), "-v", volume+":"+cacheDir)
	tmp := s.name + ".tmp"
	return s.toolWith(ctx, flags, nil, io.Discard, step, "bash", "-ec",
		`bash -c "$0" > "`+cacheDir+`/$3" || { rm -f "`+cacheDir+`/$3"; exit 1; }; exec sh -c "$1" commit "$2" "$3"`, packScript, commitScript, key, tmp)
}

// DropCache removes a cache, when its repository is removed.
func (d *Docker) DropCache(ctx context.Context, name string) error {
	if err := safeCache(name); err != nil {
		return err
	}
	if out, err := d.cmd(ctx, nil, "volume", "rm", "-f", dockerCache(name)).CombinedOutput(); err != nil {
		return &RunError{Step: "remove the kept environment", Message: lastLine(string(out))}
	}
	return nil
}

// mergeEnv is the setup script's environment: env, and the sandbox's proxy
// variables, which win.
func mergeEnv(env, proxy map[string]string) map[string]string {
	all := map[string]string{"CI": "true"} // as zenith's commands have it
	for _, m := range []map[string]string{env, proxy} {
		for k, v := range m {
			all[k] = v
		}
	}
	return all
}

// ---- Kubernetes ----

// Setup runs the setup script.
func (s *kubeSandbox) Setup(ctx context.Context, script string, env map[string]string) (SetupResult, error) {
	if err := s.WriteFile(ctx, setupFile, []byte(script)); err != nil {
		return SetupResult{}, err
	}
	out := newTail(maxSetupOutput)
	err := s.k.run(ctx, s.pod, withEnv(Workspace, "bash", "-c", setupScript), bytes.NewReader(envScript(mergeEnv(env, s.env))), out, out)
	res := SetupResult{Output: out.String(), Truncated: out.cut}
	if ctx.Err() != nil {
		_ = s.Close(context.WithoutCancel(ctx)) // the only sure way to stop it
		return res, ctx.Err()
	}
	var ee *ExitError
	switch {
	case errors.As(err, &ee):
		res.ExitCode = ee.Code
		return res, nil
	case err != nil:
		return res, &RunError{Step: "run the setup script", Message: err.Error()}
	}
	// What it left running has the script's variables, secret ones too, and the
	// agent could read them: it runs in the same container. This stops
	// everything but the container's first process, which only waits.
	if err := s.k.run(ctx, s.pod, []string{"/bin/sh", "-c", "kill -9 -1 2>/dev/null; :"}, nil, io.Discard, io.Discard); err != nil {
		return res, &RunError{Step: "stop what the setup script left running", Message: err.Error()}
	}
	res.Reverted, err = s.seal(ctx)
	return res, err
}

func (s *kubeSandbox) inRepo(script string, args ...string) []string {
	return append([]string{"bash", "-c", `cd "$0" && exec bash -c "$@"`, Workspace, script, "_"}, args...)
}

func (s *kubeSandbox) seal(ctx context.Context) ([]string, error) {
	var out bytes.Buffer
	err := s.tool(ctx, "clean up after the setup script", nil, &out, s.inRepo(sealScript)...)
	return lines(out.String()), err
}

// RestoreCache unpacks the saved environment.
func (s *kubeSandbox) RestoreCache(ctx context.Context, key string) (bool, error) {
	if s.job.Cache == "" || s.k.CacheClaim == "" {
		return false, nil
	}
	if err := safeCache(s.job.Cache, key); err != nil {
		return false, err
	}
	errBuf := newTail(4 << 10)
	err := s.k.run(ctx, s.pod, s.inRepo(restoreScript, key), nil, io.Discard, errBuf)
	var ee *ExitError
	switch {
	case errors.As(err, &ee) && ee.Code == 3:
		return false, nil
	case errors.As(err, &ee):
		return false, &RunError{Step: "restore the environment", Message: lastLine(errBuf.String())}
	case err != nil:
		return false, &RunError{Step: "restore the environment", Message: err.Error()}
	}
	_, err = s.seal(ctx)
	return err == nil, err
}

// SaveCache sends the environment through the console to the pod's cache
// container, the only one that can write to the claim.
func (s *kubeSandbox) SaveCache(ctx context.Context, key string) error {
	if s.job.Cache == "" || !s.job.SaveCache || s.k.CacheClaim == "" {
		return nil
	}
	if err := safeCache(s.job.Cache, key); err != nil {
		return err
	}
	const step = "save the environment"
	tmp := cacheDir + "/" + s.pod + ".tmp"
	pr, pw := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := s.tool(ctx, step, nil, pw, s.inRepo(packScript)...)
		_ = pw.CloseWithError(err) // nil: the end of the archive
		packed <- err
	}()
	errBuf := newTail(4 << 10)
	err := s.k.runIn(ctx, s.pod, cacheContainer, []string{"/bin/sh", "-c", `cat > "$0"`, tmp}, pr, io.Discard, errBuf)
	_ = pr.CloseWithError(io.ErrClosedPipe)
	if perr := <-packed; perr != nil {
		return perr
	}
	if err == nil {
		err = s.k.runIn(ctx, s.pod, cacheContainer, []string{"/bin/sh", "-c", commitScript, "commit", key, s.pod + ".tmp"}, nil, io.Discard, errBuf)
	}
	if err != nil {
		return &RunError{Step: step, Message: err.Error() + ": " + lastLine(errBuf.String())}
	}
	return nil
}

package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/config"
	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/secrets"
	"github.com/divmora/zenith-console/internal/store"
)

// RepoSecretPrefix starts the names of the console's variables that a
// repository's secrets may use, so that no other secret of the console (a code
// host token, a model key) can be sent to a sandbox.
const RepoSecretPrefix = "ZENITH_REPO_SECRET_"

// Limits of a repository's environment.
const (
	maxSetupScript = 64 << 10
	maxVariables   = 100
	maxVariable    = 32 << 10
)

var (
	repoVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	imageName   = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._:/@-]{0,254}$`)
)

// ValidImage reports whether s can be the name of a container image.
func ValidImage(s string) bool { return imageName.MatchString(s) }

// CheckEnvironment checks a repository's environment before it is saved.
// getenv reads the console's environment.
func CheckEnvironment(e store.RepoEnvironment, images []string, getenv func(string) string) error {
	if e.Image != "" && !slices.Contains(images, e.Image) {
		return fmt.Errorf("the image %q is not one of the allowed sandbox images", e.Image)
	}
	if len(e.SetupScript) > maxSetupScript {
		return fmt.Errorf("the setup script is longer than %d KB: keep it in the repository and call it", maxSetupScript>>10)
	}
	if strings.ContainsRune(e.SetupScript, 0) {
		return errors.New("the setup script has a NUL character")
	}
	if len(e.Variables) > maxVariables {
		return fmt.Errorf("at most %d variables", maxVariables)
	}
	seen := map[string]bool{}
	for _, v := range e.Variables {
		if err := checkVariable(v, getenv); err != nil {
			return err
		}
		if seen[v.Name] {
			return fmt.Errorf("the variable %s is there twice", v.Name)
		}
		seen[v.Name] = true
	}
	return nil
}

func checkVariable(v store.RepoVariable, getenv func(string) string) error {
	switch {
	case !repoVarName.MatchString(v.Name):
		return fmt.Errorf("%q can't be the name of a variable: use letters, digits and _", v.Name)
	case models.EnvReserved(v.Name):
		return fmt.Errorf("the variable %s is taken: zenith reads it to reach the model", v.Name)
	// The docker client, which the variables pass through, reads some too.
	case v.Name == "HOME" || v.Name == "PATH" || strings.HasPrefix(v.Name, "ZENITH_") || strings.HasPrefix(v.Name, "DOCKER_") ||
		strings.HasPrefix(v.Name, "LD_") || config.ProxyVar(v.Name):
		return fmt.Errorf("the variable %s can't be set for a repository: the sandbox itself depends on it", v.Name)
	case v.SecretEnv == "" && (len(v.Value) > maxVariable || strings.ContainsRune(v.Value, 0)):
		return fmt.Errorf("the value of %s is longer than %d KB or has a NUL character", v.Name, maxVariable>>10)
	case v.SecretEnv == "":
		return nil
	case v.Value != "":
		return fmt.Errorf("the variable %s has a value and the name of a secret: give one of them", v.Name)
	case !repoVarName.MatchString(v.SecretEnv) || !strings.HasPrefix(v.SecretEnv, RepoSecretPrefix) || v.SecretEnv == RepoSecretPrefix:
		return fmt.Errorf("the secret of %s must be a variable of the console named %s<NAME>, so that no other secret of the console can reach a sandbox", v.Name, RepoSecretPrefix)
	}
	switch n := len(strings.TrimSpace(getenv(v.SecretEnv))); {
	case n == 0:
		return fmt.Errorf("the variable %s needs %s, which is not set in the console's environment: set it and restart the console", v.Name, v.SecretEnv)
	case n < secrets.MinHidden:
		return fmt.Errorf("%s is shorter than %d characters, too short to be hidden in what the console shows", v.SecretEnv, secrets.MinHidden)
	}
	return nil
}

// environment is a repository's environment as one task uses it. The zero
// value is a repository without one.
type environment struct {
	store.RepoEnvironment
	repo store.Repo
	// setup and agent are the variables of the script and of zenith.
	setup, agent map[string]string
	hidden       *secrets.Hidden
}

// environment reads what task t's sandbox needs. A scan only reads the code: it
// gets no setup and no variables.
func (r *Runner) environment(ctx context.Context, t store.Task) (environment, error) {
	if t.RepoID == "" || t.Kind == store.KindScan {
		return environment{}, nil
	}
	repo, err := r.Store.GetRepo(ctx, t.RepoID)
	if err != nil {
		return environment{}, fmt.Errorf("read the repository's environment: %w", err)
	}
	e := environment{RepoEnvironment: repo.Environment, repo: repo, setup: map[string]string{}, agent: map[string]string{}}
	hide := map[string]string{}
	for _, v := range e.Variables {
		// Again: the console's variables may have changed since it was saved.
		if err := checkVariable(v, r.Getenv); err != nil {
			return environment{}, err
		}
		value := v.Value
		if v.SecretEnv != "" {
			value = r.Getenv(v.SecretEnv)
			hide[v.Name] = value
		}
		e.setup[v.Name] = value
		if v.SecretEnv == "" || v.Agent {
			e.agent[v.Name] = value
		}
	}
	e.hidden = secrets.NewHidden(hide)
	return e, nil
}

// job adds what the environment needs of the sandbox.
func (e environment) job(j executor.Job, t store.Task) executor.Job {
	if e.SetupScript != "" {
		j.Setup, j.Cache, j.SaveCache = true, e.repo.ID, e.saves(t)
	}
	return j
}

// saves reports whether t may save the prepared environment. Other tasks
// trust it, so it only comes from the default branch: on another one, the
// code that the script runs may be the agent's own.
func (e environment) saves(t store.Task) bool {
	return t.Kind != store.KindRevise && t.ResumeAction == "" && t.BaseBranch == e.repo.DefaultBranch
}

// lockFiles say which dependencies a repository uses. Their contents are part
// of the cache key.
var lockFiles = []string{
	"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "deno.lock",
	"go.sum", "go.work.sum", "Cargo.lock", "composer.lock", "Gemfile.lock", "mix.lock", "pubspec.lock", "flake.lock",
	"poetry.lock", "uv.lock", "pdm.lock", "Pipfile.lock", "requirements*.txt", "pyproject.toml",
	"pom.xml", "build.gradle", "build.gradle.kts", "gradle.lockfile", "libs.versions.toml", "gradle-wrapper.properties", "packages.lock.json",
	".tool-versions", ".nvmrc", ".node-version", ".python-version", ".ruby-version", "rust-toolchain.toml",
}

// cacheLifetime bounds how old a prepared environment gets, for what its key
// doesn't show: a script in the repository that the setup script calls, a
// new version of an image tag or a package.
const cacheLifetime = 7 * 24 * time.Hour

// cacheKey changes with everything that the prepared environment depends on.
func (r *Runner) cacheKey(ctx context.Context, sb executor.Sandbox, t store.Task, e environment) (string, error) {
	args := []string{"ls-files", "-s", "--"}
	for _, f := range lockFiles {
		args = append(args, ":(top,glob)**/"+f)
	}
	locks, err := sb.Git(ctx, args...) // their paths and hashes
	if err != nil {
		return "", err
	}
	b, err := json.Marshal([]any{t.Image, e.SetupScript, e.Variables, locks, r.Now().Unix() / int64(cacheLifetime.Seconds())})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16]), nil
}

// EventSetup is the type of the console's own events about the setup script.
// They stand among zenith's, in the same numbering.
const EventSetup = "setup"

// Setup states.
const (
	setupRunning = "running"
	setupDone    = "done"
	setupFailed  = "failed"
	setupCached  = "cached" // a kept environment was used instead
)

// setupEvent is what an EventSetup event says.
type setupEvent struct {
	State      string `json:"state"`
	ExitCode   int    `json:"exit_code,omitempty"`
	Output     string `json:"output,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	// Reverted are the tracked files the script had changed.
	Reverted []string `json:"reverted,omitempty"`
}

// prepareEnvironment runs the repository's setup script in the sandbox, or
// restores what it left the last time.
func (r *Runner) prepareEnvironment(ctx context.Context, sb executor.Sandbox, t store.Task, e environment) error {
	if e.SetupScript == "" {
		return nil
	}
	log := r.Log.With("task", t.ID, "repo", t.RepoPath)
	start := time.Now()
	emit := func(ev setupEvent) {
		if ev.State != setupRunning {
			ev.DurationMS = time.Since(start).Milliseconds()
		}
		if err := r.addSetupEvent(context.WithoutCancel(ctx), t.ID, ev); err != nil {
			log.Warn("store event", "error", err)
		}
	}
	key, err := r.cacheKey(ctx, sb, t, e)
	if err != nil {
		return err
	}
	if t.Kind != store.KindSetup {
		ok, err := sb.RestoreCache(ctx, key)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			log.Warn("the kept environment could not be used: running the setup script", "error", e.hidden.Text(err.Error()))
		}
		if ok {
			emit(setupEvent{State: setupCached})
			return nil
		}
	}
	emit(setupEvent{State: setupRunning})
	// Half of the task's time at most, so the agent has some left.
	limit := r.Cfg.TaskTimeout / 2
	sctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	res, err := sb.Setup(sctx, e.SetupScript, e.setup)
	out := setupEvent{State: setupDone, ExitCode: res.ExitCode, Output: e.output(res), Truncated: res.Truncated}
	for _, f := range res.Reverted[:min(len(res.Reverted), 50)] {
		out.Reverted = append(out.Reverted, e.hidden.Text(f))
	}
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case sctx.Err() != nil:
		err = fmt.Errorf("the setup script was stopped after %s", limit)
	case err == nil && res.ExitCode != 0:
		err = fmt.Errorf("the setup script failed with exit code %d: %s", res.ExitCode, lastLine(out.Output))
	}
	if err != nil {
		out.State = setupFailed
		emit(out)
		return err
	}
	emit(out)
	if e.saves(t) {
		if err := sb.SaveCache(ctx, key); err != nil && ctx.Err() == nil {
			log.Warn("the prepared environment could not be kept: the next task runs the setup script again", "error", e.hidden.Text(err.Error()))
		}
	}
	return ctx.Err()
}

var terminalCodes = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// output is what the script wrote, without secrets and terminal codes.
func (e environment) output(res executor.SetupResult) string {
	s := terminalCodes.ReplaceAllString(res.Output, "")
	s = strings.ToValidUTF8(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\x00", ""), "\uFFFD")
	if res.Truncated && e.hidden.Any() {
		// The cut may have left the end of a secret at the start.
		s = s[min(len(s), e.hidden.Longest()):]
		if _, rest, ok := strings.Cut(s, "\n"); ok {
			s = rest
		}
	}
	return secrets.NewRedactor().Redact(e.hidden.Text(s))
}

func (r *Runner) addSetupEvent(ctx context.Context, taskID string, ev setupEvent) error {
	last, err := r.Store.LastEventSeq(ctx, taskID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"v": 1, "seq": last + 1, "time": r.Now().UTC(), "type": EventSetup, "setup": ev})
	if err != nil {
		return err
	}
	if err := r.Store.AddEvent(ctx, taskID, store.TaskEvent{Seq: last + 1, Type: EventSetup, Data: data}); err != nil {
		return err
	}
	r.Hub.Notify(taskID)
	return nil
}

// checkImage finishes a setup task: the image must have a zenith that starts.
func (r *Runner) checkImage(ctx context.Context, sb executor.Sandbox, t store.Task) error {
	code, logs, err := sb.Run(ctx, []string{"version"}, nil, func([]byte) {})
	if err == nil && code != 0 {
		err = errors.New(lastLine(logs))
	}
	if err != nil {
		return fmt.Errorf("zenith doesn't start in the image %s, which must be built on zenith's: %w", t.Image, err)
	}
	return nil
}

// secretInChange returns the name of a repository secret that the lines a
// commit adds or its messages contain, or "".
func (e environment) secretInChange(diff, messages string) string {
	for l := range strings.Lines(diff) {
		if strings.HasPrefix(l, "+") {
			if n := e.hidden.Found(l); n != "" {
				return n
			}
		}
	}
	return e.hidden.Found(messages)
}

// DropCache removes a repository's kept environment in the background, when
// the repository is removed or has no setup script any more. Only the Docker
// executor can: on Kubernetes the folder stays in the claim.
func (r *Runner) DropCache(repoID string) {
	x, ok := r.Exec.(interface {
		DropCache(ctx context.Context, name string) error
	})
	if !ok {
		return
	}
	r.init()
	ctx := r.baseCtx()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := x.DropCache(ctx, repoID); err != nil {
			r.Log.Warn("remove the kept environment", "repo", repoID, "error", err)
		}
	}()
}

package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

const (
	npmSecret = "npm-Secret/value1"
	apiSecret = "api\"Secret+value2"
)

// environmentEnv is a repository with a script, a plain variable, a secret for the
// script and one for the agent too.
func environmentEnv(t *testing.T) *env {
	t.Helper()
	e := setup(t, nil, map[string]string{"GH_TOKEN": "ghs_secrettoken", "AWS_REGION": "us-east-1",
		"ZENITH_REPO_SECRET_NPM": npmSecret, "ZENITH_REPO_SECRET_API": apiSecret})
	e.setEnv(t, store.RepoEnvironment{Image: "zenith-php:1", SetupScript: "composer install", Variables: []store.RepoVariable{
		{Name: "APP_ENV", Value: "test"}, {Name: "NPM_TOKEN", SecretEnv: "ZENITH_REPO_SECRET_NPM"}, {Name: "API_KEY", SecretEnv: "ZENITH_REPO_SECRET_API", Agent: true}}})
	return e
}

func (e *env) setEnv(t *testing.T, x store.RepoEnvironment) {
	t.Helper()
	if _, err := e.st.SetRepoEnvironment(context.Background(), e.repo.ID, x); err != nil {
		t.Fatal(err)
	}
}

func (e *env) events(t *testing.T, id string) (types []string, all string) {
	t.Helper()
	evs, err := e.st.ListEvents(context.Background(), id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i, x := range evs {
		if x.Seq != i+1 || !json.Valid(x.Data) {
			t.Errorf("event %d: seq %d, %s", i, x.Seq, x.Data)
		}
		types = append(types, x.Type)
		all += string(x.Data) + "\n"
	}
	return types, all
}

func TestSetupRunsBeforeTheAgent(t *testing.T) {
	e := environmentEnv(t)
	e.fake.Default = executortest.Script{Lines: [][]byte{ev(1, "task_started", nil), resultEvent(2, "done", false)},
		Setup: executor.SetupResult{Output: "\x1b[32mlogged in\x1b[0m with " + npmSecret + "\n", Reverted: []string{"composer.lock"}}}
	tk := e.task(t, nil)
	e.start(t)
	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskDone || got.Image != "zenith-php:1" {
		t.Fatalf("task = %+v", got)
	}
	job := e.fake.JobsSeen()[0]
	if !job.Setup || job.Cache != e.repo.ID || !job.SaveCache || job.Image != "zenith-php:1" {
		t.Errorf("job = %+v", job)
	}
	setups, _, saved := e.fake.SetupsSeen()
	if len(setups) != 1 || setups[0].Script != "composer install" || len(saved) != 1 {
		t.Fatalf("setups = %+v, saved = %q", setups, saved)
	}
	if v := setups[0].Env; len(v) != 3 || v["APP_ENV"] != "test" || v["NPM_TOKEN"] != npmSecret || v["API_KEY"] != apiSecret {
		t.Errorf("the script's variables = %v", v)
	}
	call := e.fake.CallsSeen()[0]
	if _, ok := call.Env["NPM_TOKEN"]; ok || call.Env["API_KEY"] != apiSecret || call.Env["APP_ENV"] != "test" || call.Env["AWS_REGION"] != "us-east-1" {
		t.Errorf("zenith's variables = %v", call.Env)
	}
	// Only the repository's variables are named: never the model's.
	if i := slices.Index(call.Args, "--pass-env"); i < 0 || call.Args[i+1] != "API_KEY,APP_ENV" {
		t.Errorf("args = %q", call.Args)
	}
	types, all := e.events(t, tk.ID)
	if want := []string{"setup", "setup", "task_started", "task_finished"}; !slices.Equal(types, want) {
		t.Errorf("events = %q", types)
	}
	if !strings.Contains(all, `"output":"logged in with [REDACTED]\n"`) || !strings.Contains(all, `"reverted":["composer.lock"]`) || strings.Contains(all, npmSecret) {
		t.Errorf("events:\n%s", all)
	}
}

func TestFailingSetupStopsTheTask(t *testing.T) {
	for name, tt := range map[string]struct {
		script executortest.Script
		want   string
	}{
		"exit code":  {executortest.Script{Setup: executor.SetupResult{ExitCode: 2, Output: "installing\nno such package " + npmSecret + "\n"}}, "the setup script failed with exit code 2: no such package [REDACTED]"},
		"no sandbox": {executortest.Script{SetupErr: &executor.RunError{Step: "start the setup script", Message: "bash not found"}}, "bash not found"},
		"timeout":    {executortest.Script{SetupErr: context.DeadlineExceeded}, "the setup script was stopped after 100ms"},
	} {
		t.Run(name, func(t *testing.T) {
			e := environmentEnv(t)
			e.r.Cfg.TaskTimeout = time.Minute
			if name == "timeout" {
				e.r.Cfg.TaskTimeout = 200 * time.Millisecond
			}
			e.fake.Default = tt.script
			tk := e.task(t, func(tk *store.Task) { tk.ApprovePlan = true })
			e.start(t)
			got := e.wait(t, tk.ID, finished)
			if got.Status != store.TaskError || !strings.Contains(got.Error, tt.want) || strings.Contains(got.Error, npmSecret) {
				t.Errorf("task = %s %q", got.Status, got.Error)
			}
			if n := len(e.fake.CallsSeen()); n != 0 {
				t.Errorf("zenith ran %d times", n)
			}
			if _, _, saved := e.fake.SetupsSeen(); len(saved) != 0 || e.fake.ClosedCount() != 1 {
				t.Errorf("saved %q, closed %d", saved, e.fake.ClosedCount())
			}
			if _, all := e.events(t, tk.ID); !strings.Contains(all, `"state":"failed"`) || strings.Contains(all, npmSecret) {
				t.Errorf("events:\n%s", all)
			}
		})
	}
}

func TestKeptEnvironment(t *testing.T) {
	done := executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}, Cached: true}
	run := func(t *testing.T, e *env, mod func(*store.Task)) (restored, saved []string, setups int) {
		t.Helper()
		tk := e.task(t, mod)
		e.wait(t, tk.ID, finished)
		s, r, v := e.fake.SetupsSeen()
		return r, v, len(s)
	}
	e := environmentEnv(t)
	e.fake.Default = done
	e.start(t)
	r1, _, setups := run(t, e, nil)
	r2, _, _ := run(t, e, nil)
	if setups != 0 || len(r2) != 2 || r1[0] != r2[1] {
		t.Fatalf("restored %q with %d setups", r2, setups)
	}
	seen := map[string]bool{r2[0]: true}
	fresh := func(what string) {
		t.Helper()
		r, _, _ := run(t, e, nil)
		if k := r[len(r)-1]; seen[k] {
			t.Errorf("%s: the same key", what)
		} else {
			seen[k] = true
		}
	}
	e.fake.Default.GitOut = "100644 aaaa 0\tcomposer.lock\n"
	fresh("another lock file")
	x := store.RepoEnvironment{Image: "zenith-php:1", SetupScript: "composer install --no-dev"}
	e.setEnv(t, x)
	fresh("another script")
	x.Image = "zenith-php:2"
	e.setEnv(t, x)
	fresh("another image")
	x.Variables = []store.RepoVariable{{Name: "APP_ENV", Value: "ci"}}
	e.setEnv(t, x)
	fresh("another variable")

	// Only the default branch's environment is kept for others, and a test
	// always starts from scratch.
	e.fake.Default.Cached = false
	if _, saved, n := run(t, e, func(tk *store.Task) { tk.BaseBranch = "feature" }); n != 1 || len(saved) != 0 {
		t.Errorf("another branch: %d setups, saved %q", n, saved)
	}
	e.fake.Default.Cached = true
	r, saved, n := run(t, e, func(tk *store.Task) { tk.Kind = store.KindSetup })
	if n != 2 || len(saved) != 1 || !seen[saved[0]] || len(r) != 6 {
		t.Errorf("a test: %d setups, saved %q, restored %d", n, saved, len(r))
	}
}

func TestSetupTask(t *testing.T) {
	e := environmentEnv(t)
	e.r.Cfg.DefaultModel = ""
	tk := e.task(t, func(tk *store.Task) { tk.Kind, tk.Prompt = store.KindSetup, "Test the setup" })
	e.start(t)
	if got := e.wait(t, tk.ID, finished); got.Status != store.TaskDone || got.Error != "" {
		t.Errorf("task = %s %q", got.Status, got.Error)
	}
	if c := e.fake.CallsSeen(); len(c) != 1 || !slices.Equal(c[0].Args, []string{"version"}) || len(c[0].Env) != 0 {
		t.Errorf("calls = %+v", c)
	}
	e.fake.Default = executortest.Script{RunErr: errors.New("no such file: zenith")}
	tk = e.task(t, func(tk *store.Task) { tk.Kind = store.KindSetup })
	if got := e.wait(t, tk.ID, finished); got.Status != store.TaskError || !strings.Contains(got.Error, "zenith doesn't start in the image zenith-php:1") {
		t.Errorf("an image without zenith: %s %q", got.Status, got.Error)
	}
}

func TestScansGetNoEnvironment(t *testing.T) {
	e := environmentEnv(t)
	e.fake.Default = executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}
	tk := e.task(t, func(tk *store.Task) { tk.Kind = store.KindScan })
	e.start(t)
	e.wait(t, tk.ID, finished)
	setups, _, _ := e.fake.SetupsSeen()
	if c := e.fake.CallsSeen()[0]; len(setups) != 0 || len(c.Env) != 1 || slices.Contains(c.Args, "--pass-env") || e.fake.JobsSeen()[0].Setup {
		t.Errorf("setups %d, call %+v", len(setups), c)
	}
}

// TestSecretsStayHidden: an agent that prints its secret, and one that
// commits it.
func TestSecretsStayHidden(t *testing.T) {
	e := environmentEnv(t)
	var res map[string]any
	_ = json.Unmarshal(resultEvent(3, "done", true), &res)
	res["result"].(map[string]any)["summary"] = "Used " + apiSecret
	last, _ := json.Marshal(res)
	lines := [][]byte{ev(1, "tool_result", map[string]any{"tool": map[string]any{"name": "run_command", "output": "API_KEY=" + apiSecret}}),
		ev(2, "assistant_text", map[string]any{"text": "I see " + apiSecret}), last}
	e.fake.Default = executortest.Script{Lines: lines, Bundle: []byte("bundle"), Diff: "+++ b/x\n+clean\n-" + apiSecret + "\n"}
	e.start(t)
	check := func(tk store.Task) {
		t.Helper()
		diff, _ := e.st.TaskDiff(context.Background(), tk.ID)
		_, all := e.events(t, tk.ID)
		for what, s := range map[string]string{"diff": diff, "events": all, "result": string(tk.Result), "error": tk.Error} {
			if strings.Contains(s, "Secret+value2") {
				t.Errorf("the %s has the secret: %s", what, s)
			}
		}
	}
	got := e.wait(t, e.task(t, nil).ID, finished)
	if got.Status != store.TaskDone || !got.HasBundle || !strings.Contains(string(got.Result), "Used [REDACTED]") {
		t.Errorf("task = %+v", got)
	}
	check(got)

	for name, s := range map[string]executortest.Script{
		"in a file":    {Lines: lines, Bundle: []byte("bundle"), Diff: "+++ b/.env\n+API_KEY=" + apiSecret + "\n"},
		"in a message": {Lines: lines, Bundle: []byte("bundle"), Diff: "+++ b/x\n+clean\n", GitOut: "Add x with " + apiSecret},
	} {
		e.fake.Default = s
		got := e.wait(t, e.task(t, nil).ID, finished)
		if got.Status != store.TaskError || got.HasBundle || got.CommitSHA != "" || !strings.Contains(got.Error, "contains the value of the repository's secret API_KEY") {
			t.Errorf("%s: %+v", name, got)
		}
		check(got)
	}
}

func TestMissingSecretStopsTheTask(t *testing.T) {
	e := environmentEnv(t)
	e.setEnv(t, store.RepoEnvironment{Variables: []store.RepoVariable{{Name: "X", SecretEnv: "ZENITH_REPO_SECRET_GONE"}}})
	tk := e.task(t, nil)
	e.start(t)
	if got := e.wait(t, tk.ID, finished); got.Status != store.TaskError || !strings.Contains(got.Error, "X needs ZENITH_REPO_SECRET_GONE, which is not set") || len(e.fake.JobsSeen()) != 0 {
		t.Errorf("task = %s %q", got.Status, got.Error)
	}
}

func TestCheckEnvironment(t *testing.T) {
	getenv := func(k string) string {
		return map[string]string{"ZENITH_REPO_SECRET_A": "long enough", "ZENITH_REPO_SECRET_S": "short", "GH_TOKEN": "ghs_secrettoken"}[k]
	}
	v := func(vs ...store.RepoVariable) store.RepoEnvironment { return store.RepoEnvironment{Variables: vs} }
	for want, e := range map[string]store.RepoEnvironment{
		"":                        {Image: "zenith-php:1", SetupScript: "make deps", Variables: []store.RepoVariable{{Name: "A", SecretEnv: "ZENITH_REPO_SECRET_A"}, {Name: "GOPROXY", Value: ""}}},
		"not one of the allowed":  {Image: "evil:1"},
		"longer than 64 KB":       {SetupScript: strings.Repeat("x", maxSetupScript+1)},
		"NUL character":           {SetupScript: "a\x00"},
		"there twice":             v(store.RepoVariable{Name: "A"}, store.RepoVariable{Name: "A"}),
		"can't be the name":       v(store.RepoVariable{Name: "A-B"}),
		"reads it to reach":       v(store.RepoVariable{Name: "ANTHROPIC_API_KEY", Value: "x"}),
		"variable AWS_PROFILE is": v(store.RepoVariable{Name: "AWS_PROFILE", Value: "x"}),
		"sandbox itself":          v(store.RepoVariable{Name: "DOCKER_HOST", Value: "x"}),
		"https_proxy can't":       v(store.RepoVariable{Name: "https_proxy", Value: "x"}),
		"give one of them":        v(store.RepoVariable{Name: "A", Value: "x", SecretEnv: "ZENITH_REPO_SECRET_A"}),
		"no other secret":         v(store.RepoVariable{Name: "A", SecretEnv: "GH_TOKEN"}),
		"is not set":              v(store.RepoVariable{Name: "A", SecretEnv: "ZENITH_REPO_SECRET_B"}),
		"too short":               v(store.RepoVariable{Name: "A", SecretEnv: "ZENITH_REPO_SECRET_S"}),
	} {
		err := CheckEnvironment(e, []string{"zenith-php:1"}, getenv)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestTruncatedSetupOutput(t *testing.T) {
	e := environmentEnv(t)
	x, err := e.r.environment(context.Background(), store.Task{RepoID: e.repo.ID})
	if err != nil {
		t.Fatal(err)
	}
	// The cut left the end of the secret.
	got := x.output(executor.SetupResult{Output: npmSecret[5:] + " used\n" + strings.Repeat("line\n", 20), Truncated: true})
	if strings.Contains(got, npmSecret[5:]) || !strings.HasSuffix(got, "line\nline\n") {
		t.Errorf("output = %q", got)
	}
}

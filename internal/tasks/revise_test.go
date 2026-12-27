package tasks

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

// pullRequest is pull request number, opened by a task of e's repository.
func (e *env) pullRequest(t *testing.T, number int) store.PullRequest {
	t.Helper()
	ctx := context.Background()
	tk := e.task(t, nil)
	if err := e.st.FinishTask(ctx, tk.ID, store.Finish{Status: store.TaskDone, Branch: "zenith/add-readme", CommitSHA: "c1", Bundle: []byte("b")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.StartPublish(ctx, tk.ID, "dev", false); err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishPublish(ctx, tk.ID, store.PublishOutcome{URL: "https://github.com/divmora/demo/pull/12", Number: number}); err != nil {
		t.Fatal(err)
	}
	pr, err := e.st.FindPullRequest(ctx, e.repo.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

func TestReviseUpdatesPullRequest(t *testing.T) {
	e := setup(t, nil, nil)
	pr := e.pullRequest(t, 12)
	e.fake.Script = func(j executor.Job) executortest.Script {
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{Lines: [][]byte{[]byte(`{"url":"https://github.com/divmora/demo/pull/12","number":12}`)}}
		}
		return executortest.Script{Lines: [][]byte{resultEvent(1, "done", true)}, Diff: "d", Bundle: []byte("b")}
	}
	tk, err := e.st.StartRevise(context.Background(), pr.ID, store.Task{Source: store.SourceCI, Prompt: "Fix it", CreatedBy: "zenith-console"}, store.ReviseInput{
		Comments: []store.ReviewComment{{Comment: protocol.Comment{ID: "5", Body: "rename this"}, ReplyTo: "77"}},
		Logs:     []store.CILog{{Name: "Unit tests (1.27) / ../é", Text: "FAIL"}, {Name: "…", Text: "boom"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.start(t)
	got := e.wait(t, tk.ID, func(tk store.Task) bool { return tk.PublishState == store.PublishDone })
	if got.Status != store.TaskDone || got.PublishedBy != "zenith-console" || got.PRNumber != 12 {
		t.Errorf("task = %+v", got)
	}
	jobs, calls := e.fake.JobsSeen(), e.fake.CallsSeen()
	if len(jobs) != 2 || jobs[0].BaseBranch != "zenith/add-readme" || jobs[0].Into != "main" || jobs[1].BaseBranch != "zenith/add-readme" || jobs[1].Commit != "1111111" {
		t.Errorf("jobs = %+v", jobs)
	}
	a := calls[0].Args
	at := func(flag, value string) bool {
		i := slices.Index(a, value)
		return i > 0 && a[i-1] == flag
	}
	if a[0] != "revise" || !at("--branch", "zenith/add-readme") || !at("--base", "main") || !at("--comments", "/workspace/comments.json") ||
		!at("--ci-log", "/workspace/ci-1-unit-tests-1-27.log") || !at("--ci-log", "/workspace/ci-2-job.log") || !at("--task", "Fix it") {
		t.Errorf("args = %q", a)
	}
	var comments []map[string]any
	if err := json.Unmarshal(calls[0].Written["comments.json"], &comments); err != nil || len(comments) != 1 || comments[0]["id"] != "5" || comments[0]["reply_to"] != nil {
		t.Errorf("comments = %s, %v", calls[0].Written["comments.json"], err)
	}
	if string(calls[0].Written["ci-1-unit-tests-1-27.log"]) != "FAIL" {
		t.Errorf("files = %v", calls[0].Written)
	}
	if g := calls[1].Git; len(g) != 1 || !slices.Contains(g[0], "refs/heads/zenith/add-readme:refs/zenith/task") {
		t.Errorf("publish git = %v", g)
	}
}

func TestReviseWithoutCommit(t *testing.T) {
	for name, c := range map[string]struct {
		script executortest.Script
		status string
		err    string
	}{
		"nothing to change": {executortest.Script{Lines: [][]byte{resultEvent(1, "done", false)}}, store.TaskDone, ""},
		"failed":            {executortest.Script{Lines: [][]byte{resultEvent(1, "failed", true)}, Bundle: []byte("b")}, store.TaskFailed, "gave up"},
		"no bundle":         {executortest.Script{Lines: [][]byte{resultEvent(1, "done", true)}}, store.TaskError, "could not be kept"},
		"old image":         {executortest.Script{ExitCode: 2, Logs: "zenith: unknown command \"revise\"\n"}, store.TaskError, "too old"},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, nil, nil)
			pr := e.pullRequest(t, 12)
			e.fake.Default = c.script
			tk, err := e.st.StartRevise(context.Background(), pr.ID, store.Task{Source: store.SourceCI, CreatedBy: "x"}, store.ReviseInput{})
			if err != nil {
				t.Fatal(err)
			}
			e.start(t)
			if got := e.wait(t, tk.ID, finished); got.Status != c.status || !strings.Contains(got.Error, c.err) || got.PublishState != "" {
				t.Errorf("task = %s %q %s", got.Status, got.Error, got.PublishState)
			}
		})
	}
}

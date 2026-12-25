package tasks

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

func planEvent(seq int) []byte {
	return ev(seq, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "awaiting_approval", "task": "t", "model": "m",
		"plan": "1. Add the endpoint\n2. Test it", "checkpoint": "/workspace/checkpoint.json", "steps": 2, "usage": map[string]any{}, "limits": map[string]any{}}})
}

const checkpointJSON = `{"v":1,"task":"t","model":"m","base_sha":"1111111","branch":"zenith/t","plan":"1. Add","messages":[],"usage":{},"rounds":1}`

func TestPlanReviewFlow(t *testing.T) {
	e := setup(t, nil, nil)
	// Each claim of the task gets the next script: plan, revised plan, then done.
	scripts := []executortest.Script{
		{Lines: [][]byte{ev(1, "task_started", nil), ev(2, "plan_proposed", map[string]any{"text": "1. Add"}), planEvent(3)}, ExitCode: 10,
			Files: map[string][]byte{"checkpoint.json": []byte(checkpointJSON)}},
		{Lines: [][]byte{ev(1, "resumed", map[string]any{"text": "feedback"}), planEvent(2)}, ExitCode: 10,
			Files: map[string][]byte{"checkpoint.json": []byte(strings.Replace(checkpointJSON, `"rounds":1`, `"rounds":2`, 1))}},
		{Lines: [][]byte{ev(1, "resumed", map[string]any{"text": "approved"}), resultEvent(2, "done", true)}, Diff: "diff", Bundle: []byte("b")},
	}
	n := 0
	e.fake.Script = func(executor.Job) executortest.Script { s := scripts[n]; n++; return s }
	tk := e.task(t, func(tk *store.Task) { tk.ApprovePlan = true })
	e.start(t)
	ctx := context.Background()

	got := e.wait(t, tk.ID, finished)
	if got.Status != store.TaskAwaitingApproval || !got.HasCheckpoint || *got.ExitCode != 10 {
		t.Fatalf("after planning: %+v", got)
	}
	first := e.fake.CallsSeen()[0]
	if !slices.Contains(first.Args, "--approve-plan") || !slices.Contains(first.Args, "/workspace/checkpoint.json") {
		t.Errorf("plan args = %q", first.Args)
	}

	// Feedback: resume from the stored checkpoint at its base commit.
	if _, err := e.st.RequestResume(ctx, tk.ID, store.ResumeFeedback, "Keep it smaller", "lead@example.com"); err != nil {
		t.Fatal(err)
	}
	e.r.Wake()
	got = e.wait(t, tk.ID, func(tk store.Task) bool {
		return tk.Status == store.TaskAwaitingApproval && len(e.fake.CallsSeen()) == 2
	})
	second := e.fake.CallsSeen()[1]
	if strings.Join(second.Args[:5], " ") != "resume --checkpoint /workspace/checkpoint.json --feedback Keep it smaller" {
		t.Errorf("feedback args = %q", second.Args)
	}
	if jobs := e.fake.JobsSeen(); jobs[0].Commit != "" || jobs[1].Commit != "1111111" {
		t.Errorf("commits asked for = %q, %q; only the resume needs the plan's base", jobs[0].Commit, jobs[1].Commit)
	}
	if string(second.Written["checkpoint.json"]) != checkpointJSON {
		t.Errorf("checkpoint written = %q", second.Written["checkpoint.json"])
	}
	if len(second.Git) != 1 || strings.Join(second.Git[0], " ") != "checkout --quiet --detach 1111111" {
		t.Errorf("git before resume = %q", second.Git)
	}
	if cp, _ := e.st.TaskCheckpoint(ctx, tk.ID); !strings.Contains(string(cp), `"rounds":2`) {
		t.Errorf("checkpoint not replaced: %s", cp)
	}

	// Approve with a note.
	if _, err := e.st.RequestResume(ctx, tk.ID, store.ResumeApprove, "Use the v2 client", "lead@example.com"); err != nil {
		t.Fatal(err)
	}
	e.r.Wake()
	got = e.wait(t, tk.ID, func(tk store.Task) bool { return tk.Status == store.TaskDone })
	third := e.fake.CallsSeen()[2]
	if !slices.Contains(third.Args, "--approve") || !slices.Contains(third.Args, "--note") || slices.Contains(third.Args, "--model") {
		t.Errorf("approve args = %q", third.Args)
	}
	if got.HasCheckpoint || !got.HasBundle || got.ResumeAction != "" {
		t.Errorf("after approve: %+v", got)
	}

	// Events from the three invocations are numbered one after another,
	// in the stored row and in the event itself.
	evs, _ := e.st.ListEvents(ctx, tk.ID, 0, 100)
	var seqs []int
	for _, x := range evs {
		var h struct {
			Seq int `json:"seq"`
		}
		_ = json.Unmarshal(x.Data, &h)
		if h.Seq != x.Seq {
			t.Errorf("event %d says seq %d", x.Seq, h.Seq)
		}
		seqs = append(seqs, x.Seq)
	}
	if !slices.Equal(seqs, []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Errorf("seqs = %v", seqs)
	}
}

func TestResumeWithoutBaseCommit(t *testing.T) {
	e := setup(t, nil, nil)
	ctx := context.Background()
	scripts := []executortest.Script{
		{Lines: [][]byte{planEvent(1)}, ExitCode: 10, Files: map[string][]byte{"checkpoint.json": []byte(checkpointJSON)}},
		{GitErr: &executor.RunError{Step: "git checkout", Message: "reference is not a tree"}},
	}
	n := 0
	e.fake.Script = func(executor.Job) executortest.Script { s := scripts[n]; n++; return s }
	tk := e.task(t, func(tk *store.Task) { tk.ApprovePlan = true })
	e.start(t)
	e.wait(t, tk.ID, finished)
	_, _ = e.st.RequestResume(ctx, tk.ID, store.ResumeApprove, "", "dev")
	e.r.Wake()
	got := e.wait(t, tk.ID, func(tk store.Task) bool { return store.Finished(tk.Status) && tk.ResumeAction == "" })
	if got.Status != store.TaskError || !strings.Contains(got.Error, "no longer on main") || !got.HasCheckpoint {
		t.Errorf("task = %+v (the checkpoint must be kept for a retry)", got)
	}
}

func TestPublish(t *testing.T) {
	e := setup(t, nil, map[string]string{"GH_TOKEN": "ghs_publishtoken123"})
	ctx := context.Background()
	outcomeLines := [][]byte{[]byte("{"), []byte(`  "v": 1, "url": "https://github.com/divmora/demo/pull/9",`), []byte(`  "number": 9, "draft": true`), []byte("}")}
	e.fake.Script = func(j executor.Job) executortest.Script {
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{Lines: outcomeLines}
		}
		return executortest.Script{Lines: [][]byte{resultEvent(1, "done", true)}, Diff: "d", Bundle: []byte("bundle-bytes")}
	}
	tk := e.task(t, nil)
	e.start(t)
	e.wait(t, tk.ID, finished)
	got, err := e.st.StartPublish(ctx, tk.ID, "dev@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	e.r.Publish(got, PublishOptions{Draft: true, Title: "Add a README", By: "dev@example.com"})
	got = e.wait(t, tk.ID, func(tk store.Task) bool { return tk.PublishState != store.PublishRunning })
	if got.PublishState != store.PublishDone || got.PRNumber != 9 || !got.PRDraft || got.PRURL != "https://github.com/divmora/demo/pull/9" {
		t.Fatalf("after publish: %+v", got)
	}
	jobs := e.fake.JobsSeen()
	if pj := jobs[len(jobs)-1]; pj.ID != tk.ID+"-publish" || pj.CloneURL != "https://github.com/divmora/demo.git" || pj.BaseBranch != "main" || pj.Commit != "1111111" || pj.Depth != 7 {
		t.Errorf("publish job = %+v", pj)
	}
	call := e.fake.CallsSeen()[1]
	args := strings.Join(call.Args, " ")
	for _, want := range []string{"publish --result /workspace/result.json --workspace /workspace/repo", "--remote https://github.com/divmora/demo.git",
		"--platform github", "--base main", "--draft", "--title Add a README"} {
		if !strings.Contains(args, want) {
			t.Errorf("publish args %q lack %q", args, want)
		}
	}
	if call.Env["ZENITH_GITHUB_TOKEN"] != "ghs_publishtoken123" || len(call.Env) != 1 {
		t.Errorf("publish env = %v", call.Env)
	}
	if string(call.Written["task.bundle"]) != "bundle-bytes" || !json.Valid(call.Written["result.json"]) {
		t.Errorf("files = %v", call.Written)
	}
	if len(call.Git) != 1 || strings.Join(call.Git[0], " ") != "fetch --quiet --no-tags /workspace/task.bundle refs/heads/zenith/add-readme:refs/heads/zenith/add-readme" {
		t.Errorf("git = %q", call.Git)
	}
	// The agent's run never saw the token.
	if run := e.fake.CallsSeen()[0]; strings.Contains(strings.Join(run.Args, " "), "ghs_publishtoken123") || run.Env["ZENITH_GITHUB_TOKEN"] != "" {
		t.Error("the agent's sandbox got the host token")
	}
}

func TestPublishFailureIsRecordedAndRedacted(t *testing.T) {
	e := setup(t, nil, map[string]string{"GH_TOKEN": "ghs_publishtoken123"})
	ctx := context.Background()
	e.fake.Script = func(j executor.Job) executortest.Script {
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{ExitCode: 1, Logs: "zenith: push refused for ghs_publishtoken123: protected branch\n"}
		}
		return executortest.Script{Lines: [][]byte{resultEvent(1, "done", true)}, Bundle: []byte("b")}
	}
	tk := e.task(t, nil)
	e.start(t)
	e.wait(t, tk.ID, finished)
	got, _ := e.st.StartPublish(ctx, tk.ID, "dev", false)
	e.r.Publish(got, PublishOptions{By: "dev"})
	got = e.wait(t, tk.ID, func(tk store.Task) bool { return tk.PublishState != store.PublishRunning })
	if got.PublishState != store.PublishFailed || !strings.Contains(got.PublishError, "protected branch") || strings.Contains(got.PublishError, "ghs_publishtoken123") {
		t.Errorf("publish error = %q (%s)", got.PublishError, got.PublishState)
	}
	time.Sleep(10 * time.Millisecond)
}

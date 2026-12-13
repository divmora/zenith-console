package tasks

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/divmora/zenith-console/internal/store"
)

func TestIssueComments(t *testing.T) {
	r := &Runner{PublicURL: "https://zc.example.com/"}
	res := func(v map[string]any) json.RawMessage { b, _ := json.Marshal(v); return b }
	base := store.Task{ID: "t1", Source: store.SourceIssue, IssueNumber: 4}
	for name, tt := range map[string]struct {
		t    store.Task
		kind string
		want []string
		not  []string
	}{
		"created":      {base, "created", []string{"Zenith is on it.", "https://zc.example.com/tasks/t1"}, []string{"plan"}},
		"created plan": {func() store.Task { x := base; x.ApprovePlan = true; return x }(), "created", []string{"propose a plan first"}, nil},
		"plan": {func() store.Task {
			x := base
			x.Status, x.Result = store.TaskAwaitingApproval, res(map[string]any{"plan": "1. a\n2. b"})
			return x
		}(), "finished", []string{"> 1. a\n> 2. b", "Approve it"}, nil},
		"done unverified": {func() store.Task {
			x := base
			x.Status, x.Branch, x.CommitSHA, x.Result = store.TaskDone, "zenith/x", "abc", res(map[string]any{"summary": "Did it.", "verified": false})
			return x
		}(), "finished", []string{"branch `zenith/x`", "> Did it.", "could not verify", "open a pull request"}, nil},
		"done no change": {func() store.Task { x := base; x.Status = store.TaskDone; return x }(), "finished", []string{"without changing anything"}, []string{"pull request"}},
		"failed":         {func() store.Task { x := base; x.Status, x.Error = store.TaskFailed, "tests keep failing"; return x }(), "finished", []string{"could not finish this: tests keep failing"}, nil},
		"published":      {func() store.Task { x := base; x.PRURL = "https://gh/acme/demo/pull/5"; return x }(), "published", []string{"Pull request opened: https://gh/acme/demo/pull/5"}, nil},
	} {
		got := r.issueComment(tt.t, tt.kind)
		for _, w := range tt.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", name, got, w)
			}
		}
		for _, w := range tt.not {
			if strings.Contains(got, w) {
				t.Errorf("%s: %q has %q", name, got, w)
			}
		}
	}
}

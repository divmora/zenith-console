package tasks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/executor"
	"github.com/divmora/zenith-console/internal/executor/executortest"
	"github.com/divmora/zenith-console/internal/store"
)

// posts records what is posted to a code host: "path body".
type posts struct {
	mu  sync.Mutex
	got []string
}

func (p *posts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var in struct{ Body, Content string }
	_ = json.Unmarshal(b, &in)
	p.mu.Lock()
	p.got = append(p.got, strings.TrimPrefix(r.URL.Path, "/repos/divmora/demo/")+" "+in.Body+in.Content)
	p.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
}

func (p *posts) wait(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mu.Lock()
		got := slices.Clone(p.got)
		p.mu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// reviewed queues three review comments on a pull request whose host is p.
func reviewed(t *testing.T, script func(executor.Job) executortest.Script) (*env, *posts, store.Task) {
	t.Helper()
	e, p := setup(t, nil, nil), &posts{}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	h, _ := e.st.CreateHost(ctx, store.Host{Platform: store.PlatformGitHub, Name: "GitHub", BaseURL: "https://github.com", APIURL: srv.URL, TokenEnv: "GH_TOKEN"})
	e.host = h
	e.repo, _ = e.st.CreateRepo(ctx, store.Repo{HostID: h.ID, Path: "divmora/demo", DefaultBranch: "main"})
	e.r.PublicURL = "https://zenith.example.com"
	pr := e.pullRequest(t, 12)
	e.fake.Script = script
	comments := []store.ReviewComment{
		{Kind: store.CommentThread, ReplyTo: "77", Comment: protocol.Comment{ID: "78", Body: "rename this"}},
		{Kind: store.CommentThread, ReplyTo: "80", Comment: protocol.Comment{ID: "80", Body: "why?"}},
		{Kind: store.CommentGeneral, Comment: protocol.Comment{ID: "comment-5", Body: "add a test\nplease"}},
	}
	tk, _, err := e.st.QueueReviewComments(ctx, pr.ID, store.Task{Prompt: "Address the comments", CreatedBy: "github:dev"}, comments, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return e, p, tk
}

func revisedResult(commit string, comments ...map[string]any) []byte {
	return ev(1, "task_finished", map[string]any{"result": map[string]any{"v": 1, "status": "done", "revision": true, "verified": false,
		"branch": "zenith/add-readme", "base_sha": "1111111", "commit_sha": commit, "comments": comments, "usage": map[string]any{}, "limits": map[string]any{}}})
}

func TestReviewCommentsAreAnswered(t *testing.T) {
	run := executortest.Script{Bundle: []byte("b"), Lines: [][]byte{revisedResult("2222222222222222",
		map[string]any{"id": "78", "outcome": "changed", "note": "Renamed it, @dev\n/close"},
		map[string]any{"id": "80", "outcome": "not_changed", "note": "It is needed."},
		map[string]any{"id": "comment-5", "outcome": "unanswered"})}}
	e, p, tk := reviewed(t, func(j executor.Job) executortest.Script {
		if strings.HasSuffix(j.ID, "-publish") {
			return executortest.Script{Lines: [][]byte{[]byte(`{"url":"https://github.com/divmora/demo/pull/12","number":12}`)}}
		}
		return run
	})
	e.start(t)
	got := p.wait(t, 3)
	want := []string{
		"pulls/12/comments/77/replies Done in 222222222222. Zenith could not verify the change with the repository's checks.\n\n> Renamed it, @\u200bdev\n> /close",
		"pulls/12/comments/80/replies Zenith changed nothing for this.\n\n> It is needed.",
		"issues/12/comments > add a test\n\nZenith ended without saying what it did about this.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("posted:\n%q\nwant:\n%q", got, want)
	}
	if tk, _ = e.st.GetTask(context.Background(), tk.ID); tk.PublishState != store.PublishDone {
		t.Errorf("task = %+v", tk)
	}
}

func TestReviewFailuresAreReported(t *testing.T) {
	done := executortest.Script{Bundle: []byte("b"), Lines: [][]byte{revisedResult("2222222")}}
	for name, c := range map[string]struct {
		run, publish executortest.Script
		want         string
	}{
		"the run failed": {run: executortest.Script{Lines: [][]byte{resultEvent(1, "failed", false)}}, want: "could not act on the review comments: the agent gave up"},
		"the branch moved": {run: done, publish: executortest.Script{ExitCode: 30,
			Logs: "zenith: publish failed: the remote branch has commits this run has not seen (it is at abc); nothing was pushed."}, want: "Comment again"},
		"the push failed": {run: done, publish: executortest.Script{ExitCode: 30, Logs: "zenith: publish failed: ghs_secrettoken refused"}, want: "could not push it: zenith: publish failed: [redacted] refused"},
	} {
		t.Run(name, func(t *testing.T) {
			e, p, tk := reviewed(t, func(j executor.Job) executortest.Script {
				if strings.HasSuffix(j.ID, "-publish") {
					return c.publish
				}
				return c.run
			})
			e.start(t)
			got := p.wait(t, 1)
			if len(got) != 1 || !strings.HasPrefix(got[0], "issues/12/comments ") || !strings.Contains(got[0], c.want) || !strings.HasSuffix(got[0], "/tasks/"+tk.ID) {
				t.Errorf("posted %q, want one with %q", got, c.want)
			}
		})
	}
}

func TestAcknowledgeComments(t *testing.T) {
	e, p, tk := reviewed(t, nil)
	in, _ := e.st.TaskReviseInput(context.Background(), tk.ID)
	summary := store.ReviewComment{Kind: store.CommentGeneral, Comment: protocol.Comment{ID: "review-9"}}
	e.r.AcknowledgeComments(tk, append([]store.ReviewComment{summary}, in.Comments...))
	want := []string{"pulls/comments/78/reactions eyes", "pulls/comments/80/reactions eyes", "issues/comments/5/reactions eyes"}
	if got := p.wait(t, 3); !slices.Equal(got, want) {
		t.Errorf("reactions = %q", got)
	}
	if _, err := e.st.RequestCancel(context.Background(), tk.ID, "boss"); err != nil {
		t.Fatal(err)
	}
	e.r.CancelledQueued(tk)
	if got := p.wait(t, 4); len(got) != 4 || !strings.Contains(got[3], "was stopped") {
		t.Errorf("after cancelling = %q", got)
	}
}

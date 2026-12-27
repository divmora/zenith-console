package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
)

func TestQueueReviewComments(t *testing.T) {
	comments := func(prefix string, n int) []ReviewComment {
		out := make([]ReviewComment, n)
		for i := range out {
			out[i] = ReviewComment{Kind: CommentThread, ReplyTo: "7", Comment: protocol.Comment{ID: fmt.Sprintf("%s%d", prefix, i), Body: "x\x00"}}
		}
		return out
	}
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			setClock(base)
			repo, pr := opened(t, s, 7)
			at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
			queue := func(by string, start int, cs []ReviewComment) (Task, int) {
				t.Helper()
				tk, n, err := s.QueueReviewComments(ctx, pr.ID, Task{Prompt: "p", CreatedBy: by}, cs, at(start))
				if err != nil {
					t.Fatal(err)
				}
				return tk, n
			}
			if _, _, err := s.QueueReviewComments(ctx, "nope", Task{}, comments("a", 1), base); !errors.Is(err, ErrNotFound) {
				t.Errorf("unknown pull request: %v", err)
			}

			setClock(at(1))
			first, n := queue("github:dev", 10, comments("a", 2))
			if n != 2 || first.Status != TaskQueued || first.Kind != KindRevise || first.Source != SourceReview || first.PRNumber != 7 || first.Model != "claude" {
				t.Fatalf("task = %+v, %d", first, n)
			}
			if tk, n := queue("github:dev", 90, comments("a", 2)); n != 0 || tk.ID != "" {
				t.Errorf("the same comments again: %d in %q", n, tk.ID)
			}
			setClock(at(2))
			if tk, n := queue("github:dev", 12, append(comments("a", 2), comments("b", 1)...)); n != 1 || tk.ID != first.ID {
				t.Errorf("a comment that joins: %d in %q", n, tk.ID)
			}
			setClock(at(3))
			other, _ := queue("github:lead", 5, comments("c", 1))
			if other.ID == first.ID {
				t.Error("another person's comments must get their own task")
			}
			if in, err := s.TaskReviseInput(ctx, first.ID); err != nil || len(in.Comments) != 3 || in.Comments[2].ID != "b0" || in.Comments[0].Body != "x" || in.Comments[0].ReplyTo != "7" {
				t.Errorf("input = %+v, %v", in, err)
			}

			// first waits until 12, although it was asked for at 10.
			claim := func() string {
				t.Helper()
				tk, err := s.ClaimTask(ctx, "r", "img", 0)
				if err != nil {
					t.Fatal(err)
				}
				if tk == nil {
					return ""
				}
				return tk.ID
			}
			setClock(at(4))
			if id := claim(); id != "" {
				t.Errorf("claimed %q before its time", id)
			}
			setClock(at(11))
			if id := claim(); id != other.ID {
				t.Errorf("claimed %q, want the task that is due", id)
			}
			if err := s.FinishTask(ctx, other.ID, Finish{Status: TaskDone}); err != nil {
				t.Fatal(err)
			}
			setClock(at(12))
			if id := claim(); id != first.ID {
				t.Errorf("claimed %q, want the first task", id)
			}
			// It runs: later comments start another one, which is full at 100.
			second, _ := queue("github:dev", 20, comments("d", 60))
			setClock(at(13))
			third, _ := queue("github:dev", 20, comments("e", 41))
			if second.ID == first.ID || third.ID == second.ID {
				t.Error("a running or a full task must take no more comments")
			}
			if tk, _ := queue("github:dev", 20, comments("f", 40)); tk.ID != second.ID {
				t.Error("a task has room for 100")
			}

			if r, err := s.UpdateRepo(ctx, repo.ID, RepoSettings{AllReviewComments: true}); err != nil || !r.AllReviewComments || r.FixCI {
				t.Errorf("settings = %+v, %v", r, err)
			}
			if r, _ := s.GetRepo(ctx, repo.ID); !r.AllReviewComments {
				t.Error("the setting was not kept")
			}
		})
	}
}

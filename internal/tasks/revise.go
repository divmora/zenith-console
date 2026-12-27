package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/divmora/zenith/pkg/protocol"

	"github.com/divmora/zenith-console/internal/store"
)

// revision is what a revise task needs in its sandbox.
type revision struct {
	branch string // the pull request's
	args   []string
	files  []workspaceFile
}

type workspaceFile struct {
	name string
	data []byte
}

const commentsFile = "comments.json"

// revision reads what revise task t works on.
func (r *Runner) revision(ctx context.Context, t store.Task) (revision, error) {
	pr, err := r.Store.GetPullRequest(ctx, t.PullRequestID)
	if errors.Is(err, store.ErrNotFound) {
		return revision{}, errors.New("the task's pull request is no longer known: its repository was removed")
	}
	if err != nil {
		return revision{}, err
	}
	in, err := r.Store.TaskReviseInput(ctx, t.ID)
	if err != nil {
		return revision{}, fmt.Errorf("read what the task reacts to: %w", err)
	}
	v := revision{branch: pr.Branch, args: []string{"--branch", pr.Branch, "--base", pr.BaseBranch}}
	if len(in.Comments) > 0 {
		comments := make([]protocol.Comment, 0, len(in.Comments))
		for _, c := range in.Comments {
			comments = append(comments, c.Comment)
		}
		data, err := json.Marshal(comments)
		if err != nil {
			return revision{}, err
		}
		v.files = append(v.files, workspaceFile{commentsFile, data})
		v.args = append(v.args, "--comments", "/workspace/"+commentsFile)
	}
	for i, l := range in.Logs {
		// The agent sees the file's name.
		name := logFileName(i+1, l.Name)
		v.files = append(v.files, workspaceFile{name, []byte(l.Text)})
		v.args = append(v.args, "--ci-log", "/workspace/"+name)
	}
	return v, nil
}

var notFileName = regexp.MustCompile(`[^a-z0-9]+`)

// logFileName is a file name that says which job a log is of.
func logFileName(n int, job string) string {
	slug := notFileName.ReplaceAllString(strings.ToLower(job), "-")
	slug = strings.Trim(slug[:min(len(slug), 40)], "-")
	return fmt.Sprintf("ci-%d-%s.log", n, cmpStr(slug, "job"))
}

// revised is called when a revise task that ran has ended: after its commit
// was published or that failed (Task.PublishState), or at once when there
// was nothing to publish. Publishing again by hand calls it again.
func (r *Runner) revised(parent context.Context, taskID string) {
	t, err := r.Store.GetTask(context.WithoutCancel(parent), taskID)
	if err != nil {
		r.Log.Warn("read the finished task", "task", taskID, "error", err)
		return
	}
	r.Log.Info("pull request revised", "task", t.ID, "source", t.Source, "url", t.PRURL, "status", t.Status, "publish", t.PublishState)
	if t.Source == store.SourceReview {
		// In the background: the next task on the pull request can start.
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.answerReview(parent, t)
		}()
	}
}

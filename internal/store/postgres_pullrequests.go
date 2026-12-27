package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const pullRequestCols = `p.id::text, p.repo_id::text, r.host_id::text, r.path, p.number, p.url, p.branch, p.base_branch, COALESCE(p.task_id::text, ''), p.model, p.state, p.created_at`

const fromPullRequests = ` FROM pull_requests p JOIN repos r ON r.id = p.repo_id`

func scanPullRequest(row pgx.Row) (PullRequest, error) {
	var p PullRequest
	err := row.Scan(&p.ID, &p.RepoID, &p.HostID, &p.RepoPath, &p.Number, &p.URL, &p.Branch, &p.BaseBranch, &p.TaskID, &p.Model, &p.State, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PullRequest{}, ErrNotFound
	}
	return p, err
}

func (p *Postgres) GetPullRequest(ctx context.Context, id string) (PullRequest, error) {
	if uuid.Validate(id) != nil {
		return PullRequest{}, ErrNotFound
	}
	return scanPullRequest(p.pool.QueryRow(ctx, `SELECT `+pullRequestCols+fromPullRequests+` WHERE p.id = $1`, id))
}

func (p *Postgres) FindPullRequest(ctx context.Context, repoID string, number int) (PullRequest, error) {
	if uuid.Validate(repoID) != nil {
		return PullRequest{}, ErrNotFound
	}
	return scanPullRequest(p.pool.QueryRow(ctx, `SELECT `+pullRequestCols+fromPullRequests+` WHERE p.repo_id = $1 AND p.number = $2`, repoID, number))
}

func (p *Postgres) StartRevise(ctx context.Context, pullRequestID string, t Task, in ReviseInput) (Task, error) {
	pr, err := p.GetPullRequest(ctx, pullRequestID)
	if err != nil {
		return Task{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if t, err = p.insertRevise(ctx, tx, pr, t, in); err != nil {
		return Task{}, err
	}
	return t, tx.Commit(ctx)
}

func (p *Postgres) insertRevise(ctx context.Context, tx pgx.Tx, pr PullRequest, t Task, in ReviseInput) (Task, error) {
	data, err := json.Marshal(in.clean())
	if err != nil {
		return Task{}, err
	}
	if t, err = p.insertTask(ctx, tx, reviseTask(pr, t)); err != nil {
		return Task{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE tasks SET pull_request_id = $2, pr_url = $3, pr_number = $4, revise_input = $5::json WHERE id = $1`,
		t.ID, pr.ID, pr.URL, pr.Number, string(data)); err != nil {
		return Task{}, fmt.Errorf("store: start revise: %w", err)
	}
	return t, nil
}

func (p *Postgres) TaskReviseInput(ctx context.Context, taskID string) (ReviseInput, error) {
	var in ReviseInput
	if uuid.Validate(taskID) != nil {
		return in, ErrNotFound
	}
	var data *string
	err := p.pool.QueryRow(ctx, `SELECT revise_input::text FROM tasks WHERE id = $1`, taskID).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && data == nil {
		return in, ErrNotFound
	}
	if err != nil {
		return in, err
	}
	return in, json.Unmarshal([]byte(*data), &in)
}

func (p *Postgres) QueueReviewComments(ctx context.Context, pullRequestID string, t Task, comments []ReviewComment, startAfter time.Time) (Task, int, error) {
	pr, err := p.GetPullRequest(ctx, pullRequestID)
	if err != nil {
		return Task{}, 0, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Task{}, 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// One at a time per pull request, or two events could each start a task.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM pull_requests WHERE id = $1 FOR UPDATE`, pr.ID); err != nil {
		return Task{}, 0, err
	}
	var fresh []ReviewComment
	for _, c := range comments {
		tag, err := tx.Exec(ctx, `INSERT INTO review_comments (pull_request_id, comment_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, pr.ID, c.ID)
		if err != nil {
			return Task{}, 0, err
		}
		if tag.RowsAffected() == 1 {
			fresh = append(fresh, c)
		}
	}
	if len(fresh) == 0 {
		return Task{}, 0, nil
	}
	startAfter = startAfter.UTC().Truncate(time.Microsecond)
	// Locking the task keeps ClaimTask from starting it meanwhile.
	var id, data string
	err = tx.QueryRow(ctx, `SELECT id::text, revise_input::text FROM tasks WHERE pull_request_id = $1 AND status = 'queued' AND source = $2 AND created_by = $3
			AND json_array_length(revise_input->'comments') + $4 <= $5
		ORDER BY created_at, id LIMIT 1 FOR UPDATE`, pr.ID, SourceReview, t.CreatedBy, len(fresh), MaxTaskComments).Scan(&id, &data)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		t.Source = SourceReview
		if t, err = p.insertRevise(ctx, tx, pr, t, ReviseInput{Comments: fresh}); err != nil {
			return Task{}, 0, err
		}
		id = t.ID
	case err != nil:
		return Task{}, 0, err
	default:
		var in ReviseInput
		if err := json.Unmarshal([]byte(data), &in); err != nil {
			return Task{}, 0, err
		}
		in.Comments = append(in.Comments, fresh...)
		out, err := json.Marshal(in.clean())
		if err != nil {
			return Task{}, 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks SET revise_input = $2::json WHERE id = $1`, id, string(out)); err != nil {
			return Task{}, 0, err
		}
	}
	if t, err = scanTask(tx.QueryRow(ctx, `UPDATE tasks SET start_after = $2 WHERE id = $1 RETURNING `+taskCols, id, startAfter)); err != nil {
		return Task{}, 0, err
	}
	return t, len(fresh), tx.Commit(ctx)
}

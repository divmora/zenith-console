package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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

package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func isFK(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}

func (p *Postgres) CreateHost(ctx context.Context, h Host) (Host, error) {
	h.ID, h.CreatedAt = uuid.NewString(), p.ts()
	_, err := p.pool.Exec(ctx, `INSERT INTO hosts (id, platform, name, base_url, api_url, token_env, webhook_secret_env, created_by, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		h.ID, h.Platform, h.Name, h.BaseURL, h.APIURL, h.TokenEnv, h.WebhookSecretEnv, h.CreatedBy, h.CreatedAt)
	if err != nil {
		return Host{}, fmt.Errorf("store: create host: %w", err)
	}
	return h, nil
}

const hostCols = `id::text, platform, name, base_url, api_url, token_env, webhook_secret_env, created_by, created_at`

func scanHost(row pgx.Row) (Host, error) {
	var h Host
	err := row.Scan(&h.ID, &h.Platform, &h.Name, &h.BaseURL, &h.APIURL, &h.TokenEnv, &h.WebhookSecretEnv, &h.CreatedBy, &h.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Host{}, ErrNotFound
	}
	return h, err
}

func (p *Postgres) GetHost(ctx context.Context, id string) (Host, error) {
	if uuid.Validate(id) != nil {
		return Host{}, ErrNotFound
	}
	return scanHost(p.pool.QueryRow(ctx, `SELECT `+hostCols+` FROM hosts WHERE id = $1`, id))
}

func (p *Postgres) ListHosts(ctx context.Context) ([]Host, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+hostCols+` FROM hosts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Host{}
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (p *Postgres) DeleteHost(ctx context.Context, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM hosts WHERE id = $1`, id)
	if isFK(err) {
		return ErrInUse
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) CreateRepo(ctx context.Context, r Repo) (Repo, error) {
	if uuid.Validate(r.HostID) != nil {
		return Repo{}, ErrNotFound
	}
	r.ID, r.CreatedAt = uuid.NewString(), p.ts()
	_, err := p.pool.Exec(ctx, `INSERT INTO repos (id, host_id, path, default_branch, created_by, created_at, fix_ci, all_review_comments, environment) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		r.ID, r.HostID, r.Path, r.DefaultBranch, r.CreatedBy, r.CreatedAt, r.FixCI, r.AllReviewComments, r.Environment)
	switch {
	case isUnique(err):
		return Repo{}, ErrInUse
	case isFK(err):
		return Repo{}, ErrNotFound
	case err != nil:
		return Repo{}, fmt.Errorf("store: create repo: %w", err)
	}
	return r, nil
}

const repoCols = `id::text, host_id::text, path, default_branch, created_by, created_at, fix_ci, all_review_comments, environment`

func scanRepo(row pgx.Row) (Repo, error) {
	var r Repo
	err := row.Scan(&r.ID, &r.HostID, &r.Path, &r.DefaultBranch, &r.CreatedBy, &r.CreatedAt, &r.FixCI, &r.AllReviewComments, &r.Environment)
	if errors.Is(err, pgx.ErrNoRows) {
		return Repo{}, ErrNotFound
	}
	return r, err
}

func (p *Postgres) GetRepo(ctx context.Context, id string) (Repo, error) {
	if uuid.Validate(id) != nil {
		return Repo{}, ErrNotFound
	}
	return scanRepo(p.pool.QueryRow(ctx, `SELECT `+repoCols+` FROM repos WHERE id = $1`, id))
}

func (p *Postgres) ListRepos(ctx context.Context) ([]Repo, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+repoCols+` FROM repos ORDER BY path, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Repo{}
	for rows.Next() {
		r, err := scanRepo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateRepo(ctx context.Context, id string, s RepoSettings) (Repo, error) {
	if uuid.Validate(id) != nil {
		return Repo{}, ErrNotFound
	}
	return scanRepo(p.pool.QueryRow(ctx, `UPDATE repos SET fix_ci = $2, all_review_comments = $3 WHERE id = $1 RETURNING `+repoCols, id, s.FixCI, s.AllReviewComments))
}

func (p *Postgres) SetRepoEnvironment(ctx context.Context, id string, e RepoEnvironment) (Repo, error) {
	if uuid.Validate(id) != nil {
		return Repo{}, ErrNotFound
	}
	return scanRepo(p.pool.QueryRow(ctx, `UPDATE repos SET environment = $2 WHERE id = $1 RETURNING `+repoCols, id, e))
}

func (p *Postgres) DeleteRepo(ctx context.Context, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM repos WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) CreateTask(ctx context.Context, t Task) (Task, error) {
	return p.insertTask(ctx, p.pool, t)
}

// insertTask queues t with db: the pool or a transaction.
func (p *Postgres) insertTask(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, t Task) (Task, error) {
	t.ID, t.CreatedAt, t.Status = uuid.NewString(), p.ts(), TaskQueued
	_, err := db.Exec(ctx, `INSERT INTO tasks (id, repo_id, host_id, repo_path, base_branch, prompt, persona, model, status, created_by, created_at, approve_plan,
		source, issue_number, issue_url, project_id, kind, finding_id, max_tokens)
		VALUES ($1, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, NULLIF($18, '')::uuid, $19)`,
		t.ID, t.RepoID, t.HostID, t.RepoPath, t.BaseBranch, t.Prompt, t.Persona, t.Model, t.Status, t.CreatedBy, t.CreatedAt, t.ApprovePlan,
		t.Source, t.IssueNumber, t.IssueURL, t.ProjectID, t.Kind, t.FindingID, t.MaxTokens)
	if err != nil {
		return Task{}, fmt.Errorf("store: create task: %w", err)
	}
	return t, nil
}

const taskCols = `id::text, COALESCE(repo_id::text, ''), COALESCE(host_id::text, ''), repo_path, base_branch, prompt, persona, model,
	status, exit_code, error, created_by, created_at, started_at, finished_at, heartbeat_at, runner, cancel_requested, cancelled_by,
	image, result::text, branch, commit_sha, diff_truncated, diff IS NOT NULL, bundle IS NOT NULL,
	approve_plan, checkpoint IS NOT NULL, resume_action, resume_text, resumed_by,
	publish_state, publish_error, publish_started_at, pr_url, pr_number, pr_draft, published_by, published_at,
	source, issue_number, issue_url, project_id, kind, COALESCE(finding_id::text, ''), COALESCE(pull_request_id::text, ''), start_after,
	model_spec, input_tokens, output_tokens, cached_tokens, model_calls, cost_usd, max_tokens, review_tokens, review_cost_usd`

func scanTask(row pgx.Row) (Task, error) {
	var t Task
	var result *string
	err := row.Scan(&t.ID, &t.RepoID, &t.HostID, &t.RepoPath, &t.BaseBranch, &t.Prompt, &t.Persona, &t.Model,
		&t.Status, &t.ExitCode, &t.Error, &t.CreatedBy, &t.CreatedAt, &t.StartedAt, &t.FinishedAt, &t.HeartbeatAt, &t.Runner,
		&t.CancelRequested, &t.CancelledBy, &t.Image, &result, &t.Branch, &t.CommitSHA, &t.DiffTruncated, &t.HasDiff, &t.HasBundle,
		&t.ApprovePlan, &t.HasCheckpoint, &t.ResumeAction, &t.ResumeText, &t.ResumedBy,
		&t.PublishState, &t.PublishError, &t.PublishStartedAt, &t.PRURL, &t.PRNumber, &t.PRDraft, &t.PublishedBy, &t.PublishedAt,
		&t.Source, &t.IssueNumber, &t.IssueURL, &t.ProjectID, &t.Kind, &t.FindingID, &t.PullRequestID, &t.StartAfter,
		&t.ModelSpec, &t.InputTokens, &t.OutputTokens, &t.CachedTokens, &t.ModelCalls, &t.CostUSD, &t.MaxTokens, &t.ReviewTokens, &t.ReviewCostUSD)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if result != nil {
		t.Result = []byte(*result)
	}
	return t, err
}

func (p *Postgres) GetTask(ctx context.Context, id string) (Task, error) {
	if uuid.Validate(id) != nil {
		return Task{}, ErrNotFound
	}
	return scanTask(p.pool.QueryRow(ctx, `SELECT `+taskCols+` FROM tasks WHERE id = $1`, id))
}

func (p *Postgres) ListTasks(ctx context.Context, limit, offset int, repoIDs ...string) ([]Task, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+taskCols+` FROM tasks WHERE cardinality($3::uuid[]) = 0 OR repo_id = ANY($3)
		ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`, limit, max(offset, 0), list(repoIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// claimLock serialises claims across console instances, so the running
// count and the claim agree.
const claimLock = 0x2e_c1a1

func (p *Postgres) ClaimTask(ctx context.Context, runner, image string, limit int) (*Task, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, claimLock); err != nil {
		return nil, err
	}
	if limit > 0 {
		var running int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE status = 'running'`).Scan(&running); err != nil {
			return nil, err
		}
		if running >= limit {
			return nil, tx.Commit(ctx)
		}
	}
	now := p.ts()
	t, err := scanTask(tx.QueryRow(ctx, `UPDATE tasks SET status = 'running', runner = $1, started_at = $3, heartbeat_at = $3,
			image = COALESCE((SELECT NULLIF(r.environment->>'image', '') FROM repos r WHERE r.id = tasks.repo_id), $2)
		WHERE id = (SELECT q.id FROM tasks q WHERE q.status = 'queued' AND (q.start_after IS NULL OR q.start_after <= $3) AND NOT EXISTS (SELECT 1 FROM tasks o
				WHERE o.pull_request_id = q.pull_request_id AND o.id <> q.id AND (o.status = 'running' OR o.publish_state = 'running'))
			ORDER BY q.created_at, q.id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+taskCols, runner, image, now))
	if errors.Is(err, ErrNotFound) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	return &t, tx.Commit(ctx)
}

func (p *Postgres) Heartbeat(ctx context.Context, id string) (bool, error) {
	var cancel bool
	err := p.pool.QueryRow(ctx, `UPDATE tasks SET heartbeat_at = $2 WHERE id = $1 RETURNING cancel_requested`, id, p.ts()).Scan(&cancel)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return cancel, err
}

func (p *Postgres) RequestCancel(ctx context.Context, id, by string) (Task, error) {
	if uuid.Validate(id) != nil {
		return Task{}, ErrNotFound
	}
	_, err := p.pool.Exec(ctx, `UPDATE tasks SET
			status = CASE WHEN status = 'queued' THEN 'cancelled' ELSE status END,
			finished_at = CASE WHEN status = 'queued' THEN $3 ELSE finished_at END,
			cancel_requested = cancel_requested OR status = 'running',
			cancelled_by = $2
		WHERE id = $1 AND status IN ('queued', 'running')`, id, by, p.ts())
	if err != nil {
		return Task{}, err
	}
	return p.GetTask(ctx, id)
}

func (p *Postgres) FinishTask(ctx context.Context, id string, f Finish) error {
	var result, diff *string
	if len(f.Result) > 0 {
		s := string(f.Result)
		result = &s
	}
	if f.Diff != "" {
		diff = &f.Diff
	}
	var bundle []byte
	if len(f.Bundle) > 0 {
		bundle = f.Bundle
	}
	var checkpoint []byte
	if f.Checkpoint != nil {
		checkpoint = f.Checkpoint
	}
	// The checkpoint is replaced when a new one comes, kept otherwise
	// (an infrastructure failure may be retried), and dropped once done.
	u, hasUsage := TaskUsage{}, f.Usage != nil
	if hasUsage {
		u = *f.Usage
	}
	tag, err := p.pool.Exec(ctx, `UPDATE tasks SET status = $2, exit_code = $3, error = $4, result = $5::json, branch = $6, commit_sha = $7,
		diff = $8, diff_truncated = $9, bundle = $10, finished_at = $11,
		checkpoint = CASE WHEN $2 = 'done' THEN NULL WHEN $12::bytea IS NOT NULL THEN $12::bytea ELSE checkpoint END,
		resume_action = '', resume_text = '', notice_pending = true,
		model_spec = CASE WHEN $13 THEN $14 ELSE model_spec END,
		input_tokens = CASE WHEN $13 THEN $15 ELSE input_tokens END,
		output_tokens = CASE WHEN $13 THEN $16 ELSE output_tokens END,
		cached_tokens = CASE WHEN $13 THEN $17 ELSE cached_tokens END,
		model_calls = CASE WHEN $13 THEN $18 ELSE model_calls END,
		cost_usd = CASE WHEN $13 THEN $19 ELSE cost_usd END,
		review_tokens = CASE WHEN $13 THEN $21 ELSE review_tokens END,
		review_cost_usd = CASE WHEN $13 THEN $22 ELSE review_cost_usd END,
		publish_state = CASE WHEN $20 THEN 'running' ELSE publish_state END,
		publish_started_at = CASE WHEN $20 THEN $11 ELSE publish_started_at END,
		published_by = CASE WHEN $20 THEN created_by ELSE published_by END
		WHERE id = $1`,
		id, f.Status, f.ExitCode, f.Error, result, f.Branch, f.CommitSHA, diff, f.DiffTruncated, bundle, p.ts(), checkpoint,
		hasUsage, u.ModelSpec, u.InputTokens, u.OutputTokens, u.CachedTokens, u.ModelCalls, u.CostUSD, f.Publish, u.ReviewTokens, u.ReviewCostUSD)
	if err != nil {
		return fmt.Errorf("store: finish task: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) FailStaleTasks(ctx context.Context, before time.Time) (int, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE tasks SET status = 'error', error = 'the console running this task stopped', finished_at = $2, notice_pending = true
		WHERE status = 'running' AND heartbeat_at < $1`, before.UTC(), p.ts())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (p *Postgres) DeleteTasksBefore(ctx context.Context, before time.Time) (int, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM tasks WHERE status NOT IN ('queued', 'running') AND created_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (p *Postgres) TaskDiff(ctx context.Context, id string) (string, error) {
	if uuid.Validate(id) != nil {
		return "", ErrNotFound
	}
	var diff *string
	err := p.pool.QueryRow(ctx, `SELECT diff FROM tasks WHERE id = $1`, id).Scan(&diff)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && diff == nil {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return *diff, nil
}

func (p *Postgres) AddEvent(ctx context.Context, taskID string, e TaskEvent) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO task_events (task_id, seq, type, data) VALUES ($1, $2, $3, $4::json) ON CONFLICT DO NOTHING`,
		taskID, e.Seq, e.Type, string(e.Data))
	if isFK(err) {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) ListEvents(ctx context.Context, taskID string, after, limit int) ([]TaskEvent, error) {
	if uuid.Validate(taskID) != nil {
		return []TaskEvent{}, nil
	}
	rows, err := p.pool.Query(ctx, `SELECT seq, type, data::text FROM task_events WHERE task_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`, taskID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		var data string
		if err := rows.Scan(&e.Seq, &e.Type, &data); err != nil {
			return nil, err
		}
		e.Data = []byte(data)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) taskBytes(ctx context.Context, id, col string) ([]byte, error) {
	if uuid.Validate(id) != nil {
		return nil, ErrNotFound
	}
	var b []byte
	err := p.pool.QueryRow(ctx, `SELECT `+col+` FROM tasks WHERE id = $1`, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && b == nil {
		return nil, ErrNotFound
	}
	return b, err
}

func (p *Postgres) TaskBundle(ctx context.Context, id string) ([]byte, error) {
	return p.taskBytes(ctx, id, "bundle")
}

func (p *Postgres) TaskCheckpoint(ctx context.Context, id string) ([]byte, error) {
	return p.taskBytes(ctx, id, "checkpoint")
}

func (p *Postgres) RequestResume(ctx context.Context, id, action, text, by string) (Task, error) {
	if uuid.Validate(id) != nil {
		return Task{}, ErrNotFound
	}
	t, err := scanTask(p.pool.QueryRow(ctx, `UPDATE tasks SET status = 'queued', resume_action = $2, resume_text = $3, resumed_by = $4,
		exit_code = NULL, error = '', finished_at = NULL, cancel_requested = false, cancelled_by = '', notice_pending = false
		WHERE id = $1 AND status = 'awaiting_approval' AND checkpoint IS NOT NULL RETURNING `+taskCols, id, action, text, by))
	if errors.Is(err, ErrNotFound) {
		if _, gerr := p.GetTask(ctx, id); gerr != nil {
			return Task{}, gerr
		}
		return Task{}, ErrConflict
	}
	return t, err
}

func (p *Postgres) StartPublish(ctx context.Context, id, by string, draft bool) (Task, error) {
	if uuid.Validate(id) != nil {
		return Task{}, ErrNotFound
	}
	t, err := scanTask(p.pool.QueryRow(ctx, `UPDATE tasks SET publish_state = 'running', publish_error = '', publish_started_at = $3,
		published_by = $2, pr_draft = $4
		WHERE id = $1 AND status = 'done' AND commit_sha <> '' AND bundle IS NOT NULL AND publish_state NOT IN ('running', 'done')
		RETURNING `+taskCols, id, by, p.ts(), draft))
	if errors.Is(err, ErrNotFound) {
		if _, gerr := p.GetTask(ctx, id); gerr != nil {
			return Task{}, gerr
		}
		return Task{}, ErrConflict
	}
	return t, err
}

func (p *Postgres) FinishPublish(ctx context.Context, id string, o PublishOutcome) error {
	if o.Error != "" {
		_, err := p.pool.Exec(ctx, `UPDATE tasks SET publish_state = 'failed', publish_error = $2 WHERE id = $1`, id, o.Error)
		return err
	}
	now := p.ts()
	_, err := p.pool.Exec(ctx, `WITH t AS (UPDATE tasks SET publish_state = 'done', publish_error = '', pr_url = $2, pr_number = $3, pr_draft = $4,
			published_at = $5 WHERE id = $1 RETURNING id, repo_id, kind, branch, base_branch, model)
		INSERT INTO pull_requests (id, repo_id, number, url, branch, base_branch, task_id, model, state, created_at)
		SELECT $6, repo_id, $3, $2, branch, base_branch, id, model, 'open', $5 FROM t WHERE repo_id IS NOT NULL AND kind <> 'revise' AND $3 > 0
		ON CONFLICT (repo_id, number) DO NOTHING`, id, o.URL, o.Number, o.Draft, now, uuid.NewString())
	return err
}

func (p *Postgres) FailStalePublishes(ctx context.Context, before time.Time) (int, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE tasks SET publish_state = 'failed', publish_error = 'the console publishing this task stopped'
		WHERE publish_state = 'running' AND publish_started_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (p *Postgres) LastEventSeq(ctx context.Context, taskID string) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT COALESCE(max(seq), 0) FROM task_events WHERE task_id = $1`, taskID).Scan(&n)
	return n, err
}

func (p *Postgres) FindRepo(ctx context.Context, hostID, path string) (Repo, error) {
	if uuid.Validate(hostID) != nil {
		return Repo{}, ErrNotFound
	}
	return scanRepo(p.pool.QueryRow(ctx, `SELECT `+repoCols+` FROM repos WHERE host_id = $1 AND lower(path) = lower($2) LIMIT 1`, hostID, path))
}

func (p *Postgres) NewDelivery(ctx context.Context, hostID, deliveryID string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `INSERT INTO webhook_deliveries (host_id, delivery_id, received_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		hostID, deliveryID, p.ts())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) DeleteDeliveriesBefore(ctx context.Context, before time.Time) (int, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM webhook_deliveries WHERE received_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

const profileCols = `name, provider, model, api_key_env, base_url, region, input_price, output_price, cached_input_price, cache_write_price, created_by, created_at, updated_at`

func scanProfile(row pgx.Row) (ModelProfile, error) {
	var m ModelProfile
	err := row.Scan(&m.Name, &m.Provider, &m.Model, &m.APIKeyEnv, &m.BaseURL, &m.Region, &m.InputPrice, &m.OutputPrice,
		&m.CachedInputPrice, &m.CacheWritePrice, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ModelProfile{}, ErrNotFound
	}
	return m, err
}

func (p *Postgres) ListModelProfiles(ctx context.Context) ([]ModelProfile, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+profileCols+` FROM model_profiles ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ModelProfile{}
	for rows.Next() {
		m, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *Postgres) GetModelProfile(ctx context.Context, name string) (ModelProfile, error) {
	return scanProfile(p.pool.QueryRow(ctx, `SELECT `+profileCols+` FROM model_profiles WHERE name = $1`, name))
}

func (p *Postgres) PutModelProfile(ctx context.Context, m ModelProfile) (ModelProfile, error) {
	now := p.ts()
	return scanProfile(p.pool.QueryRow(ctx, `INSERT INTO model_profiles (`+profileCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12)
		ON CONFLICT (name) DO UPDATE SET provider = EXCLUDED.provider, model = EXCLUDED.model, api_key_env = EXCLUDED.api_key_env,
			base_url = EXCLUDED.base_url, region = EXCLUDED.region, input_price = EXCLUDED.input_price, output_price = EXCLUDED.output_price,
			cached_input_price = EXCLUDED.cached_input_price, cache_write_price = EXCLUDED.cache_write_price,
			updated_at = EXCLUDED.updated_at
		RETURNING `+profileCols, m.Name, m.Provider, m.Model, m.APIKeyEnv, m.BaseURL, m.Region, m.InputPrice, m.OutputPrice,
		m.CachedInputPrice, m.CacheWritePrice, m.CreatedBy, now))
}

func (p *Postgres) DeleteModelProfile(ctx context.Context, name string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM model_profiles WHERE name = $1`, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) TokensUsed(ctx context.Context, since time.Time, repoPath string) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT COALESCE(sum(input_tokens + output_tokens), 0)::bigint FROM tasks
		WHERE finished_at >= $1 AND ($2 = '' OR repo_path = $2)`, since.UTC(), repoPath).Scan(&n)
	return n, err
}

func (p *Postgres) UsageByRepo(ctx context.Context, since time.Time) ([]RepoUsage, error) {
	rows, err := p.pool.Query(ctx, `SELECT repo_path, count(*), COALESCE(sum(input_tokens), 0)::bigint, COALESCE(sum(output_tokens), 0)::bigint,
		COALESCE(sum(cost_usd), 0), COALESCE(sum(review_tokens), 0)::bigint, COALESCE(sum(review_cost_usd), 0)
		FROM tasks WHERE finished_at >= $1 AND kind <> 'setup' GROUP BY repo_path
		ORDER BY sum(cost_usd) DESC, sum(input_tokens + output_tokens) DESC`, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RepoUsage{}
	for rows.Next() {
		var u RepoUsage
		if err := rows.Scan(&u.RepoPath, &u.Tasks, &u.InputTokens, &u.OutputTokens, &u.CostUSD, &u.ReviewTokens, &u.ReviewCostUSD); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (p *Postgres) DailyStats(ctx context.Context, since time.Time) ([]DayStat, error) {
	rows, err := p.pool.Query(ctx, `SELECT date_trunc('day', finished_at AT TIME ZONE 'UTC') AS day, count(*),
		count(*) FILTER (WHERE status = 'done'),
		count(*) FILTER (WHERE status IN ('failed', 'budget_exceeded', 'usage_error', 'error')),
		count(*) FILTER (WHERE status = 'cancelled'),
		count(*) FILTER (WHERE status = 'awaiting_approval'),
		count(*) FILTER (WHERE publish_state = 'done' AND kind <> 'revise'),
		COALESCE(sum(input_tokens), 0)::bigint, COALESCE(sum(output_tokens), 0)::bigint, COALESCE(sum(cost_usd), 0),
		COALESCE(avg(EXTRACT(EPOCH FROM finished_at - started_at)) FILTER (WHERE started_at IS NOT NULL), 0)
		FROM tasks WHERE finished_at >= $1 AND kind <> 'setup' GROUP BY day ORDER BY day`, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DayStat{}
	for rows.Next() {
		var d DayStat
		var day time.Time
		if err := rows.Scan(&day, &d.Tasks, &d.Done, &d.Failed, &d.Cancelled, &d.Plans, &d.Published, &d.InputTokens, &d.OutputTokens, &d.CostUSD, &d.AvgSeconds); err != nil {
			return nil, err
		}
		d.Day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *Postgres) CountTasks(ctx context.Context) (map[string]int, error) {
	rows, err := p.pool.Query(ctx, `SELECT status, count(*) FROM tasks GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

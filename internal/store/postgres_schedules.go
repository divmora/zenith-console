package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const scheduleCols = `id::text, name, repo_id::text, cron, prompt, persona, model, approve_plan, enabled, next_run_at, last_run_at,
	COALESCE(last_task_id::text, ''), created_by, created_at`

func scanSchedule(row pgx.Row) (Schedule, error) {
	var s Schedule
	err := row.Scan(&s.ID, &s.Name, &s.RepoID, &s.Cron, &s.Prompt, &s.Persona, &s.Model, &s.ApprovePlan, &s.Enabled, &s.NextRunAt, &s.LastRunAt,
		&s.LastTaskID, &s.CreatedBy, &s.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	return s, err
}

func (p *Postgres) CreateSchedule(ctx context.Context, s Schedule) (Schedule, error) {
	if uuid.Validate(s.RepoID) != nil {
		return Schedule{}, ErrNotFound
	}
	s.ID, s.CreatedAt = uuid.NewString(), p.ts()
	out, err := scanSchedule(p.pool.QueryRow(ctx, `INSERT INTO schedules (id, name, repo_id, cron, prompt, persona, model, approve_plan, enabled, next_run_at, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+scheduleCols,
		s.ID, s.Name, s.RepoID, s.Cron, s.Prompt, s.Persona, s.Model, s.ApprovePlan, s.Enabled, s.NextRunAt, s.CreatedBy, s.CreatedAt))
	if isFK(err) {
		return Schedule{}, ErrNotFound
	}
	if err != nil {
		return Schedule{}, fmt.Errorf("store: create schedule: %w", err)
	}
	return out, nil
}

func (p *Postgres) GetSchedule(ctx context.Context, id string) (Schedule, error) {
	if uuid.Validate(id) != nil {
		return Schedule{}, ErrNotFound
	}
	return scanSchedule(p.pool.QueryRow(ctx, `SELECT `+scheduleCols+` FROM schedules WHERE id = $1`, id))
}

func (p *Postgres) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+scheduleCols+` FROM schedules ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateSchedule(ctx context.Context, s Schedule) (Schedule, error) {
	if uuid.Validate(s.ID) != nil {
		return Schedule{}, ErrNotFound
	}
	return scanSchedule(p.pool.QueryRow(ctx, `UPDATE schedules SET name = $2, cron = $3, prompt = $4, persona = $5, model = $6, approve_plan = $7,
		enabled = $8, next_run_at = $9 WHERE id = $1 RETURNING `+scheduleCols,
		s.ID, s.Name, s.Cron, s.Prompt, s.Persona, s.Model, s.ApprovePlan, s.Enabled, s.NextRunAt))
}

func (p *Postgres) DeleteSchedule(ctx context.Context, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM schedules WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ClaimDueSchedule(ctx context.Context, now time.Time, next func(Schedule) *time.Time) (*Schedule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	s, err := scanSchedule(tx.QueryRow(ctx, `SELECT `+scheduleCols+` FROM schedules WHERE enabled AND next_run_at <= $1
		ORDER BY next_run_at LIMIT 1 FOR UPDATE SKIP LOCKED`, now.UTC()))
	if errors.Is(err, ErrNotFound) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	at := now.UTC().Truncate(time.Microsecond)
	s.LastRunAt, s.NextRunAt = &at, next(s)
	if _, err := tx.Exec(ctx, `UPDATE schedules SET last_run_at = $2, next_run_at = $3 WHERE id = $1`, s.ID, s.LastRunAt, s.NextRunAt); err != nil {
		return nil, err
	}
	return &s, tx.Commit(ctx)
}

func (p *Postgres) SetScheduleTask(ctx context.Context, id, taskID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE schedules SET last_task_id = NULLIF($2, '')::uuid WHERE id = $1`, id, taskID)
	return err
}

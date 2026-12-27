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
	COALESCE(last_task_id::text, ''), created_by, created_at, kind, personas, areas, max_tokens`

func scanSchedule(row pgx.Row) (Schedule, error) {
	var s Schedule
	err := row.Scan(&s.ID, &s.Name, &s.RepoID, &s.Cron, &s.Prompt, &s.Persona, &s.Model, &s.ApprovePlan, &s.Enabled, &s.NextRunAt, &s.LastRunAt,
		&s.LastTaskID, &s.CreatedBy, &s.CreatedAt, &s.Kind, &s.Personas, &s.Areas, &s.MaxTokens)
	if errors.Is(err, pgx.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	return s, err
}

// textArray is l for a NOT NULL array column: pgx stores nil as NULL.
func textArray(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func (p *Postgres) CreateSchedule(ctx context.Context, s Schedule) (Schedule, error) {
	if uuid.Validate(s.RepoID) != nil {
		return Schedule{}, ErrNotFound
	}
	s.ID, s.CreatedAt = uuid.NewString(), p.ts()
	out, err := scanSchedule(p.pool.QueryRow(ctx, `INSERT INTO schedules (id, name, repo_id, cron, prompt, persona, model, approve_plan, enabled, next_run_at, created_by, created_at,
		kind, personas, areas, max_tokens)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) RETURNING `+scheduleCols,
		s.ID, s.Name, s.RepoID, s.Cron, s.Prompt, s.Persona, s.Model, s.ApprovePlan, s.Enabled, s.NextRunAt, s.CreatedBy, s.CreatedAt,
		s.Kind, textArray(s.Personas), textArray(s.Areas), s.MaxTokens))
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
		enabled = $8, next_run_at = $9, personas = $10, areas = $11, max_tokens = $12 WHERE id = $1 RETURNING `+scheduleCols,
		s.ID, s.Name, s.Cron, s.Prompt, s.Persona, s.Model, s.ApprovePlan, s.Enabled, s.NextRunAt,
		textArray(s.Personas), textArray(s.Areas), s.MaxTokens))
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

func (p *Postgres) ListAreaScans(ctx context.Context, scheduleID string) ([]AreaScan, error) {
	out := []AreaScan{}
	if scheduleID != "" && uuid.Validate(scheduleID) != nil {
		return out, nil
	}
	// The task's own status also covers one that was cancelled in the queue
	// or whose console stopped.
	rows, err := p.pool.Query(ctx, `SELECT a.schedule_id::text, a.persona, a.area, COALESCE(a.task_id::text, ''), a.state, a.covered,
		COALESCE(t.status, a.status), a.found, a.started_at, a.scanned_at, a.checked_at, a.missing
		FROM schedule_scans a LEFT JOIN tasks t ON t.id = a.task_id
		WHERE $1 = '' OR a.schedule_id = NULLIF($1, '')::uuid ORDER BY a.schedule_id, a.persona, a.area`, scheduleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a AreaScan
		if err := rows.Scan(&a.ScheduleID, &a.Persona, &a.Area, &a.TaskID, &a.State, &a.Covered,
			&a.Status, &a.Found, &a.StartedAt, &a.ScannedAt, &a.CheckedAt, &a.Missing); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *Postgres) StartAreaScan(ctx context.Context, a AreaScan, t Task) (Task, error) {
	if uuid.Validate(a.ScheduleID) != nil {
		return Task{}, ErrNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if t, err = p.insertTask(ctx, tx, t); err != nil {
		return Task{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE schedules SET last_task_id = $2 WHERE id = $1`, a.ScheduleID, t.ID)
	if err != nil {
		return Task{}, err
	}
	if tag.RowsAffected() == 0 {
		return Task{}, ErrNotFound
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schedule_scans (schedule_id, persona, area, task_id, state, started_at) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (schedule_id, persona, area) DO UPDATE SET task_id = EXCLUDED.task_id, state = EXCLUDED.state, started_at = EXCLUDED.started_at,
			status = '', found = 0, covered = false, checked_at = NULL, missing = false`,
		a.ScheduleID, a.Persona, a.Area, t.ID, a.State, t.CreatedAt); err != nil {
		return Task{}, err
	}
	return t, tx.Commit(ctx)
}

func (p *Postgres) SkipArea(ctx context.Context, a AreaScan) error {
	if uuid.Validate(a.ScheduleID) != nil {
		return ErrNotFound
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO schedule_scans (schedule_id, persona, area, checked_at, missing) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (schedule_id, persona, area) DO UPDATE SET checked_at = EXCLUDED.checked_at, missing = EXCLUDED.missing`,
		a.ScheduleID, a.Persona, a.Area, p.ts(), a.Missing)
	if isFK(err) {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) FinishAreaScan(ctx context.Context, taskID, status string, found int, covered bool) error {
	if uuid.Validate(taskID) != nil {
		return nil
	}
	_, err := p.pool.Exec(ctx, `UPDATE schedule_scans SET status = $2, found = $3, covered = $4,
		scanned_at = CASE WHEN $5 THEN $6 ELSE scanned_at END WHERE task_id = $1`,
		taskID, status, found, covered, scanEnded(status), p.ts())
	return err
}

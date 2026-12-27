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

const channelCols = `id::text, name, kind, url_env, secret_env, repo_ids, events, summary, include_title, summary_from, created_by, created_at`

func scanChannel(row pgx.Row) (NotificationChannel, error) {
	var c NotificationChannel
	err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.URLEnv, &c.SecretEnv, &c.RepoIDs, &c.Events, &c.Summary, &c.IncludeTitle, &c.SummaryFrom, &c.CreatedBy, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

func collect[T any](rows pgx.Rows, err error, scan func(pgx.Row) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateChannel(ctx context.Context, c NotificationChannel) (NotificationChannel, error) {
	c = c.clone()
	return scanChannel(p.pool.QueryRow(ctx, `INSERT INTO notification_channels (id, name, kind, url_env, secret_env, repo_ids, events, summary, include_title, summary_from, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $10) RETURNING `+channelCols,
		uuid.NewString(), c.Name, c.Kind, c.URLEnv, c.SecretEnv, c.RepoIDs, c.Events, c.Summary, c.IncludeTitle, p.ts(), c.CreatedBy))
}

func (p *Postgres) UpdateChannel(ctx context.Context, c NotificationChannel) (NotificationChannel, error) {
	if uuid.Validate(c.ID) != nil {
		return NotificationChannel{}, ErrNotFound
	}
	c = c.clone()
	return scanChannel(p.pool.QueryRow(ctx, `UPDATE notification_channels SET name = $2, kind = $3, url_env = $4, secret_env = $5, repo_ids = $6, events = $7,
		summary_from = CASE WHEN summary = '' THEN $10 ELSE summary_from END, summary = $8, include_title = $9 WHERE id = $1 RETURNING `+channelCols,
		c.ID, c.Name, c.Kind, c.URLEnv, c.SecretEnv, c.RepoIDs, c.Events, c.Summary, c.IncludeTitle, p.ts()))
}

func (p *Postgres) GetChannel(ctx context.Context, id string) (NotificationChannel, error) {
	if uuid.Validate(id) != nil {
		return NotificationChannel{}, ErrNotFound
	}
	return scanChannel(p.pool.QueryRow(ctx, `SELECT `+channelCols+` FROM notification_channels WHERE id = $1`, id))
}

func (p *Postgres) ListChannels(ctx context.Context) ([]NotificationChannel, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+channelCols+` FROM notification_channels ORDER BY created_at, id`)
	return collect(rows, err, scanChannel)
}

func (p *Postgres) DeleteChannel(ctx context.Context, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM notification_channels WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return err
}

const subscriberCols = `subject, email, groups, verified, all_tasks, events, summary, include_title, summary_from`

func scanSubscriber(row pgx.Row) (Subscriber, error) {
	var s Subscriber
	err := row.Scan(&s.Subject, &s.Email, &s.Groups, &s.Verified, &s.AllTasks, &s.Events, &s.Summary, &s.IncludeTitle, &s.SummaryFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return s, err
}

func (p *Postgres) GetSubscriber(ctx context.Context, subject string) (Subscriber, error) {
	return scanSubscriber(p.pool.QueryRow(ctx, `SELECT `+subscriberCols+` FROM notification_subscribers WHERE subject = $1`, subject))
}

func (p *Postgres) PutSubscriber(ctx context.Context, s Subscriber) (Subscriber, error) {
	s = s.clone()
	return scanSubscriber(p.pool.QueryRow(ctx, `INSERT INTO notification_subscribers AS n (`+subscriberCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (subject) DO UPDATE SET email = EXCLUDED.email, groups = EXCLUDED.groups, verified = EXCLUDED.verified, all_tasks = EXCLUDED.all_tasks,
			events = EXCLUDED.events, summary = EXCLUDED.summary, include_title = EXCLUDED.include_title,
			summary_from = CASE WHEN n.summary = '' THEN EXCLUDED.summary_from ELSE n.summary_from END
		RETURNING `+subscriberCols,
		s.Subject, s.Email, s.Groups, s.Verified, s.AllTasks, s.Events, s.Summary, s.IncludeTitle, p.ts()))
}

func (p *Postgres) ListSubscribers(ctx context.Context) ([]Subscriber, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+subscriberCols+` FROM notification_subscribers ORDER BY subject`)
	return collect(rows, err, scanSubscriber)
}

func (p *Postgres) UpdateSubscriberIdentity(ctx context.Context, subject, email string, groups []string, verified bool) error {
	_, err := p.pool.Exec(ctx, `UPDATE notification_subscribers SET email = $2, groups = $3, verified = $4 WHERE subject = $1`, subject, email, list(groups), verified)
	return err
}

func (p *Postgres) PendingNotices(ctx context.Context, limit int) ([]Task, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+taskCols+` FROM tasks WHERE notice_pending ORDER BY finished_at, id LIMIT $1`, limit)
	return collect(rows, err, scanTask)
}

func (p *Postgres) AddTaskNotices(ctx context.Context, t Task, ns []Notification) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE tasks SET notice_pending = false WHERE id = $1 AND notice_pending AND status = $2 AND finished_at = $3`, t.ID, t.Status, t.FinishedAt)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		for _, n := range ns {
			if _, err := p.insertNotification(ctx, tx, n); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *Postgres) insertNotification(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, n Notification) (Notification, error) {
	n.ID, n.CreatedAt, n.Status = uuid.NewString(), p.ts(), NotificationQueued
	n.NextAttemptAt = n.CreatedAt
	_, err := db.Exec(ctx, `INSERT INTO notifications (id, channel_id, subject, event, message, status, next_attempt_at, created_at)
		VALUES ($1, NULLIF($2, '')::uuid, NULLIF($3, ''), $4, $5, $6, $7, $7)`, n.ID, n.ChannelID, n.Subject, n.Event, n.Message, n.Status, n.CreatedAt)
	if isFK(err) {
		return n, ErrNotFound
	}
	if err != nil {
		return n, fmt.Errorf("store: add notification: %w", err)
	}
	return n, nil
}

func (p *Postgres) AddNotification(ctx context.Context, n Notification) (Notification, error) {
	return p.insertNotification(ctx, p.pool, n)
}

func (p *Postgres) AddSummary(ctx context.Context, n Notification, from, to time.Time) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		q, id := `UPDATE notification_channels SET summary_from = $3 WHERE id::text = $1 AND summary_from = $2 AND summary <> ''`, n.ChannelID
		if n.Subject != "" {
			q, id = `UPDATE notification_subscribers SET summary_from = $3 WHERE subject = $1 AND summary_from = $2 AND summary <> ''`, n.Subject
		}
		tag, err := tx.Exec(ctx, q, id, from.UTC(), to.UTC())
		if err != nil || tag.RowsAffected() == 0 || len(n.Message) == 0 {
			return err
		}
		_, err = p.insertNotification(ctx, tx, n)
		return err
	})
}

func (p *Postgres) CountNewFindings(ctx context.Context, from, to time.Time, repoIDs []string) ([]FindingCount, error) {
	rows, err := p.pool.Query(ctx, `SELECT f.repo_id::text, r.path, f.severity, count(*) FROM findings f JOIN repos r ON r.id = f.repo_id
		WHERE f.first_seen_at >= $1 AND f.first_seen_at < $2 AND f.status IN ('open', 'in_progress') AND (cardinality($3::uuid[]) = 0 OR f.repo_id = ANY($3))
		GROUP BY f.repo_id, r.path, f.severity ORDER BY r.path, f.repo_id, array_position($4::text[], f.severity)`, from.UTC(), to.UTC(), list(repoIDs), severityNames())
	return collect(rows, err, func(row pgx.Row) (FindingCount, error) {
		var c FindingCount
		err := row.Scan(&c.RepoID, &c.RepoPath, &c.Severity, &c.Count)
		return c, err
	})
}

const notificationQuery = `SELECT n.id::text, COALESCE(n.channel_id::text, ''), COALESCE(n.subject, ''), COALESCE(c.name, s.email, ''), n.event, n.message, n.status, n.attempts,
	n.next_attempt_at, n.error, n.created_at, n.sent_at
	FROM %s n LEFT JOIN notification_channels c ON c.id = n.channel_id LEFT JOIN notification_subscribers s ON s.subject = n.subject`

func scanNotification(row pgx.Row) (Notification, error) {
	var n Notification
	err := row.Scan(&n.ID, &n.ChannelID, &n.Subject, &n.Recipient, &n.Event, &n.Message, &n.Status, &n.Attempts, &n.NextAttemptAt, &n.Error, &n.CreatedAt, &n.SentAt)
	return n, err
}

func (p *Postgres) ClaimNotifications(ctx context.Context, retry time.Time, limit int) ([]Notification, error) {
	rows, err := p.pool.Query(ctx, `WITH claimed AS (UPDATE notifications SET attempts = attempts + 1, next_attempt_at = $2 WHERE id IN (
			SELECT id FROM notifications WHERE status = 'queued' AND next_attempt_at <= $1 ORDER BY next_attempt_at, id LIMIT $3 FOR UPDATE SKIP LOCKED) RETURNING *) `+
		fmt.Sprintf(notificationQuery, "claimed"), p.ts(), retry.UTC(), limit)
	return collect(rows, err, scanNotification)
}

func (p *Postgres) FinishNotification(ctx context.Context, n Notification, problem string, next *time.Time) error {
	// The attempt keeps a console that took too long from undoing a later one.
	_, err := p.pool.Exec(ctx, `UPDATE notifications SET error = $3, next_attempt_at = COALESCE($4, next_attempt_at),
		status = CASE WHEN $3 = '' THEN 'sent' WHEN $4::timestamptz IS NULL THEN 'failed' ELSE 'queued' END,
		sent_at = CASE WHEN $3 = '' THEN $5::timestamptz END WHERE id = $1 AND attempts = $2 AND status = 'queued'`, n.ID, n.Attempts, problem, next, p.ts())
	return err
}

func (p *Postgres) RetryNotification(ctx context.Context, id string) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `UPDATE notifications SET status = 'queued', attempts = 0, next_attempt_at = $2 WHERE id = $1 AND status = 'failed'`, id, p.ts())
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	var exists bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notifications WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrConflict
	}
	return ErrNotFound
}

func (p *Postgres) ListNotifications(ctx context.Context, status string, limit int) ([]Notification, error) {
	rows, err := p.pool.Query(ctx, fmt.Sprintf(notificationQuery, "notifications")+` WHERE $1 = '' OR n.status = $1 ORDER BY n.created_at DESC, n.id LIMIT $2`, status, limit)
	return collect(rows, err, scanNotification)
}

func (p *Postgres) DeleteNotificationsBefore(ctx context.Context, t time.Time) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM notifications WHERE status <> 'queued' AND created_at < $1`, t.UTC())
	return err
}

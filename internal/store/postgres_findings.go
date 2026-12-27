package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/divmora/zenith/pkg/protocol"
)

const findingCols = `f.id::text, f.repo_id::text, r.path, f.fingerprint, f.title, f.category, f.severity, f.confidence, f.path, f.start_line, f.end_line,
	f.evidence, f.description, f.suggested_fix, f.how_to_check, f.persona, f.base_branch, f.base_sha, COALESCE(f.scan_task_id::text, ''),
	f.first_seen_at, f.last_seen_at, f.status, COALESCE(f.task_id::text, ''), f.started_by, f.started_at, f.pr_url, f.pr_number, f.pr_state,
	f.dismissed_by, f.dismissed_at, f.dismiss_reason, f.fixed_at`

func scanFinding(row pgx.Row) (Finding, error) {
	var f Finding
	err := row.Scan(&f.ID, &f.RepoID, &f.RepoPath, &f.Fingerprint, &f.Title, &f.Category, &f.Severity, &f.Confidence, &f.Path, &f.StartLine, &f.EndLine,
		&f.Evidence, &f.Description, &f.SuggestedFix, &f.HowToCheck, &f.Persona, &f.BaseBranch, &f.BaseSHA, &f.ScanTaskID,
		&f.FirstSeenAt, &f.LastSeenAt, &f.Status, &f.TaskID, &f.StartedBy, &f.StartedAt, &f.PRURL, &f.PRNumber, &f.PRState,
		&f.DismissedBy, &f.DismissedAt, &f.DismissReason, &f.FixedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Finding{}, ErrNotFound
	}
	return f, err
}

func scanFindings(rows pgx.Rows) ([]Finding, error) {
	defer rows.Close()
	out := []Finding{}
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (p *Postgres) SaveFindings(ctx context.Context, s Scan, fs []protocol.Finding) (int, error) {
	if uuid.Validate(s.RepoID) != nil {
		return 0, ErrNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	added, now := 0, p.ts()
	for _, f := range fs {
		f = cleanFinding(f)
		var isNew bool
		// xmax is 0 only on a row this statement inserted.
		err := tx.QueryRow(ctx, `INSERT INTO findings (id, repo_id, fingerprint, title, category, severity, confidence, path, start_line, end_line,
				evidence, description, suggested_fix, how_to_check, persona, base_branch, base_sha, scan_task_id, first_seen_at, last_seen_at, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, NULLIF($18, '')::uuid, $19, $19, 'open')
			ON CONFLICT (repo_id, fingerprint) DO UPDATE SET title = EXCLUDED.title, category = EXCLUDED.category, severity = EXCLUDED.severity,
				confidence = EXCLUDED.confidence, path = EXCLUDED.path, start_line = EXCLUDED.start_line, end_line = EXCLUDED.end_line,
				evidence = EXCLUDED.evidence, description = EXCLUDED.description, suggested_fix = EXCLUDED.suggested_fix,
				how_to_check = EXCLUDED.how_to_check, persona = EXCLUDED.persona, base_branch = EXCLUDED.base_branch, base_sha = EXCLUDED.base_sha,
				scan_task_id = EXCLUDED.scan_task_id, last_seen_at = EXCLUDED.last_seen_at,
				status = CASE WHEN findings.fixed_at < $20 THEN 'open' ELSE findings.status END,
				fixed_at = CASE WHEN findings.fixed_at < $20 THEN NULL ELSE findings.fixed_at END
			RETURNING xmax = 0`,
			uuid.NewString(), s.RepoID, f.Fingerprint, f.Title, f.Category, f.Severity, f.Confidence, f.Path, f.StartLine, f.EndLine,
			f.Evidence, f.Description, f.SuggestedFix, f.HowToCheck, s.Persona, s.BaseBranch, s.BaseSHA, s.TaskID, now, s.StartedAt.UTC()).Scan(&isNew)
		if isFK(err) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, fmt.Errorf("store: save finding: %w", err)
		}
		if isNew {
			added++
		}
	}
	return added, tx.Commit(ctx)
}

func (p *Postgres) GetFinding(ctx context.Context, id string) (Finding, error) {
	if uuid.Validate(id) != nil {
		return Finding{}, ErrNotFound
	}
	return scanFinding(p.pool.QueryRow(ctx, `SELECT `+findingCols+` FROM findings f JOIN repos r ON r.id = f.repo_id WHERE f.id = $1`, id))
}

func (p *Postgres) ListFindings(ctx context.Context, q FindingFilter) ([]Finding, int, error) {
	if q.RepoID != "" && uuid.Validate(q.RepoID) != nil {
		return []Finding{}, 0, nil
	}
	const where = ` WHERE ($1 = '' OR f.repo_id = NULLIF($1, '')::uuid) AND (cardinality($2::text[]) = 0 OR f.severity = ANY($2))
		AND (cardinality($3::text[]) = 0 OR f.category = ANY($3)) AND (cardinality($4::text[]) = 0 OR f.status = ANY($4))
		AND (cardinality($5::uuid[]) = 0 OR f.repo_id = ANY($5))`
	args := []any{q.RepoID, list(q.Severities), list(q.Categories), list(q.Statuses), list(q.RepoIDs)}
	var total int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM findings f`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := p.pool.Query(ctx, `SELECT `+findingCols+` FROM findings f JOIN repos r ON r.id = f.repo_id`+where+`
		ORDER BY array_position($6::text[], f.severity), f.first_seen_at DESC, f.id LIMIT NULLIF($7, 0) OFFSET $8`,
		append(args, severityNames(), q.Limit, max(q.Offset, 0))...)
	if err != nil {
		return nil, 0, err
	}
	out, err := scanFindings(rows)
	return out, total, err
}

// list is s, never nil (which would be NULL).
func list(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// findingConflict says why an update that needs a certain state changed
// nothing.
func (p *Postgres) findingConflict(ctx context.Context, id string) error {
	if _, err := p.GetFinding(ctx, id); err != nil {
		return err
	}
	return ErrConflict
}

func (p *Postgres) StartFinding(ctx context.Context, id string, t Task) (Task, error) {
	if uuid.Validate(id) != nil {
		return Task{}, ErrNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// The lock keeps a second start waiting until this one is done.
	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM findings WHERE id = $1 FOR UPDATE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	if status != FindingOpen {
		return Task{}, ErrConflict
	}
	t.FindingID = id
	if t, err = p.insertTask(ctx, tx, t); err != nil {
		return Task{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE findings SET status = 'in_progress', task_id = $2, started_by = $3, started_at = $4,
		pr_url = '', pr_number = 0, pr_state = '', pr_checked_at = NULL WHERE id = $1`, id, t.ID, t.CreatedBy, t.CreatedAt); err != nil {
		return Task{}, err
	}
	return t, tx.Commit(ctx)
}

// findingIdle is true for a finding f whose task doesn't run.
const findingIdle = `NOT EXISTS (SELECT 1 FROM tasks t WHERE t.id = f.task_id AND (t.status IN ('queued', 'running') OR t.publish_state = 'running'))`

func (p *Postgres) DismissFinding(ctx context.Context, id, by, reason string) (Finding, error) {
	if uuid.Validate(id) != nil {
		return Finding{}, ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `UPDATE findings f SET status = 'dismissed', dismissed_by = $2, dismissed_at = $3, dismiss_reason = $4
		WHERE f.id = $1 AND f.status IN ('open', 'in_progress') AND `+findingIdle, id, by, p.ts(), reason)
	if err != nil {
		return Finding{}, err
	}
	if tag.RowsAffected() == 0 {
		return Finding{}, p.findingConflict(ctx, id)
	}
	return p.GetFinding(ctx, id)
}

func (p *Postgres) ReopenFinding(ctx context.Context, id string) (Finding, error) {
	if uuid.Validate(id) != nil {
		return Finding{}, ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, `UPDATE findings f SET status = 'open', dismissed_by = '', dismissed_at = NULL, dismiss_reason = '', fixed_at = NULL
		WHERE f.id = $1 AND f.status <> 'open' AND `+findingIdle, id)
	if err != nil {
		return Finding{}, err
	}
	if tag.RowsAffected() == 0 {
		return Finding{}, p.findingConflict(ctx, id)
	}
	return p.GetFinding(ctx, id)
}

func (p *Postgres) SyncFindings(ctx context.Context) error {
	for _, q := range []string{
		`UPDATE findings f SET status = 'in_progress', pr_url = t.pr_url, pr_number = t.pr_number, pr_state = 'open', pr_checked_at = NULL
			FROM tasks t WHERE t.id = f.task_id AND f.status IN ('open', 'in_progress') AND f.pr_url = '' AND t.pr_url <> ''`,
		`UPDATE findings f SET status = 'in_progress' FROM tasks t
			WHERE t.id = f.task_id AND f.status = 'open' AND (t.status IN ('queued', 'running') OR t.publish_state = 'running')`,
		`UPDATE findings f SET status = 'open' WHERE f.status = 'in_progress' AND f.pr_url = '' AND NOT EXISTS (
			SELECT 1 FROM tasks t WHERE t.id = f.task_id AND (t.status IN ('queued', 'running', 'awaiting_approval') OR t.status = 'done' AND t.commit_sha <> ''))`,
	} {
		if _, err := p.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("store: sync findings: %w", err)
		}
	}
	return nil
}

func (p *Postgres) ClaimPullRequestChecks(ctx context.Context, before time.Time, limit int) ([]Finding, error) {
	rows, err := p.pool.Query(ctx, `UPDATE findings f SET pr_checked_at = $1 FROM repos r WHERE r.id = f.repo_id AND f.id IN (
			SELECT id FROM findings WHERE pr_state = 'open' AND status IN ('open', 'in_progress') AND (pr_checked_at IS NULL OR pr_checked_at < $2)
			ORDER BY pr_checked_at NULLS FIRST, id LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING `+findingCols, p.ts(), before.UTC(), limit)
	if err != nil {
		return nil, err
	}
	return scanFindings(rows)
}

func (p *Postgres) ClosePullRequest(ctx context.Context, id, prURL, state string, at time.Time) (bool, error) {
	status, fixed := FindingOpen, (*time.Time)(nil)
	if state == PRMerged {
		at = at.UTC()
		status, fixed = FindingFixed, &at
	}
	tag, err := p.pool.Exec(ctx, `UPDATE findings SET pr_state = $3, status = $4, fixed_at = $5
		WHERE id = $1 AND pr_url = $2 AND pr_state = 'open' AND status IN ('open', 'in_progress')`, id, prURL, state, status, fixed)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

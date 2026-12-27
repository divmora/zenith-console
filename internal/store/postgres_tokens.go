package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const tokenCols = `id, name, service, subject, email, groups, verified, scopes, repo_ids, created_by, created_at, expires_at, last_used_at`

func scanToken(row pgx.Row) (APIToken, error) {
	var t APIToken
	err := row.Scan(&t.ID, &t.Name, &t.Service, &t.Subject, &t.Email, &t.Groups, &t.Verified, &t.Scopes, &t.RepoIDs,
		&t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (p *Postgres) CreateToken(ctx context.Context, hash []byte, t APIToken) (APIToken, error) {
	t = t.clone()
	t, err := scanToken(p.pool.QueryRow(ctx, `INSERT INTO api_tokens (id, hash, name, service, subject, email, groups, verified, scopes, repo_ids, created_by, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING `+tokenCols,
		uuid.NewString(), hash, t.Name, t.Service, t.Subject, t.Email, t.Groups, t.Verified, t.Scopes, t.RepoIDs, t.CreatedBy, p.ts(), t.ExpiresAt.UTC()))
	if err != nil {
		return APIToken{}, fmt.Errorf("store: create API token: %w", err)
	}
	return t, nil
}

func (p *Postgres) GetToken(ctx context.Context, hash []byte) (APIToken, error) {
	return scanToken(p.pool.QueryRow(ctx, `SELECT `+tokenCols+` FROM api_tokens WHERE hash = $1 AND expires_at > $2`, hash, p.ts()))
}

func (p *Postgres) TouchToken(ctx context.Context, id string) error {
	return p.changeToken(ctx, `UPDATE api_tokens SET last_used_at = $2 WHERE id = $1`, id, p.ts())
}

func (p *Postgres) DeleteToken(ctx context.Context, id string) error {
	return p.changeToken(ctx, `DELETE FROM api_tokens WHERE id = $1`, id)
}

func (p *Postgres) changeToken(ctx context.Context, sql, id string, args ...any) error {
	if uuid.Validate(id) != nil {
		return ErrNotFound
	}
	tag, err := p.pool.Exec(ctx, sql, append([]any{id}, args...)...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListTokens(ctx context.Context) ([]APIToken, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+tokenCols+` FROM api_tokens ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateTokenOwner(ctx context.Context, subject, email string, groups []string, verified bool) error {
	_, err := p.pool.Exec(ctx, `UPDATE api_tokens SET email = $2, groups = $3, verified = $4 WHERE subject = $1 AND NOT service`,
		subject, email, list(groups), verified)
	return err
}

package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/model"
)

const profileColumns = "user_id::text, login, display_name, role, registered_at"

func Write(ctx context.Context, pool *pgxpool.Pool, exec func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
			return err
		}
		return exec(tx)
	})
}

type userQuery interface {
	QueryRow(ctx context.Context, query string, args ...any) pgx.Row
}

func Profile(ctx context.Context, q userQuery, id string) (model.Profile, error) {
	return scanProfile(q.QueryRow(ctx, "SELECT "+profileColumns+" FROM users WHERE user_id = $1", id))
}

func Credentials(ctx context.Context, q userQuery, login string) (model.Profile, string, error) {
	var p model.Profile
	var hash string
	err := q.QueryRow(ctx, "SELECT "+profileColumns+", password_hash FROM users WHERE login = $1", login).
		Scan(&p.UserID, &p.Login, &p.DisplayName, &p.Role, &p.RegisteredAt, &hash)
	p.RegisteredAt = p.RegisteredAt.UTC()
	return p, hash, err
}

func Register(ctx context.Context, tx pgx.Tx, login, hash, name string) (model.Profile, error) {
	return scanProfile(tx.QueryRow(ctx, `INSERT INTO users (user_id, login, password_hash, display_name, role)
		VALUES (gen_random_uuid(), $1, $2, $3, 'user')
		ON CONFLICT (login) DO NOTHING RETURNING `+profileColumns, login, hash, name))
}

func RenameProfile(ctx context.Context, tx pgx.Tx, id, name string) (model.Profile, error) {
	return scanProfile(tx.QueryRow(ctx, "UPDATE users SET display_name = $2 WHERE user_id = $1 RETURNING "+profileColumns, id, name))
}

func scanProfile(row pgx.Row) (model.Profile, error) {
	var p model.Profile
	err := row.Scan(&p.UserID, &p.Login, &p.DisplayName, &p.Role, &p.RegisteredAt)
	p.RegisteredAt = p.RegisteredAt.UTC()
	return p, err
}

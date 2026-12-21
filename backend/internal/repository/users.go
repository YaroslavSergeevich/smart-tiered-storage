package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/internal/dbtx"
	"smart-tiered-storage/internal/storage"
)

const profileColumns = "user_id::text, login, display_name, role, registered_at"

func Write(ctx context.Context, pool *pgxpool.Pool, exec func(pgx.Tx) error) error {
	return dbtx.Write(ctx, pool, exec)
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

func Users(ctx context.Context, tx pgx.Tx, search, role, sort string, page int64) (model.UserPage, error) {
	const filter = `($1::text = '' OR strpos(lower(login), lower($1)) > 0
		OR strpos(lower(coalesce(display_name, '')), lower($1)) > 0)
		AND ($2::text = '' OR role = $2)`
	results := model.UserPage{Page: model.Page[model.User]{Items: []model.User{}, Number: page, PageSize: model.PageSize}}
	err := tx.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE "+filter+") FROM users", search, role).
		Scan(&results.UsersTotal, &results.Total)
	offset := (page - 1) * model.PageSize
	if err != nil || offset >= results.Total {
		return results, err
	}
	order := map[string]string{
		"registered_desc":   "registered_at DESC",
		"used_asc":          "coalesce(usage.used_bytes, 0) ASC",
		"used_desc":         "coalesce(usage.used_bytes, 0) DESC",
		"display_name_asc":  "display_name COLLATE " + russianCollation + " ASC NULLS LAST",
		"display_name_desc": "display_name COLLATE " + russianCollation + " DESC NULLS LAST",
		"login_asc":         "login COLLATE " + russianCollation + " ASC",
		"login_desc":        "login COLLATE " + russianCollation + " DESC",
	}[sort]
	rows, err := tx.Query(ctx, "SELECT "+profileColumns+", coalesce(usage.used_bytes, 0)::text "+
		"FROM users LEFT JOIN ("+storage.UsedBytesByUserSQL+") usage ON user_id = usage.creator_id "+
		"WHERE "+filter+" ORDER BY "+order+", user_id LIMIT $3 OFFSET $4",
		search, role, model.PageSize, offset)
	if err != nil {
		return results, err
	}
	results.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.User, error) {
		var user model.User
		err := row.Scan(&user.UserID, &user.Login, &user.DisplayName, &user.Role, &user.RegisteredAt, &user.UsedBytes)
		user.RegisteredAt = user.RegisteredAt.UTC()
		return user, err
	})
	return results, err
}

func CountAdmins(ctx context.Context, tx pgx.Tx) (int64, error) {
	var count int64
	err := tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin'").Scan(&count)
	return count, err
}

func SetRole(ctx context.Context, tx pgx.Tx, id, role string) (model.Profile, error) {
	return scanProfile(tx.QueryRow(ctx, "UPDATE users SET role = $2 WHERE user_id = $1 RETURNING "+profileColumns, id, role))
}

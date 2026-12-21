package settings

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func Load(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (Settings, error) {
	rows, err := db.Query(ctx, "SELECT key, value FROM settings")
	if err != nil {
		return Settings{}, err
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
	if err != nil {
		return Settings{}, err
	}
	return Parse(entries)
}

package trash

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/internal/actionlog"
)

type Purged struct {
	Files, Folders int
}

type namedRow struct {
	ID, Name string
}

// Purge удаляет записи владельца. При заданном сроке журналирует истёкшие строки.
func Purge(ctx context.Context, tx pgx.Tx, owner string, through *time.Time) (Purged, error) {
	remove := func(table, sql, event string) (int, error) {
		rows, err := tx.Query(ctx, sql, owner, through)
		if err != nil {
			return 0, err
		}
		removed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[namedRow])
		if err != nil {
			return 0, err
		}
		if through != nil {
			for _, row := range removed {
				err := actionlog.Append(ctx, tx, actionlog.Event{ActorType: "system", Type: event, Details: map[string]any{
					"result": "success", "owner_id": owner, table + "_id": row.ID, table + "_name": row.Name,
				}})
				if err != nil {
					return 0, err
				}
			}
		}
		return len(removed), nil
	}

	var result Purged
	var err error
	result.Files, err = remove("file", `DELETE FROM files WHERE creator_id = $1 AND is_deleted
		AND ($2::timestamptz IS NULL OR deleted_at <= $2) RETURNING file_id::text, name`, "trash_file_purged")
	if err != nil {
		return Purged{}, err
	}
	for {
		count, err := remove("folder", `DELETE FROM folders f WHERE f.owner_id = $1 AND f.is_deleted
			AND ($2::timestamptz IS NULL OR f.deleted_at <= $2)
			AND NOT EXISTS (SELECT 1 FROM folders child WHERE child.parent_id = f.folder_id)
			AND NOT EXISTS (SELECT 1 FROM files child WHERE child.folder_id = f.folder_id)
			RETURNING f.folder_id::text, f.name`, "trash_folder_purged")
		if err != nil {
			return Purged{}, err
		}
		if count == 0 {
			return result, nil
		}
		result.Folders += count
	}
}

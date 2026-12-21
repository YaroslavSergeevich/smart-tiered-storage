package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
)

const deletedItems = `
	SELECT 'folder' AS kind, folder_id AS id, parent_id, name, deleted_at
	FROM folders WHERE owner_id = $1 AND is_deleted
	UNION ALL
	SELECT 'file', file_id, folder_id, name, deleted_at
	FROM files WHERE creator_id = $1 AND is_deleted`

func TrashContents(ctx context.Context, tx pgx.Tx, owner string, page int64) (model.Page[model.TrashItem], error) {
	result := model.Page[model.TrashItem]{Items: []model.TrashItem{}, Number: page, PageSize: model.PageSize}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM ("+deletedItems+") items", owner).Scan(&result.Total); err != nil {
		return result, err
	}
	rows, err := tx.Query(ctx, `WITH RECURSIVE items AS (`+deletedItems+`
		ORDER BY deleted_at DESC, kind, id LIMIT $2 OFFSET $3
	), paths AS (
		SELECT kind, id, parent_id, '/'::text AS path, 0 AS depth FROM items
		UNION ALL
		SELECT p.kind, p.id, f.parent_id, '/' || f.name || p.path, p.depth + 1
		FROM paths p JOIN folders f ON f.folder_id = p.parent_id AND f.owner_id = $1
	) CYCLE parent_id SET is_cycle USING visited,
	deepest AS (
		SELECT DISTINCT ON (kind, id) kind, id, path
		FROM paths WHERE NOT is_cycle ORDER BY kind, id, depth DESC
	)
	SELECT i.kind, i.id::text, i.name, trim(trailing '/' from p.path) || '/' || i.name, i.deleted_at
	FROM items i JOIN deepest p USING (kind, id) ORDER BY i.deleted_at DESC, i.kind, i.id`,
		owner, model.PageSize, (page-1)*model.PageSize)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var item model.TrashItem
		if err := rows.Scan(&item.Kind, &item.ID, &item.Name, &item.Path, &item.DeletedAt); err != nil {
			return result, err
		}
		item.DeletedAt = item.DeletedAt.UTC()
		result.Items = append(result.Items, item)
	}
	return result, rows.Err()
}

func TrashFiles(ctx context.Context, tx pgx.Tx, owner string, parent *string, ids []string, batch bool) ([]model.File, error) {
	rows, err := tx.Query(ctx, `WITH selected AS (
		SELECT file_id FROM files WHERE creator_id = $1 AND NOT is_deleted
			AND file_id = ANY($2::text[]::uuid[])
			AND (NOT $3::boolean OR folder_id IS NOT DISTINCT FROM $4::uuid)
	)
	UPDATE files SET is_deleted = true, deleted_at = now()
	WHERE file_id IN (SELECT file_id FROM selected)
		AND (SELECT count(*) FROM selected) = cardinality($2::text[])
	RETURNING file_id::text, name`, owner, ids, batch, parent)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.File, error) {
		var file model.File
		err := row.Scan(&file.ID, &file.Name)
		return file, err
	})
}

func TrashTree(ctx context.Context, tx pgx.Tx, owner, root string) (folders, files int64, err error) {
	err = tx.QueryRow(ctx, `WITH RECURSIVE tree AS (
		SELECT folder_id FROM folders WHERE folder_id = $2 AND owner_id = $1 AND NOT is_deleted
		UNION ALL
		SELECT f.folder_id FROM folders f JOIN tree t ON t.folder_id = f.parent_id
		WHERE f.owner_id = $1 AND NOT f.is_deleted
	), marked_files AS (
		UPDATE files SET is_deleted = true, deleted_at = now()
		WHERE creator_id = $1 AND NOT is_deleted AND folder_id IN (SELECT folder_id FROM tree) RETURNING 1
	), marked_folders AS (
		UPDATE folders SET is_deleted = true, deleted_at = now()
		WHERE folder_id IN (SELECT folder_id FROM tree) RETURNING 1
	)
	SELECT (SELECT count(*) FROM marked_folders), (SELECT count(*) FROM marked_files)`, owner, root).Scan(&folders, &files)
	return
}

type RestoreItem struct {
	model.ItemName
	Parent *string `json:"parent_id"`
}

func RestoreGroup(ctx context.Context, tx pgx.Tx, owner, kind, id string) ([]RestoreItem, error) {
	rows, err := tx.Query(ctx, `WITH RECURSIVE tree AS (
		SELECT folder_id, parent_id, name, deleted_at, 0 AS depth
		FROM folders WHERE $2 = 'folder' AND folder_id = $3 AND owner_id = $1 AND is_deleted
		UNION ALL
		SELECT f.folder_id, f.parent_id, f.name, f.deleted_at, t.depth + 1
		FROM folders f JOIN tree t ON t.folder_id = f.parent_id
		WHERE f.owner_id = $1 AND f.is_deleted AND f.deleted_at = t.deleted_at
	)
	SELECT kind, id::text, parent_id::text, name FROM (
		SELECT 'folder' AS kind, folder_id AS id, parent_id, name, depth FROM tree
		UNION ALL
		SELECT 'file', f.file_id, f.folder_id, f.name, COALESCE(t.depth + 1, 0)
		FROM files f LEFT JOIN tree t ON f.folder_id = t.folder_id AND f.deleted_at = t.deleted_at
		WHERE f.creator_id = $1 AND f.is_deleted AND (t.folder_id IS NOT NULL OR ($2 = 'file' AND f.file_id = $3))
	) items ORDER BY depth, id`, owner, kind, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (RestoreItem, error) {
		var item RestoreItem
		err := row.Scan(&item.Kind, &item.ID, &item.Parent, &item.Name)
		return item, err
	})
}

const restoreInput = `WITH proposed AS (
	SELECT * FROM jsonb_to_recordset($2::jsonb) AS x(kind text, id uuid, parent_id uuid, name varchar)
) `

func ConflictingItems(ctx context.Context, tx pgx.Tx, owner string, items []RestoreItem) ([]model.ItemName, error) {
	rows, err := tx.Query(ctx, restoreInput+`
		SELECT p.kind, p.id::text, p.name FROM proposed p WHERE EXISTS (
			SELECT 1 FROM proposed q WHERE q.kind = p.kind AND q.id <> p.id
				AND q.name = p.name AND q.parent_id IS NOT DISTINCT FROM p.parent_id
		) OR (p.kind = 'folder' AND EXISTS (
			SELECT 1 FROM folders f WHERE f.owner_id = $1 AND NOT f.is_deleted
				AND f.name = p.name AND f.parent_id IS NOT DISTINCT FROM p.parent_id
		)) OR (p.kind = 'file' AND EXISTS (
			SELECT 1 FROM files f WHERE f.creator_id = $1 AND NOT f.is_deleted
				AND f.name = p.name AND f.folder_id IS NOT DISTINCT FROM p.parent_id
		)) ORDER BY p.kind, p.id`, owner, items)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.ItemName, error) {
		var item model.ItemName
		err := row.Scan(&item.Kind, &item.ID, &item.Name)
		return item, err
	})
}

func RestoreTrash(ctx context.Context, tx pgx.Tx, owner string, items []RestoreItem) error {
	_, err := tx.Exec(ctx, restoreInput+`, restored_folders AS (
		UPDATE folders f SET is_deleted = false, deleted_at = NULL, name = p.name, parent_id = p.parent_id
		FROM proposed p WHERE p.kind = 'folder' AND f.folder_id = p.id AND f.owner_id = $1
	)
	UPDATE files f SET is_deleted = false, deleted_at = NULL, name = p.name, folder_id = p.parent_id
	FROM proposed p WHERE p.kind = 'file' AND f.file_id = p.id AND f.creator_id = $1`, owner, items)
	return err
}

func EmptyTrash(ctx context.Context, tx pgx.Tx, owner string) (folders, files int64, err error) {
	removed, err := tx.Exec(ctx, `DELETE FROM files WHERE creator_id = $1 AND is_deleted`, owner)
	if err != nil {
		return 0, 0, err
	}
	files = removed.RowsAffected()
	for {
		removed, err = tx.Exec(ctx, `DELETE FROM folders f WHERE f.owner_id = $1 AND f.is_deleted
			AND NOT EXISTS (SELECT 1 FROM folders child WHERE child.parent_id = f.folder_id)`, owner)
		if err != nil {
			return 0, 0, err
		}
		folders += removed.RowsAffected()
		if removed.RowsAffected() == 0 {
			break
		}
	}
	// Если ветвь не удалось удалить целиком, откатываем и удаление файлов.
	var remaining bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM folders WHERE owner_id = $1 AND is_deleted)`, owner).Scan(&remaining)
	if remaining && err == nil {
		err = pgx.ErrNoRows
	}
	return folders, files, err
}

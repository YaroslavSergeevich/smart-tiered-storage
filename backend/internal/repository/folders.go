package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
)

const russianCollation = `pg_catalog."ru-x-icu"`
const folderColumns = "folder_id::text, parent_id::text, name, created_at"
const activeFolder = "owner_id = $1 AND NOT is_deleted"
const childFolders = " FROM folders WHERE " + activeFolder + " AND parent_id IS NOT DISTINCT FROM $2::uuid"

func Folder(ctx context.Context, tx pgx.Tx, owner, id string) (model.Folder, error) {
	return scanFolder(tx.QueryRow(ctx, "SELECT "+folderColumns+" FROM folders WHERE "+activeFolder+" AND folder_id = $2", owner, id))
}

func Ancestors(ctx context.Context, tx pgx.Tx, owner string, id *string) ([]model.Breadcrumb, error) {
	path := make([]model.Breadcrumb, 0)
	if id == nil {
		return path, nil
	}
	rows, err := tx.Query(ctx, `WITH RECURSIVE ancestors AS (
		SELECT folder_id, parent_id, name, 0 AS depth
		FROM folders WHERE `+activeFolder+` AND folder_id = $2
		UNION ALL
		SELECT f.folder_id, f.parent_id, f.name, a.depth + 1
		FROM folders f JOIN ancestors a ON f.folder_id = a.parent_id
		WHERE f.owner_id = $1 AND NOT f.is_deleted
	) CYCLE folder_id SET is_cycle USING visited
	SELECT folder_id::text, name, parent_id IS NULL FROM ancestors
	WHERE NOT is_cycle ORDER BY depth DESC`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reachesRoot bool
	for rows.Next() {
		var item model.Breadcrumb
		var isRoot bool
		if err := rows.Scan(&item.ID, &item.Name, &isRoot); err != nil {
			return nil, err
		}
		if len(path) == 0 {
			reachesRoot = isRoot
		}
		path = append(path, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !reachesRoot {
		return nil, pgx.ErrNoRows
	}
	return path, nil
}

func ChildFolders(ctx context.Context, tx pgx.Tx, owner string, id *string, page int64) (model.Page[model.Folder], error) {
	result := model.Page[model.Folder]{Items: []model.Folder{}, Number: page, PageSize: model.PageSize}
	if err := tx.QueryRow(ctx, "SELECT count(*)"+childFolders, owner, id).Scan(&result.Total); err != nil {
		return result, err
	}
	offset := (page - 1) * model.PageSize
	if offset >= result.Total {
		return result, nil
	}
	rows, err := tx.Query(ctx, "SELECT "+folderColumns+childFolders+
		" ORDER BY name COLLATE "+russianCollation+", folder_id LIMIT $3 OFFSET $4",
		owner, id, model.PageSize, offset)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanFolder(rows)
		if err != nil {
			return result, err
		}
		result.Items = append(result.Items, item)
	}
	return result, rows.Err()
}

func FolderContents(ctx context.Context, tx pgx.Tx, owner string, id *string, page int64, filter model.FolderFilter) (model.Page[any], error) {
	const catalog = `WITH catalog AS (
		SELECT 0 AS kind, folder_id AS id, name, created_at, NULL::text AS size_bytes,
			NULL::varchar AS file_type, NULL::varchar AS priority, NULL::varchar AS storage` + childFolders + `
		UNION ALL
		SELECT 1, f.file_id, f.name, f.created_at, f.size_bytes::text, f.file_type, f.priority, s.type
		FROM files f JOIN storages s ON s.storage_id = f.storage_id
		WHERE f.creator_id = $1 AND NOT f.is_deleted AND f.folder_id IS NOT DISTINCT FROM $2::uuid
			AND ($3::text IS NULL OR f.file_type = $3)
			AND ($4::text IS NULL OR s.type = $4)
			AND ($5::text IS NULL OR f.priority = $5)
	) `
	args := []any{owner, id, filter.FileType, filter.Storage, filter.Priority}
	result := model.Page[any]{Items: []any{}, Number: page, PageSize: model.PageSize}
	if err := tx.QueryRow(ctx, catalog+"SELECT count(*) FROM catalog", args...).Scan(&result.Total); err != nil {
		return result, err
	}
	offset := (page - 1) * model.PageSize
	if offset >= result.Total {
		return result, nil
	}
	order := "name COLLATE " + russianCollation
	if filter.ByDate {
		order = "created_at DESC"
	}
	rows, err := tx.Query(ctx, catalog+`SELECT kind, id::text, name, created_at, size_bytes, file_type, priority, storage
		FROM catalog ORDER BY kind, `+order+", id LIMIT $6 OFFSET $7", append(args, model.PageSize, offset)...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind int
		var item model.FileItem
		var size, priority, storage *string
		if err := rows.Scan(&kind, &item.ID, &item.Name, &item.CreatedAt, &size, &item.FileType, &priority, &storage); err != nil {
			return result, err
		}
		if kind == 0 {
			result.Items = append(result.Items, model.FolderItem{Kind: "folder", Breadcrumb: model.Breadcrumb{ID: item.ID, Name: item.Name}})
		} else {
			item.Kind, item.SizeBytes, item.Priority, item.Storage = "file", *size, *priority, *storage
			item.CreatedAt = item.CreatedAt.UTC()
			result.Items = append(result.Items, item)
		}
	}
	return result, rows.Err()
}

func CreateFolder(ctx context.Context, tx pgx.Tx, owner string, parent *string, name string) (model.Folder, error) {
	return scanFolder(tx.QueryRow(ctx, `INSERT INTO folders (folder_id, owner_id, parent_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3) RETURNING `+folderColumns, owner, parent, name))
}

func RenameFolder(ctx context.Context, tx pgx.Tx, owner, id, name string) (model.Folder, error) {
	return scanFolder(tx.QueryRow(ctx, `UPDATE folders SET name = $3 WHERE `+activeFolder+
		" AND folder_id = $2 RETURNING "+folderColumns, owner, id, name))
}

func MoveFolder(ctx context.Context, tx pgx.Tx, owner, id string, parent *string) (model.Folder, error) {
	return scanFolder(tx.QueryRow(ctx, `UPDATE folders SET parent_id = $3 WHERE `+activeFolder+
		" AND folder_id = $2 RETURNING "+folderColumns, owner, id, parent))
}

func scanFolder(row pgx.Row) (model.Folder, error) {
	var folder model.Folder
	err := row.Scan(&folder.ID, &folder.ParentID, &folder.Name, &folder.CreatedAt)
	folder.CreatedAt = folder.CreatedAt.UTC()
	return folder, err
}

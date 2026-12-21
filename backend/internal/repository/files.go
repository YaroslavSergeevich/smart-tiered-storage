package repository

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
)

const activeFiles = "f.creator_id = $1 AND NOT f.is_deleted"
const ownedFile = "f.creator_id = $1 AND f.file_id = $2"
const fileItems = "f.file_id::text, f.name, f.size_bytes, f.file_type, f.created_at, f.priority, s.type"
const fileStorage = " FROM files f JOIN storages s USING (storage_id) WHERE "

type FileRecord struct {
	model.File
	FolderID  *string
	ObjectID  string
	StorageID string
	Size      int64
}

func ActiveFile(ctx context.Context, q userQuery, owner, id string) (FileRecord, error) {
	row := q.QueryRow(ctx, "SELECT "+fileItems+`, f.last_used_at, f.folder_id::text, f.object_id::text, f.storage_id::text`+
		fileStorage+ownedFile+" AND NOT f.is_deleted", owner, id)
	var file FileRecord
	err := scanFileItem(row, &file.FileItem, &file.Size, &file.LastUsedAt, &file.FolderID, &file.ObjectID, &file.StorageID)
	if file.LastUsedAt != nil {
		utc := file.LastUsedAt.UTC()
		file.LastUsedAt = &utc
	}
	return file, err
}

func SearchFiles(ctx context.Context, tx pgx.Tx, owner, token string, byDate bool, page int64) (model.Page[model.FileMatch], error) {
	const filter = " AND strpos(lower(f.name), lower($2)) > 0"
	result := model.Page[model.FileMatch]{Items: []model.FileMatch{}, Number: page, PageSize: model.PageSize}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM files f WHERE "+activeFiles+filter, owner, token).Scan(&result.Total); err != nil {
		return result, err
	}
	offset := (page - 1) * model.PageSize
	if offset >= result.Total {
		return result, nil
	}
	order := "f.name COLLATE " + russianCollation
	if byDate {
		order = "f.created_at DESC"
	}
	rows, err := tx.Query(ctx, "SELECT "+fileItems+", f.folder_id::text"+fileStorage+activeFiles+filter+
		" ORDER BY "+order+", f.file_id LIMIT $3 OFFSET $4", owner, token, model.PageSize, offset)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	var folders []*string
	for rows.Next() {
		var match model.FileMatch
		var size int64
		var folder *string
		if err := scanFileItem(rows, &match.FileItem, &size, &folder); err != nil {
			return result, err
		}
		result.Items = append(result.Items, match)
		folders = append(folders, folder)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	for i, folder := range folders {
		path, err := Ancestors(ctx, tx, owner, folder)
		if err != nil {
			return result, err
		}
		names := make([]string, len(path))
		for j, part := range path {
			names[j] = part.Name
		}
		result.Items[i].Path = "/" + strings.Join(names, "/")
	}
	return result, nil
}

func UpdateFileProperties(ctx context.Context, tx pgx.Tx, owner, id, name, priority string) error {
	_, err := tx.Exec(ctx, "UPDATE files f SET name = $3, priority = $4 WHERE "+ownedFile+" AND NOT f.is_deleted",
		owner, id, name, priority)
	return err
}

func MoveFile(ctx context.Context, tx pgx.Tx, owner, id string, folder *string) error {
	_, err := tx.Exec(ctx, "UPDATE files f SET folder_id = $3 WHERE "+ownedFile+" AND NOT f.is_deleted", owner, id, folder)
	return err
}

func MarkFileUsed(ctx context.Context, tx pgx.Tx, owner, id string) (bool, error) {
	tag, err := tx.Exec(ctx, "UPDATE files f SET last_used_at = clock_timestamp() WHERE "+ownedFile, owner, id)
	return tag.RowsAffected() == 1, err
}

func scanFileItem(row pgx.Row, item *model.FileItem, size *int64, extra ...any) error {
	fields := []any{&item.ID, &item.Name, size, &item.FileType, &item.CreatedAt, &item.Priority, &item.Storage}
	err := row.Scan(append(fields, extra...)...)
	item.Kind = "file"
	item.SizeBytes = strconv.FormatInt(*size, 10)
	item.CreatedAt = item.CreatedAt.UTC()
	return err
}

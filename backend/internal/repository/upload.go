package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/internal/settings"
)

type FileObject struct {
	ID, StorageID, Storage, Priority string
	Size                             int64
	Type                             *string
}

func UploadSettings(ctx context.Context, tx pgx.Tx) (settings.Settings, error) {
	rows, err := tx.Query(ctx, "SELECT key, value FROM settings")
	if err != nil {
		return settings.Settings{}, err
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[settings.Entry])
	if err != nil {
		return settings.Settings{}, err
	}
	return settings.Parse(entries)
}

func DuplicateObject(ctx context.Context, tx pgx.Tx, owner, hash string) (FileObject, error) {
	var object FileObject
	err := tx.QueryRow(ctx, `SELECT f.object_id::text, f.storage_id::text, s.type, f.priority, f.size_bytes, f.file_type
		FROM files f JOIN storages s USING (storage_id) WHERE f.creator_id = $1 AND f.hash = $2
		ORDER BY f.created_at, f.file_id LIMIT 1`, owner, hash).
		Scan(&object.ID, &object.StorageID, &object.Storage, &object.Priority, &object.Size, &object.Type)
	return object, err
}

func FileNameTaken(ctx context.Context, tx pgx.Tx, owner string, folder *string, name string) (bool, error) {
	var taken bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM files
		WHERE creator_id = $1 AND folder_id IS NOT DISTINCT FROM $2::uuid AND name = $3 AND NOT is_deleted)`,
		owner, folder, name).Scan(&taken)
	return taken, err
}

func CreateFile(ctx context.Context, tx pgx.Tx, owner string, folder *string, name, hash string, object FileObject) (model.File, error) {
	file := model.File{FileItem: model.FileItem{
		Kind: "file", Name: name, FileType: object.Type, Priority: object.Priority, Storage: object.Storage,
	}}
	err := tx.QueryRow(ctx, `INSERT INTO files
		(file_id, creator_id, folder_id, name, hash, object_id, storage_id, size_bytes, file_type, priority, last_used_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9, NULL)
		RETURNING file_id::text, size_bytes::text, created_at`,
		owner, folder, name, hash, object.ID, object.StorageID, object.Size, object.Type, object.Priority).
		Scan(&file.ID, &file.SizeBytes, &file.CreatedAt)
	file.CreatedAt = file.CreatedAt.UTC()
	return file, err
}

func NotifyMigrationThreshold(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify('migration_requested',
		json_build_object('reason', 'threshold', 'signal_id', $1::text)::text)`, uuid.NewString())
	return err
}

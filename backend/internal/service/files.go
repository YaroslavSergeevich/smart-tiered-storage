package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/storage"
)

var ErrFileMissing = errors.New("файл не найден")

type Files struct {
	pool                   *pgxpool.Pool
	buckets                map[string]storage.Bucket
	dbTimeout, statTimeout time.Duration
}

func NewFiles(pool *pgxpool.Pool, buckets map[string]storage.Bucket, dbTimeout, statTimeout time.Duration) *Files {
	return &Files{pool: pool, buckets: buckets, dbTimeout: dbTimeout, statTimeout: statTimeout}
}

func (s *Files) Search(ctx context.Context, owner, token string, byDate bool, page int64) (model.Page[model.FileMatch], error) {
	token = strings.TrimSpace(token)
	if !validText(token) || strings.ContainsFunc(token, unicode.IsSpace) {
		return model.Page[model.FileMatch]{}, ErrInvalidInput
	}
	var result model.Page[model.FileMatch]
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = repository.SearchFiles(ctx, tx, owner, token, byDate, page)
		return err
	})
	return result, err
}

func (s *Files) Properties(ctx context.Context, owner, id string) (model.File, error) {
	file, err := s.activeFile(ctx, owner, id)
	return file.File, err
}

func (s *Files) Update(ctx context.Context, owner, id string, name, priority *string) (model.File, error) {
	if name == nil && priority == nil {
		return model.File{}, ErrInvalidInput
	}
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if !validFolderName(trimmed) {
			return model.File{}, ErrInvalidInput
		}
		name = &trimmed
	}
	if priority != nil && *priority != "low" && *priority != "medium" && *priority != "high" {
		return model.File{}, ErrInvalidInput
	}
	var result model.File
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		record, err := repository.ActiveFile(ctx, tx, owner, id)
		if err != nil {
			return fileError(err)
		}
		before := record.File
		result = before
		if name != nil {
			result.Name = *name
		}
		if priority != nil {
			result.Priority = *priority
		}
		if result.Name == before.Name && result.Priority == before.Priority {
			return nil
		}
		if err := repository.UpdateFileProperties(ctx, tx, owner, id, result.Name, result.Priority); err != nil {
			return fileError(err)
		}
		if result.Name != before.Name {
			if err := recordFile(ctx, tx, owner, result, "file_renamed", map[string]any{
				"old": map[string]string{"name": before.Name}, "new": map[string]string{"name": result.Name},
			}); err != nil {
				return err
			}
		}
		if result.Priority != before.Priority {
			return recordFile(ctx, tx, owner, result, "file_priority_changed", map[string]any{
				"old": map[string]string{"priority": before.Priority}, "new": map[string]string{"priority": result.Priority},
			})
		}
		return nil
	})
	return result, err
}

func (s *Files) Move(ctx context.Context, owner, id string, folder *string) (model.File, error) {
	var result model.File
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		record, err := repository.ActiveFile(ctx, tx, owner, id)
		if err != nil {
			return fileError(err)
		}
		result = record.File
		if _, err := repository.Ancestors(ctx, tx, owner, folder); err != nil {
			return folderError(err)
		}
		if record.FolderID == nil && folder == nil ||
			record.FolderID != nil && folder != nil && *record.FolderID == *folder {
			return nil
		}
		if err := repository.MoveFile(ctx, tx, owner, id, folder); err != nil {
			return fileError(err)
		}
		return recordFile(ctx, tx, owner, result, "file_moved", map[string]any{
			"old": map[string]any{"folder_id": record.FolderID}, "new": map[string]any{"folder_id": folder},
		})
	})
	return result, err
}

func (s *Files) OpenDownload(ctx context.Context, owner, id string) (repository.FileRecord, io.ReadCloser, error) {
	file, err := s.activeFile(ctx, owner, id)
	if err != nil {
		return file, nil, err
	}
	for {
		body, openErr := s.buckets[file.Storage].Open(ctx, s.statTimeout, file.ObjectID, file.Size)
		current, err := s.activeFile(ctx, owner, id)
		if err == nil && current.ObjectID == file.ObjectID && current.StorageID == file.StorageID && current.Size == file.Size {
			return current, body, openErr
		}
		if body != nil {
			body.Close()
		}
		if err != nil {
			return file, nil, err
		}
		file = current
	}
}

func (s *Files) MarkUsed(ctx context.Context, owner string, file model.File) error {
	ctx, cancel := context.WithTimeout(ctx, s.dbTimeout)
	defer cancel()
	return repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		updated, err := repository.MarkFileUsed(ctx, tx, owner, file.ID)
		if err != nil || !updated {
			return err
		}
		return recordFile(ctx, tx, owner, file, "file_used", map[string]any{"storage": file.Storage})
	})
}

func (s *Files) activeFile(ctx context.Context, owner, id string) (repository.FileRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, s.dbTimeout)
	defer cancel()
	file, err := repository.ActiveFile(ctx, s.pool, owner, id)
	return file, fileError(err)
}

func fileError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrFileMissing
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_files_active_name" {
		return ErrFileNameConflict
	}
	return err
}

func recordFile(ctx context.Context, tx pgx.Tx, owner string, file model.File, event string, details map[string]any) error {
	details["result"] = "success"
	details["file_id"] = file.ID
	details["file_name"] = file.Name
	return actionlog.Append(ctx, tx, actionlog.Event{ActorType: "user", UserID: &owner, FileID: &file.ID, Type: event, Details: details})
}

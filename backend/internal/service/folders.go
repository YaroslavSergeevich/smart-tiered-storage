package service

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
)

var (
	ErrFolderMissing = errors.New("папка не найдена")
	ErrNameConflict  = errors.New("папка с таким именем уже существует")
	ErrInvalidMove   = errors.New("нельзя переместить папку в себя или своего потомка")
)

type Folders struct {
	pool *pgxpool.Pool
}

func NewFolders(pool *pgxpool.Pool) *Folders {
	return &Folders{pool: pool}
}

func (s *Folders) Children(ctx context.Context, owner string, parent *string, page int64) (model.Page[model.Folder], error) {
	var result model.Page[model.Folder]
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := repository.Ancestors(ctx, tx, owner, parent); err != nil {
			return err
		}
		var err error
		result, err = repository.ChildFolders(ctx, tx, owner, parent, page)
		return err
	})
	return result, folderError(err)
}

func (s *Folders) Contents(ctx context.Context, owner string, id *string, page int64, filter model.FolderFilter) (model.FolderContents, error) {
	var result model.FolderContents
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result.Breadcrumbs, err = repository.Ancestors(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		result.Page, err = repository.FolderContents(ctx, tx, owner, id, page, filter)
		return err
	})
	return result, folderError(err)
}

func (s *Folders) Create(ctx context.Context, owner string, parent *string, name string) (model.Folder, error) {
	name = strings.TrimSpace(name)
	if !validFolderName(name) {
		return model.Folder{}, ErrInvalidInput
	}
	var folder model.Folder
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := repository.Ancestors(ctx, tx, owner, parent); err != nil {
			return err
		}
		var err error
		folder, err = repository.CreateFolder(ctx, tx, owner, parent, name)
		if err != nil {
			return err
		}
		return recordFolder(ctx, tx, owner, folder, "folder_created", map[string]any{"parent_id": folder.ParentID})
	})
	return folder, folderError(err)
}

func (s *Folders) Rename(ctx context.Context, owner, id, name string) (model.Folder, error) {
	name = strings.TrimSpace(name)
	if !validFolderName(name) {
		return model.Folder{}, ErrInvalidInput
	}
	var folder model.Folder
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := repository.Folder(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		folder = before
		if before.Name == name {
			return nil
		}
		folder, err = repository.RenameFolder(ctx, tx, owner, id, name)
		if err != nil {
			return err
		}
		return recordFolder(ctx, tx, owner, folder, "folder_renamed", map[string]any{
			"old": map[string]string{"name": before.Name}, "new": map[string]string{"name": folder.Name},
		})
	})
	return folder, folderError(err)
}

func (s *Folders) Move(ctx context.Context, owner, id string, parent *string) (model.Folder, error) {
	var folder model.Folder
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := repository.Folder(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		path, err := repository.Ancestors(ctx, tx, owner, parent)
		if err != nil {
			return err
		}
		for _, ancestor := range path {
			if ancestor.ID == id {
				return ErrInvalidMove
			}
		}
		folder = before
		if before.ParentID == nil && parent == nil ||
			before.ParentID != nil && parent != nil && *before.ParentID == *parent {
			return nil
		}
		folder, err = repository.MoveFolder(ctx, tx, owner, id, parent)
		if err != nil {
			return err
		}
		return recordFolder(ctx, tx, owner, folder, "folder_moved", map[string]any{
			"old": map[string]any{"parent_id": before.ParentID}, "new": map[string]any{"parent_id": folder.ParentID},
		})
	})
	return folder, folderError(err)
}

func validFolderName(name string) bool {
	return utf8.ValidString(name) && validText(name) && utf8.RuneCountInString(name) <= 255 &&
		name != "." && name != ".." && !strings.ContainsAny(name, "/\\")
}

func folderError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrFolderMissing
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_folders_active_name" {
		return ErrNameConflict
	}
	return err
}

func recordFolder(ctx context.Context, tx pgx.Tx, owner string, folder model.Folder, eventType string, details map[string]any) error {
	details["result"] = "success"
	details["folder_id"] = folder.ID
	details["folder_name"] = folder.Name
	return actionlog.Append(ctx, tx, actionlog.Event{ActorType: "user", UserID: &owner, Type: eventType, Details: details})
}

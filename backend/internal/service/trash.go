package service

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
)

var ErrStaleSelection = errors.New("Состав выбранных файлов изменился. Выберите файлы снова")

type RestoreConflicts struct {
	Items []model.RestoreConflict
}

func (e *RestoreConflicts) Error() string {
	return "Устраните совпадения имён для восстановления"
}

type Trash struct {
	pool *pgxpool.Pool
}

func NewTrash(pool *pgxpool.Pool) *Trash { return &Trash{pool: pool} }

func (s *Trash) Contents(ctx context.Context, owner string, page int64) (model.Page[model.TrashItem], error) {
	var result model.Page[model.TrashItem]
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = repository.TrashContents(ctx, tx, owner, page)
		return err
	})
	return result, err
}

func (s *Trash) DeleteFiles(ctx context.Context, owner string, parent *string, ids []string, batch bool) error {
	return repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		if batch && parent != nil {
			if _, err := repository.Folder(ctx, tx, owner, *parent); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrStaleSelection
				}
				return err
			}
		}
		files, err := repository.TrashFiles(ctx, tx, owner, parent, ids, batch)
		if err != nil {
			return err
		}
		if len(files) != len(ids) {
			if batch {
				return ErrStaleSelection
			}
			return ErrFileMissing
		}
		for _, file := range files {
			if err := recordFile(ctx, tx, owner, file, "file_deleted", map[string]any{}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Trash) DeleteFolder(ctx context.Context, owner, id string) error {
	return folderError(repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		folder, err := repository.Folder(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		folders, files, err := repository.TrashTree(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		return recordFolder(ctx, tx, owner, folder, "folder_deleted", map[string]any{
			"folder_count": folders, "file_count": files,
		})
	}))
}

func (s *Trash) Restore(ctx context.Context, owner, kind, id string, renames []model.ItemName) (model.Restored, error) {
	result := model.Restored{ID: id}
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		items, err := repository.RestoreGroup(ctx, tx, owner, kind, id)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			if kind == "folder" {
				return ErrFolderMissing
			}
			return ErrFileMissing
		}

		root := &items[0]
		oldParent, oldName := root.Parent, root.Name
		ancestors, err := repository.Ancestors(ctx, tx, owner, oldParent)
		if errors.Is(err, pgx.ErrNoRows) {
			root.Parent = nil
			result.RestoredToRoot = true
		} else if err != nil {
			return err
		}
		indices := make(map[[2]string]int, len(items))
		for index, item := range items {
			indices[[2]string{item.Kind, item.ID}] = index
		}
		seen := make(map[int]bool, len(renames))
		for _, rename := range renames {
			index, found := indices[[2]string{rename.Kind, rename.ID}]
			name := strings.TrimSpace(rename.Name)
			if !found || seen[index] || !validFolderName(name) {
				return ErrInvalidInput
			}
			seen[index] = true
			items[index].Name = name
		}

		conflicts, err := repository.ConflictingItems(ctx, tx, owner, items)
		if err != nil {
			return err
		}
		if len(conflicts) != 0 {
			path := make([]string, 0, len(ancestors))
			for _, ancestor := range ancestors {
				path = append(path, ancestor.Name)
			}
			destination := strings.Join(path, "/")
			folderPaths := make(map[string]string)
			for _, item := range items {
				if item.Kind == "folder" {
					folderPaths[item.ID] = strings.TrimSuffix(restorePath(item.Parent, folderPaths, destination), "/") + "/" + item.Name
				}
			}
			details := &RestoreConflicts{Items: make([]model.RestoreConflict, 0, len(conflicts))}
			for _, conflict := range conflicts {
				item := items[indices[[2]string{conflict.Kind, conflict.ID}]]
				details.Items = append(details.Items, model.RestoreConflict{
					ItemName: conflict, Path: restorePath(item.Parent, folderPaths, destination),
				})
			}
			return details
		}
		if err := repository.RestoreTrash(ctx, tx, owner, items); err != nil {
			return err
		}
		details := map[string]any{
			"restored_to_root": result.RestoredToRoot,
			"old":              map[string]any{"name": oldName, "parent_id": oldParent},
			"new":              map[string]any{"name": root.Name, "parent_id": root.Parent},
		}
		if kind == "folder" {
			details["affected_rows"] = len(items)
			return recordFolder(ctx, tx, owner, model.Folder{ID: id, Name: root.Name}, "folder_restored", details)
		}
		return recordFile(ctx, tx, owner, model.File{FileItem: model.FileItem{ID: id, Name: root.Name}}, "file_restored", details)
	})
	return result, folderError(fileError(err))
}

func restorePath(parent *string, folders map[string]string, destination string) string {
	if parent != nil && folders[*parent] != "" {
		return folders[*parent]
	}
	return "/" + destination
}

func (s *Trash) Empty(ctx context.Context, owner string) error {
	return repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		folders, files, err := repository.EmptyTrash(ctx, tx, owner)
		if err != nil {
			return err
		}
		return actionlog.Append(ctx, tx, actionlog.Event{ActorType: "user", UserID: &owner, Type: "trash_emptied",
			Details: map[string]any{"result": "success", "folder_count": folders, "file_count": files}})
	})
}

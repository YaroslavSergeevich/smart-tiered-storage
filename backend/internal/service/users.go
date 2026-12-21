package service

import (
	"context"
	"errors"
	"math/big"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/storage"
)

var (
	ErrForbidden      = errors.New("доступ запрещён")
	ErrUserNotFound   = errors.New("пользователь не найден")
	ErrSelfRoleChange = errors.New("нельзя изменить свою роль")
	ErrLastAdmin      = errors.New("нельзя понизить последнего администратора")
)

func (s *Accounts) Statistics(ctx context.Context, owner string) (model.Statistics, error) {
	usage, err := storage.ReadUserUsage(ctx, s.pool, owner)
	if err != nil {
		return model.Statistics{}, err
	}
	return model.Statistics{
		FileCount: usage.FileCount, TotalBytes: usage.TotalBytes.String(), UsedBytes: usage.UsedBytes.String(),
		ByStorage: byteStrings(usage.ByStorage), ByPriority: byteStrings(usage.ByPriority),
	}, nil
}

func byteStrings(values map[string]*big.Int) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value.String()
	}
	return result
}

func (s *Accounts) Users(ctx context.Context, search, role, sort string, page int64) (model.UserPage, error) {
	var result model.UserPage
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = repository.Users(ctx, tx, search, role, sort, page)
		return err
	})
	return result, err
}

func (s *Accounts) ChangeRole(ctx context.Context, actorID, id, role string) (model.User, error) {
	if role != "user" && role != "admin" {
		return model.User{}, ErrInvalidInput
	}
	var result model.User
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		if actorID == id {
			return ErrSelfRoleChange
		}
		target, err := repository.Profile(ctx, tx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		result.Profile = target
		if target.Role != role {
			if target.Role == "admin" {
				count, err := repository.CountAdmins(ctx, tx)
				if err != nil {
					return err
				}
				if count <= 1 {
					return ErrLastAdmin
				}
			}
			result.Profile, err = repository.SetRole(ctx, tx, id, role)
			if err != nil {
				return err
			}
			if err := actionlog.Append(ctx, tx, actionlog.Event{
				ActorType: "user", UserID: &actorID, Type: "user_role_changed", Details: map[string]any{
					"result": "success", "target_user_id": id, "target_login": target.Login,
					"target_display_name": target.DisplayName,
					"old":                 map[string]string{"role": target.Role}, "new": map[string]string{"role": role},
				},
			}); err != nil {
				return err
			}
		}
		usage, err := storage.ReadUserUsage(ctx, tx, id)
		if err != nil {
			return err
		}
		result.UsedBytes = usage.UsedBytes.String()
		return nil
	})
	return result, err
}

func requireAdmin(ctx context.Context, tx pgx.Tx, actorID string) error {
	actor, err := findProfile(ctx, tx, actorID)
	if err != nil {
		return err
	}
	if actor.Role != "admin" {
		return ErrForbidden
	}
	return nil
}

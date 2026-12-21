package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
)

func (s *Accounts) RequestMigration(ctx context.Context, actorID string) (string, error) {
	id := uuid.NewString()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Блокировка роли сериализует команду с понижением администратора, пока объект удерживает A5.
		var role string
		err := tx.QueryRow(ctx, "SELECT role FROM users WHERE user_id = $1 FOR SHARE", actorID).Scan(&role)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserMissing
		}
		if err != nil {
			return err
		}
		if role != "admin" {
			return ErrForbidden
		}
		if err := actionlog.Append(ctx, tx, actionlog.Event{
			ActorType: "user", UserID: &actorID, Type: "migration_manual_requested",
			Details: map[string]any{"result": "success", "trigger": "manual", "signal_id": id},
		}); err != nil {
			return err
		}
		return repository.NotifyMigration(ctx, tx, "manual", id)
	})
	return id, err
}

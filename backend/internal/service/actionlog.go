package service

import (
	"context"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
)

func (s *Accounts) ActionLog(ctx context.Context, filter model.ActionLogFilter) (model.Page[model.ActionLogEntry], error) {
	var result model.Page[model.ActionLogEntry]
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = repository.ActionLog(ctx, tx, filter)
		return err
	})
	return result, err
}

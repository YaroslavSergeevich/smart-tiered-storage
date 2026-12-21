package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/internal/storage"
)

func UpdateDisk(ctx context.Context, tx pgx.Tx, disk storage.DiskUsage) error {
	_, err := tx.Exec(ctx, `UPDATE storages SET name=$2, capacity_bytes=$3, fill_threshold_percent=$4, is_enabled=$5
		WHERE storage_id=$1`, disk.ID, disk.Name, disk.CapacityBytes, disk.FillThresholdPercent, disk.Enabled)
	return err
}

func UpdateSetting(ctx context.Context, tx pgx.Tx, key, value string) error {
	result, err := tx.Exec(ctx, "UPDATE settings SET value=$2 WHERE key=$1", key, value)
	if err == nil && result.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return err
}

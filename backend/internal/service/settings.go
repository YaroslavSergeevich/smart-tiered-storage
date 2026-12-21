package service

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/storage"
)

var (
	ErrDiskMissing      = errors.New("хранилище не найдено")
	ErrDiskNameConflict = errors.New("хранилище с таким именем уже существует")
)

type InvalidSettings struct{ Message string }

func (e *InvalidSettings) Error() string { return e.Message }

func (s *Accounts) Settings(ctx context.Context) (map[string]string, error) {
	entries, err := settings.Read(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string, len(entries))
	for _, entry := range entries {
		result[entry.Key] = entry.Value
	}
	return result, nil
}

func (s *Accounts) UpdateSettings(ctx context.Context, actorID string, values map[string]string) (map[string]string, error) {
	entries := make([]settings.Entry, 0, len(values))
	for key, value := range values {
		entries = append(entries, settings.Entry{Key: key, Value: value})
	}
	if _, err := settings.Parse(entries); err != nil {
		return nil, &InvalidSettings{err.Error()}
	}
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		current, err := settings.Read(ctx, tx)
		if err != nil {
			return err
		}
		if len(current) != len(entries) {
			return errors.New("несогласованный набор настроек в БД")
		}
		sort.Slice(current, func(i, j int) bool { return current[i].Key < current[j].Key })
		for _, entry := range current {
			value, ok := values[entry.Key]
			if !ok {
				return errors.New("несогласованный ключ настройки в БД")
			}
			if value == entry.Value {
				continue
			}
			if err := repository.UpdateSetting(ctx, tx, entry.Key, value); err != nil {
				return err
			}
			if err := actionlog.Append(ctx, tx, actionlog.Event{
				ActorType: "user", UserID: &actorID, Type: "setting_updated",
				Details: map[string]any{"result": "success", "key": entry.Key, "old": entry.Value, "new": value},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return values, err
}

func (s *Files) Storages(ctx context.Context) (model.Page[model.Disk], error) {
	dbCtx, cancel := context.WithTimeout(ctx, s.dbTimeout)
	disks, err := storage.ReadDiskUsage(dbCtx, s.pool)
	cancel()
	if err != nil {
		return model.Page[model.Disk]{}, err
	}
	items := make([]model.Disk, len(disks))
	var probes sync.WaitGroup
	for i, disk := range disks {
		probes.Go(func() { items[i] = s.diskResponse(ctx, disk) })
	}
	probes.Wait()
	return model.Page[model.Disk]{Items: items, Number: 1, PageSize: model.PageSize, Total: int64(len(items))}, nil
}

func (s *Files) UpdateStorage(ctx context.Context, actorID, id string, patch model.DiskPatch) (model.Disk, error) {
	var after storage.DiskUsage
	dbCtx, cancel := context.WithTimeout(ctx, s.dbTimeout)
	err := repository.Write(dbCtx, s.pool, func(tx pgx.Tx) error {
		ctx := dbCtx
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		before, err := readDisk(ctx, tx, id)
		if err != nil {
			return err
		}
		after, err = applyDiskPatch(before, patch)
		if err != nil || diskConfig(before) == diskConfig(after) {
			return err
		}
		if err := repository.UpdateDisk(ctx, tx, after); err != nil {
			var conflict *pgconn.PgError
			if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "storages_name_key" {
				return ErrDiskNameConflict
			}
			return err
		}
		after, err = readDisk(ctx, tx, id)
		if err != nil {
			return err
		}
		if after.Type == "SSD" && after.ThresholdExceeded &&
			(before.CapacityBytes != after.CapacityBytes || before.FillThresholdPercent != after.FillThresholdPercent) {
			if err := repository.NotifyMigrationThreshold(ctx, tx); err != nil {
				return err
			}
		}
		return actionlog.Append(ctx, tx, actionlog.Event{
			ActorType: "user", UserID: &actorID, Type: "storage_updated",
			Details: map[string]any{"result": "success", "storage_id": id, "storage": after.Type,
				"storage_name": after.Name, "old": diskConfig(before), "new": diskConfig(after)},
		})
	})
	cancel()
	if err != nil {
		return model.Disk{}, err
	}
	return s.diskResponse(ctx, after), nil
}

func readDisk(ctx context.Context, tx pgx.Tx, id string) (storage.DiskUsage, error) {
	disks, err := storage.ReadDiskUsage(ctx, tx)
	if err != nil {
		return storage.DiskUsage{}, err
	}
	for _, disk := range disks {
		if disk.ID == id {
			return disk, nil
		}
	}
	return storage.DiskUsage{}, ErrDiskMissing
}

func applyDiskPatch(disk storage.DiskUsage, patch model.DiskPatch) (storage.DiskUsage, error) {
	if patch.Name != nil {
		disk.Name = strings.TrimSpace(*patch.Name)
		if !validText(disk.Name) {
			return disk, &InvalidSettings{"Укажите непустое имя хранилища без управляющих символов"}
		}
	}
	if patch.CapacityBytes != nil {
		raw := *patch.CapacityBytes
		capacity, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || capacity <= 0 || strings.HasPrefix(raw, "+") {
			return disk, &InvalidSettings{"Ёмкость должна быть положительным целым числом байт в диапазоне bigint"}
		}
		if !disk.CanSetCapacity(capacity) {
			return disk, &InvalidSettings{"Ёмкость не может быть меньше занятого объёма"}
		}
		disk.CapacityBytes = capacity
	}
	if patch.FillThresholdPercent != nil {
		value := *patch.FillThresholdPercent
		if value < 1 || value > 100 {
			return disk, &InvalidSettings{"Порог должен быть целым числом от 1 до 100 процентов"}
		}
		disk.FillThresholdPercent = value
	}
	if patch.Enabled != nil {
		disk.Enabled = *patch.Enabled
	}
	return disk, nil
}

func diskConfig(disk storage.DiskUsage) model.DiskConfig {
	return model.DiskConfig{Name: disk.Name, CapacityBytes: strconv.FormatInt(disk.CapacityBytes, 10),
		FillThresholdPercent: disk.FillThresholdPercent, Enabled: disk.Enabled}
}

func (s *Files) diskResponse(ctx context.Context, disk storage.DiskUsage) model.Disk {
	percent, _ := disk.FillPercent().Float64()
	return model.Disk{ID: disk.ID, Type: disk.Type, DiskConfig: diskConfig(disk),
		Available: s.buckets[disk.Type].Available(ctx, s.statTimeout),
		UsedBytes: disk.UsedBytes.String(), FreeBytes: disk.FreeBytes().String(), FillPercent: percent}
}

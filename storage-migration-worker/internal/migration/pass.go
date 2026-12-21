package migration

import (
	"context"
	"errors"
	"io"
	"log"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/storage"
	"smart-tiered-storage/storage-migration-worker/internal/scoring"
)

type Bucket interface {
	Available(context.Context, time.Duration) bool
	Open(context.Context, time.Duration, string, int64) (io.ReadCloser, error)
	Put(context.Context, string, io.Reader, int64, string) error
}

type Worker struct {
	buckets                 map[string]Bucket
	dbTimeout, minioTimeout time.Duration
}

func New(buckets map[string]Bucket, dbTimeout, minioTimeout time.Duration) *Worker {
	return &Worker{buckets: buckets, dbTimeout: dbTimeout, minioTimeout: minioTimeout}
}

// RunPass выполняет один проход на выделенном соединении. Вызывающий удерживает
// session lock A10 и передаёт единое время PostgreSQL для оценки ссылок.
func (w *Worker) RunPass(ctx context.Context, conn *pgx.Conn, trigger string, now time.Time) (err error) {
	switch trigger {
	case "manual", "scheduled", "threshold":
	default:
		return errors.New("недопустимая причина миграции")
	}
	var moved, skipped, failed int
	failureReason := "не удалось записать начало прохода"
	defer func() {
		result := "success"
		if err != nil {
			result = "error"
			if journalErr := w.event(ctx, conn, "migration_failed", map[string]any{
				"trigger": trigger, "result": result, "reason": failureReason,
			}); journalErr != nil {
				log.Print("миграция: не удалось записать сбой прохода")
			}
		} else if failed > 0 {
			result = "error"
		}
		if journalErr := w.event(ctx, conn, "migration_completed", map[string]any{
			"trigger": trigger, "result": result, "moved": moved, "skipped": skipped, "error_count": failed,
		}); journalErr != nil {
			log.Print("миграция: не удалось записать итог прохода")
			err = errors.Join(err, journalErr)
		}
	}()
	if err = w.event(ctx, conn, "migration_started", map[string]any{"trigger": trigger, "result": "success"}); err != nil {
		return err
	}
	failureReason = "не удалось прочитать снимок настроек, хранилищ и ссылок"
	disks, candidates, err := w.snapshot(ctx, conn, now)
	if err != nil {
		return err
	}
	movedIDs := make(map[string]bool)
	run := func(promote bool, source, target storage.DiskUsage) error {
		queue := candidates[source.ID]
		scoring.Order(queue, promote)
		for _, object := range queue {
			if movedIDs[object.ID] {
				continue
			}
			details := map[string]any{
				"trigger": trigger, "object_id": object.ID, "source_storage": source.ID,
				"target_storage": target.ID, "affected_rows": 0,
			}
			stop, reason, moveErr := w.transfer(ctx, conn, promote, source.ID, target.ID, object.ID, details)
			if stop {
				return nil
			}
			switch {
			case moveErr != nil:
				failed++
				details["result"], details["reason"], details["affected_rows"] = "error", reason, 0
				if err := w.event(ctx, conn, "migration_failed", details); err != nil {
					failureReason = reason
					return err
				}
			case reason != "":
				skipped++
				details["result"], details["reason"] = "skipped", reason
				if err := w.event(ctx, conn, "object_migration_skipped", details); err != nil {
					failureReason = "не удалось записать причину пропуска"
					return err
				}
			default:
				moved++
				movedIDs[object.ID] = true
			}
		}
		return nil
	}

	ssd, hdd := disks["SSD"], disks["HDD"]
	if !ssd.ThresholdExceeded && trigger != "threshold" {
		if err := run(true, hdd, ssd); err != nil {
			return err
		}
	}
	failureReason = "не удалось перепроверить заполнение SSD"
	ssd, err = w.currentSSD(ctx, conn)
	if err != nil {
		return err
	}
	if ssd.ThresholdExceeded {
		if err := run(false, ssd, hdd); err != nil {
			return err
		}
		ssd, err = w.currentSSD(ctx, conn)
		if err != nil {
			return err
		}
	}

	reason := ""
	switch {
	case ssd.ThresholdExceeded:
		reason = "не удалось снизить заполнение SSD до порога"
	case moved == 0 && trigger == "threshold":
		reason = "порог SSD не превышен"
	case moved == 0:
		reason = "нет подходящих объектов для переноса"
	}
	if reason != "" {
		skipped++
		failureReason = "не удалось записать причину пропуска"
		return w.event(ctx, conn, "object_migration_skipped", map[string]any{
			"trigger": trigger, "result": "skipped", "reason": reason, "affected_rows": 0,
		})
	}
	return nil
}

func (w *Worker) snapshot(ctx context.Context, conn *pgx.Conn, now time.Time) (disks map[string]storage.DiskUsage, candidates map[string][]scoring.Object, err error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		cfg, err := settings.Load(ctx, tx)
		if err != nil {
			return err
		}
		disks, err = readDisks(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT storage_id::text, object_id::text, size_bytes, priority, last_used_at FROM files`)
		if err != nil {
			return err
		}
		defer rows.Close()
		type pair struct{ disk, id string }
		scores := make(map[pair]scoring.Object)
		for rows.Next() {
			var key pair
			var size int64
			var priority string
			var lastUsed *time.Time
			if err := rows.Scan(&key.disk, &key.id, &size, &priority, &lastUsed); err != nil {
				return err
			}
			score := scoring.Score(now, lastUsed, priority, size, cfg)
			object, exists := scores[key]
			if !exists || score.Cmp(object.Score) > 0 {
				scores[key] = scoring.Object{ID: key.id, Size: size, Score: score}
			}
		}
		candidates = make(map[string][]scoring.Object, len(disks))
		high := big.NewRat(1, 2)
		for key, object := range scores {
			if key.disk == disks["SSD"].ID || object.Score.Cmp(high) >= 0 {
				candidates[key.disk] = append(candidates[key.disk], object)
			}
		}
		return rows.Err()
	})
	return disks, candidates, err
}

func readDisks(ctx context.Context, q storage.UsageQueryer) (map[string]storage.DiskUsage, error) {
	disks, err := storage.ReadDiskUsage(ctx, q)
	if err != nil {
		return nil, err
	}
	result := make(map[string]storage.DiskUsage, 2)
	for _, disk := range disks {
		result[disk.Type] = disk
	}
	if len(disks) != 2 || result["SSD"].ID == "" || result["HDD"].ID == "" {
		return nil, errors.New("не удалось определить два хранилища")
	}
	return result, nil
}

func (w *Worker) currentSSD(ctx context.Context, conn *pgx.Conn) (storage.DiskUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	disks, err := readDisks(ctx, conn)
	return disks["SSD"], err
}

func (w *Worker) event(ctx context.Context, conn *pgx.Conn, name string, details map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	return actionlog.Append(ctx, conn, actionlog.Event{ActorType: "system", Type: name, Details: details})
}

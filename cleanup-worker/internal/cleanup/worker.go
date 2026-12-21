package cleanup

import (
	"context"
	"errors"
	"iter"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/dbtx"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/trash"
)

type Bucket interface {
	Keys(context.Context, time.Duration) iter.Seq2[string, error]
	Delete(context.Context, string) error
}

type queryRow interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Worker struct {
	pool                    *pgxpool.Pool
	buckets                 map[string]Bucket
	dbTimeout, minioTimeout time.Duration
	now                     func(context.Context, queryRow) (time.Time, error)
	wait                    func(context.Context, time.Duration) bool
}

func New(pool *pgxpool.Pool, buckets map[string]Bucket, dbTimeout, minioTimeout time.Duration) *Worker {
	return &Worker{pool: pool, buckets: buckets, dbTimeout: dbTimeout, minioTimeout: minioTimeout,
		now: databaseTime, wait: wait}
}

func (w *Worker) Run(ctx context.Context, started time.Time) {
	for ctx.Err() == nil {
		readCtx, cancel := context.WithTimeout(ctx, w.dbTimeout)
		cfg, err := settings.Load(readCtx, w.pool)
		cancel()
		pause := 5 * time.Second
		if err != nil {
			w.failure(ctx, "settings", "не удалось прочитать настройки", nil)
		} else {
			w.runPass(ctx, cfg, started)
			pause = cfg.CleanupInterval
		}
		if !w.wait(ctx, pause) {
			return
		}
	}
}

func (w *Worker) runPass(ctx context.Context, cfg settings.Settings, started time.Time) {
	if err := w.event(ctx, "cleanup_started", map[string]any{"result": "success", "reason": "scheduled"}); err != nil {
		w.failure(ctx, "start", "не удалось записать начало прохода", nil)
		return
	}
	var purged trash.Purged
	var detected, deleted, logRows, failures int
	fail := func(phase, reason string, details map[string]any) {
		failures++
		w.failure(ctx, phase, reason, details)
	}

	owners, err := w.trashOwners(ctx)
	if err != nil {
		fail("trash", "не удалось получить владельцев корзин", nil)
	}
	for _, owner := range owners {
		if ctx.Err() != nil {
			return
		}
		result, err := w.purgeOwner(ctx, owner, cfg.TrashRetention)
		if err != nil {
			fail("trash", "не удалось удалить истёкшие записи корзины", map[string]any{"owner_id": owner})
			continue
		}
		purged.Files += result.Files
		purged.Folders += result.Folders
	}

	disks, err := w.disks(ctx)
	if err != nil {
		fail("scan", "не удалось определить два хранилища", nil)
	}
	for _, disk := range disks {
		for key, err := range w.buckets[disk.Tier].Keys(ctx, w.minioTimeout) {
			if err != nil {
				fail("scan", "не удалось завершить обход бакета", disk.details())
				break
			}
			if !appKey(key) {
				continue
			}
			p := pair{Disk: disk, Key: key}
			added, err := w.detect(ctx, p)
			if err != nil {
				fail("detect", "не удалось проверить или записать кандидата", p.details())
			} else if added {
				detected++
			}
		}
	}

	if !w.wait(ctx, time.Until(started.Add(time.Minute))) {
		return
	}
	if disks != nil {
		candidates, err := w.candidates(ctx)
		if err != nil {
			fail("delete", "не удалось получить кандидатов", nil)
		}
		for _, p := range candidates {
			if ctx.Err() != nil {
				return
			}
			removed, err := w.processCandidate(ctx, p, cfg.OrphanObjectGrace)
			if err != nil {
				reason := "не удалось подтвердить удаление объекта"
				if errors.Is(err, errDBConnection) {
					reason = "соединение с PostgreSQL потеряно во время удаления"
				}
				fail("delete", reason, p.details())
			} else if removed {
				deleted++
			}
		}
	}
	if cfg.ActionLogRetention > 0 {
		rows, err := w.pruneLog(ctx, cfg.ActionLogRetention)
		if err != nil {
			fail("journal", "не удалось очистить журнал", nil)
		}
		logRows = rows
	}
	result := "success"
	if failures > 0 {
		result = "error"
	}
	if err := w.event(ctx, "cleanup_completed", map[string]any{
		"result": result, "reason": "scheduled", "file_count": purged.Files, "folder_count": purged.Folders,
		"detected": detected, "deleted": deleted, "journal_count": logRows, "error_count": failures,
	}); err != nil && ctx.Err() == nil {
		log.Print("очистка: не удалось записать итог прохода")
	}
}

func (w *Worker) trashOwners(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	rows, err := w.pool.Query(ctx, `SELECT creator_id::text FROM files WHERE is_deleted
		UNION SELECT owner_id::text FROM folders WHERE is_deleted`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (w *Worker) purgeOwner(ctx context.Context, owner string, retention time.Duration) (trash.Purged, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	var result trash.Purged
	err := dbtx.Write(ctx, w.pool, func(tx pgx.Tx) error {
		now, err := w.now(ctx, tx)
		if err != nil {
			return err
		}
		through := now.Add(-retention)
		result, err = trash.Purge(ctx, tx, owner, &through)
		return err
	})
	return result, err
}

func (w *Worker) pruneLog(ctx context.Context, retention time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	now, err := w.now(ctx, w.pool)
	if err != nil {
		return 0, err
	}
	result, err := w.pool.Exec(ctx, "DELETE FROM action_log WHERE occurred_at < $1", now.Add(-retention))
	return int(result.RowsAffected()), err
}

func (w *Worker) event(ctx context.Context, name string, details map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	return actionlog.Append(ctx, w.pool, actionlog.Event{ActorType: "system", Type: name, Details: details})
}

func (w *Worker) failure(ctx context.Context, phase, reason string, details map[string]any) {
	if ctx.Err() != nil {
		return
	}
	if details == nil {
		details = make(map[string]any)
	}
	details["result"], details["phase"], details["reason"] = "error", phase, reason
	if err := w.event(ctx, "cleanup_failed", details); err != nil {
		log.Printf("очистка (%s): %s; не удалось записать сбой", phase, reason)
	}
}

func databaseTime(ctx context.Context, db queryRow) (time.Time, error) {
	var value time.Time
	err := db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&value)
	return value, err
}

func wait(ctx context.Context, duration time.Duration) bool {
	if duration <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

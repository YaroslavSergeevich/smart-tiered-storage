package cleanup

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/dbtx"
	"smart-tiered-storage/internal/storage"
)

const deleteTimeout = 30 * time.Second

var errDBConnection = errors.New("потеряно соединение с PostgreSQL")

type disk struct {
	ID, Tier string
}

func (d disk) details() map[string]any {
	return map[string]any{"storage_id": d.ID, "storage": d.Tier}
}

type pair struct {
	Disk disk
	Key  string
}

func (p pair) details() map[string]any {
	details := p.Disk.details()
	details["object_id"] = p.Key
	return details
}

func appKey(key string) bool {
	id, err := uuid.Parse(key)
	return err == nil && id.String() == key && id.Version() == 4 && id.Variant() == uuid.RFC4122
}

func (w *Worker) disks(ctx context.Context) ([]disk, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	rows, err := w.pool.Query(ctx, "SELECT storage_id::text, type FROM storages ORDER BY type")
	if err != nil {
		return nil, err
	}
	disks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[disk])
	if err != nil {
		return nil, err
	}
	if len(disks) != 2 || disks[0].Tier != "HDD" || disks[1].Tier != "SSD" ||
		w.buckets["HDD"] == nil || w.buckets["SSD"] == nil {
		return nil, errors.New("неоднозначная конфигурация хранилищ")
	}
	return disks, nil
}

func (w *Worker) candidates(ctx context.Context) ([]pair, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	rows, err := w.pool.Query(ctx, `SELECT o.storage_id::text, s.type, o.object_id::text
		FROM orphan_objects o JOIN storages s USING (storage_id) ORDER BY o.storage_id, o.object_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pair, error) {
		var p pair
		err := row.Scan(&p.Disk.ID, &p.Disk.Tier, &p.Key)
		return p, err
	})
}

const hasReference = `EXISTS (SELECT 1 FROM files WHERE storage_id = $1 AND object_id = $2)`

func (w *Worker) detect(ctx context.Context, p pair) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	var added bool
	err := dbtx.Write(ctx, w.pool, func(tx pgx.Tx) error {
		var linked bool
		if err := tx.QueryRow(ctx, "SELECT "+hasReference, p.Disk.ID, p.Key).Scan(&linked); err != nil {
			return err
		}
		if linked {
			return storage.ForgetCandidate(ctx, tx, p.Disk.ID, p.Key)
		}
		now, err := w.now(ctx, tx)
		if err != nil {
			return err
		}
		inserted, err := tx.Exec(ctx, `INSERT INTO orphan_objects (storage_id, object_id, first_detected_at)
			VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, p.Disk.ID, p.Key, now)
		if err != nil || inserted.RowsAffected() == 0 {
			return err
		}
		added = true
		return objectEvent(ctx, tx, p, "orphan_object_detected")
	})
	return added, err
}

func (w *Worker) processCandidate(ctx context.Context, p pair, grace time.Duration) (bool, error) {
	if !appKey(p.Key) || w.buckets[p.Disk.Tier] == nil {
		return false, errors.New("недопустимая пара хранилища и объекта")
	}
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout+deleteTimeout)
	defer cancel()
	var removed bool
	err := dbtx.Write(ctx, w.pool, func(tx pgx.Tx) error {
		var first time.Time
		var linked bool
		err := tx.QueryRow(ctx, `SELECT first_detected_at, `+hasReference+
			` FROM orphan_objects WHERE storage_id = $1 AND object_id = $2`, p.Disk.ID, p.Key).Scan(&first, &linked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if linked {
			return storage.ForgetCandidate(ctx, tx, p.Disk.ID, p.Key)
		}
		now, err := w.now(ctx, tx)
		if err != nil || now.Sub(first) < grace {
			return err
		}
		if err := w.deleteWithLock(ctx, tx, p); err != nil {
			return err
		}
		if err := storage.ForgetCandidate(ctx, tx, p.Disk.ID, p.Key); err != nil {
			return err
		}
		removed = true
		return objectEvent(ctx, tx, p, "orphan_object_deleted")
	})
	return removed, err
}

func (w *Worker) deleteWithLock(ctx context.Context, tx pgx.Tx, p pair) error {
	ioCtx, cancelIO := context.WithTimeout(ctx, deleteTimeout)
	defer cancelIO()
	finished := make(chan struct{})
	watch := make(chan error, 1)

	// Пока выполняется DELETE, только эта горутина обращается к соединению с блокировкой.
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				watch <- nil
				return
			case <-ticker.C:
				pingCtx, cancel := context.WithTimeout(ctx, min(w.dbTimeout, time.Second))
				err := tx.Conn().Ping(pingCtx)
				cancel()
				if err != nil {
					cancelIO()
					watch <- errDBConnection
					return
				}
			}
		}
	}()
	err := w.buckets[p.Disk.Tier].Delete(ioCtx, p.Key)
	close(finished)
	if watchErr := <-watch; watchErr != nil {
		return watchErr
	}
	if err != nil {
		return err
	}
	return ioCtx.Err()
}

func objectEvent(ctx context.Context, tx pgx.Tx, p pair, name string) error {
	details := p.details()
	details["result"] = "success"
	return actionlog.Append(ctx, tx, actionlog.Event{ActorType: "system", Type: name, Details: details})
}

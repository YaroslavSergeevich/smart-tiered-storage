package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/dbtx"
	"smart-tiered-storage/internal/storage"
)

type reference struct {
	Owner, Name, Hash, ContentType string
	Size                           int64
}

func (w *Worker) transfer(ctx context.Context, conn *pgx.Conn, promote bool, sourceID, targetID, objectID string, details map[string]any) (stop bool, reason string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*w.dbTimeout+w.minioTimeout)
	defer cancel()
	reason = "не удалось проверить условия переноса"
	err = dbtx.Write(ctx, conn, func(tx pgx.Tx) error {
		disks, err := readDisks(ctx, tx)
		if err != nil {
			return err
		}
		ssd, hdd := disks["SSD"], disks["HDD"]
		if promote == ssd.ThresholdExceeded {
			stop = true
			return nil
		}
		source, target := ssd, hdd
		if promote {
			source, target = hdd, ssd
		}
		if source.ID != sourceID || target.ID != targetID {
			return errors.New("изменилась конфигурация хранилищ")
		}
		rows, err := tx.Query(ctx, `SELECT creator_id::text, name, hash, coalesce(file_type, ''), size_bytes
			FROM files WHERE storage_id = $1 AND object_id = $2 ORDER BY created_at, file_id`, sourceID, objectID)
		if err != nil {
			return err
		}
		refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[reference])
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			reason = "исходная пара больше не имеет ссылок"
			return nil
		}
		first := refs[0]
		names := make([]string, 0, len(refs))
		for _, ref := range refs {
			if ref.Owner != first.Owner || ref.Hash != first.Hash || ref.Size != first.Size {
				return errors.New("несогласованные ссылки исходного объекта")
			}
			names = append(names, ref.Name)
		}
		details["owner_id"], details["file_names"] = first.Owner, names
		var linked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM files WHERE storage_id = $1 AND object_id = $2)`,
			targetID, objectID).Scan(&linked); err != nil {
			return err
		}
		if linked {
			reason = "целевая пара уже имеет ссылки"
			return nil
		}
		reserved, err := storage.HasCandidate(ctx, tx, targetID, objectID)
		if err != nil {
			return err
		}
		if reserved {
			reason = "целевой ключ зарезервирован очисткой"
			return nil
		}
		if err := target.CheckWrite(first.Size, true); err != nil {
			reason = err.Error()
			return nil
		}
		if promote && !target.FitsThreshold(first.Size) {
			reason = "запись превысит порог SSD"
			return nil
		}
		from, to := w.buckets[source.Type], w.buckets[target.Type]
		if from == nil || to == nil {
			return errors.New("бакет миграции не настроен")
		}
		reason, err = w.copyWithLock(ctx, conn, from, to, objectID, first)
		if reason != "" || err != nil {
			return err
		}
		reason = "не удалось обновить ссылки или зафиксировать перенос"
		if err := storage.ForgetCandidate(ctx, tx, sourceID, objectID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE files SET storage_id = $1 WHERE storage_id = $2 AND object_id = $3`,
			targetID, sourceID, objectID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != int64(len(refs)) {
			return errors.New("число обновлённых ссылок изменилось")
		}
		details["result"], details["affected_rows"] = "success", tag.RowsAffected()
		return actionlog.Append(ctx, tx, actionlog.Event{ActorType: "system", Type: "object_migrated", Details: details})
	})
	if err == nil && details["result"] == "success" {
		reason = ""
	}
	return stop && err == nil, reason, err
}

func (w *Worker) copyWithLock(ctx context.Context, conn *pgx.Conn, from, to Bucket, id string, ref reference) (string, error) {
	ioCtx, cancel := context.WithTimeout(ctx, w.minioTimeout)
	defer cancel()
	finished := make(chan struct{})
	watch := make(chan error, 1)
	// Пока идёт обмен с MinIO, соединение используется только для контроля блокировки.
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				watch <- nil
				return
			case <-ticker.C:
				pingCtx, cancelPing := context.WithTimeout(ctx, min(w.dbTimeout, time.Second))
				err := conn.Ping(pingCtx)
				cancelPing()
				if err != nil {
					cancel()
					closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), w.dbTimeout)
					_ = conn.Close(closeCtx)
					cancelClose()
					watch <- err
					return
				}
			}
		}
	}()
	reason, err := w.copy(ioCtx, from, to, id, ref)
	close(finished)
	if watchErr := <-watch; watchErr != nil {
		return "соединение с PostgreSQL потеряно при копировании", watchErr
	}
	return reason, err
}

func (w *Worker) copy(ctx context.Context, from, to Bucket, id string, ref reference) (string, error) {
	if !from.Available(ctx, w.minioTimeout) || !to.Available(ctx, w.minioTimeout) {
		return "бакет источника или цели недоступен", nil
	}
	source, err := from.Open(ctx, w.minioTimeout, id, ref.Size)
	if err != nil {
		return "не удалось открыть источник", err
	}
	err = to.Put(ctx, id, source, ref.Size, ref.ContentType)
	closeErr := source.Close()
	if err != nil || closeErr != nil {
		return "не удалось скопировать объект", errors.Join(err, closeErr)
	}
	target, err := to.Open(ctx, w.minioTimeout, id, ref.Size)
	if err != nil {
		return "не удалось открыть копию для проверки", err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, target)
	closeErr = target.Close()
	if err != nil || closeErr != nil {
		return "не удалось прочитать копию", errors.Join(err, closeErr)
	}
	if n != ref.Size || hex.EncodeToString(hash.Sum(nil)) != ref.Hash {
		return "размер или SHA-256 копии отличается", errors.New("проверка копии не прошла")
	}
	if err := ctx.Err(); err != nil {
		return "истекло время проверки копии", err
	}
	return "", nil
}

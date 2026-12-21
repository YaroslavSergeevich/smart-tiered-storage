package storage

import (
	"context"
	"iter"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
)

func (b Bucket) Keys(ctx context.Context, timeout time.Duration) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		objects := b.client.ListObjects(ctx, b.name, minio.ListObjectsOptions{Recursive: true})
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				yield("", ErrStorageUnavailable)
				return
			case result, ok := <-objects:
				timer.Stop()
				if !ok {
					return
				}
				if result.Err != nil {
					yield("", ErrStorageUnavailable)
					return
				}
				if !yield(result.Key, nil) {
					return
				}
				timer.Reset(timeout)
			}
		}
	}
}

func (b Bucket) Delete(ctx context.Context, key string) error {
	err := b.client.RemoveObject(ctx, b.name, key, minio.RemoveObjectOptions{})
	if err == nil || minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return nil
	}
	return ErrStorageUnavailable
}

func HasCandidate(ctx context.Context, tx pgx.Tx, storageID, objectID string) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM orphan_objects WHERE storage_id = $1 AND object_id = $2
	)`, storageID, objectID).Scan(&exists)
	return exists, err
}

func ForgetCandidate(ctx context.Context, tx pgx.Tx, storageID, objectID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM orphan_objects WHERE storage_id = $1 AND object_id = $2`, storageID, objectID)
	return err
}

package storage

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

func (b Bucket) StatSize(ctx context.Context, key string) (int64, error) {
	info, err := b.client.StatObject(ctx, b.name, key, minio.StatObjectOptions{})
	if err != nil {
		return 0, ErrStorageUnavailable
	}
	return info.Size, nil
}

func (b Bucket) Open(ctx context.Context, statTimeout time.Duration, key string, size int64) (io.ReadCloser, error) {
	statCtx, cancel := context.WithTimeout(ctx, statTimeout)
	info, err := b.client.StatObject(statCtx, b.name, key, minio.StatObjectOptions{})
	cancel()
	if err != nil || info.Size != size {
		return nil, ErrStorageUnavailable
	}
	var opts minio.GetObjectOptions
	if err := opts.SetMatchETag(info.ETag); err != nil {
		return nil, ErrStorageUnavailable
	}
	body, opened, _, err := (minio.Core{Client: b.client}).GetObject(ctx, b.name, key, opts)
	if err != nil {
		return nil, ErrStorageUnavailable
	}
	if opened.Size != size {
		body.Close()
		return nil, ErrStorageUnavailable
	}
	return body, nil
}

func (b Bucket) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	info, err := b.client.PutObject(ctx, b.name, key, body, size, minio.PutObjectOptions{ContentType: contentType})
	if err != nil || info.Size != size {
		return ErrStorageUnavailable
	}
	return nil
}

type Bucket struct {
	client *minio.Client
	name   string
}

func NewBucket(endpoint, accessKey, secretKey, name string) (Bucket, error) {
	return newBucket(endpoint, accessKey, secretKey, name, 0)
}

func NewCleanupBucket(endpoint, accessKey, secretKey, name string) (Bucket, error) {
	// Не повторяем DELETE с неизвестным исходом в том же проходе.
	return newBucket(endpoint, accessKey, secretKey, name, 1)
}

func newBucket(endpoint, accessKey, secretKey, name string, attempts int) (Bucket, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure:       false,
		BucketLookup: minio.BucketLookupPath,
		MaxRetries:   attempts,
	})
	if err != nil {
		return Bucket{}, errors.New("не удалось настроить клиент MinIO")
	}
	return Bucket{client: client, name: name}, nil
}

func (b Bucket) Ensure(ctx context.Context) error {
	exists, err := b.client.BucketExists(ctx, b.name)
	if err != nil {
		return errors.New("не удалось проверить наличие бакета")
	}
	if !exists {
		if err := b.client.MakeBucket(ctx, b.name, minio.MakeBucketOptions{}); err != nil {
			return errors.New("не удалось создать приватный бакет")
		}
	}
	policy, err := b.client.GetBucketPolicy(ctx, b.name)
	if err != nil {
		return errors.New("не удалось проверить политику бакета")
	}
	if policy != "" {
		return errors.New("для бакета задана политика доступа")
	}
	return nil
}

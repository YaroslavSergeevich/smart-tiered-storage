package main

import (
	"context"
	"errors"
	"log"
	"math"
	"os"
	"os/signal"
	"syscall"

	"smart-tiered-storage/internal/storage"
	"smart-tiered-storage/internal/workerenv"
	"smart-tiered-storage/storage-migration-worker/internal/migration"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && ctx.Err() == nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := workerenv.Load(storage.NewBucket)
	if err != nil {
		return err
	}
	if cfg.DBTimeout > (math.MaxInt64-cfg.MinioTimeout)/2 {
		return errors.New("некорректная сумма таймаутов DB_CONNECT_TIMEOUT и MINIO_CONNECT_TIMEOUT")
	}
	pool, err := cfg.Connect(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	buckets := make(map[string]migration.Bucket, len(cfg.Buckets))
	for tier, bucket := range cfg.Buckets {
		buckets[tier] = bucket
	}
	migration.New(buckets, cfg.DBTimeout, cfg.MinioTimeout).Run(ctx, pool)
	return nil
}

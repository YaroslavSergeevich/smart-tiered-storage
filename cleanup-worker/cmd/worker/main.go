package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"smart-tiered-storage/cleanup-worker/internal/cleanup"
	"smart-tiered-storage/internal/storage"
	"smart-tiered-storage/internal/workerenv"
)

func main() {
	started := time.Now()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, started); err != nil && ctx.Err() == nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, started time.Time) error {
	cfg, err := workerenv.Load(storage.NewCleanupBucket)
	if err != nil {
		return err
	}
	pool, err := cfg.Connect(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	buckets := make(map[string]cleanup.Bucket, len(cfg.Buckets))
	for tier, bucket := range cfg.Buckets {
		buckets[tier] = bucket
	}
	cleanup.New(pool, buckets, cfg.DBTimeout, cfg.MinioTimeout).Run(ctx, started)
	return nil
}

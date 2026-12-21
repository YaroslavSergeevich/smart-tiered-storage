package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7/pkg/s3utils"

	"smart-tiered-storage/cleanup-worker/internal/cleanup"
	"smart-tiered-storage/internal/storage"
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
	names := []string{
		"POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD", "DB_HOST", "DB_PORT", "DB_CONNECT_TIMEOUT", "MINIO_CONNECT_TIMEOUT",
		"SSD_ENDPOINT", "SSD_ACCESS_KEY", "SSD_SECRET_KEY", "SSD_BUCKET", "HDD_ENDPOINT", "HDD_ACCESS_KEY", "HDD_SECRET_KEY", "HDD_BUCKET",
	}
	env := make(map[string]string, len(names))
	for _, name := range names {
		env[name] = os.Getenv(name)
		if strings.TrimSpace(env[name]) == "" {
			return invalid(name)
		}
	}
	dbTimeout, err := time.ParseDuration(env["DB_CONNECT_TIMEOUT"])
	if err != nil || dbTimeout <= 0 || dbTimeout > math.MaxInt64-30*time.Second {
		return invalid("DB_CONNECT_TIMEOUT")
	}
	minioTimeout, err := time.ParseDuration(env["MINIO_CONNECT_TIMEOUT"])
	if err != nil || minioTimeout <= 0 {
		return invalid("MINIO_CONNECT_TIMEOUT")
	}
	if !validPort(env["DB_PORT"]) {
		return invalid("DB_PORT")
	}
	if !validHost(env["DB_HOST"]) {
		return invalid("DB_HOST")
	}
	if strings.EqualFold(env["SSD_ENDPOINT"], env["HDD_ENDPOINT"]) {
		return invalid("HDD_ENDPOINT")
	}
	buckets := make(map[string]cleanup.Bucket, 2)
	for _, tier := range []string{"SSD", "HDD"} {
		endpoint, name := env[tier+"_ENDPOINT"], env[tier+"_BUCKET"]
		host, port, err := net.SplitHostPort(endpoint)
		if err != nil || !validHost(host) || !validPort(port) {
			return invalid(tier + "_ENDPOINT")
		}
		if s3utils.CheckValidBucketNameStrict(name) != nil {
			return invalid(tier + "_BUCKET")
		}
		bucket, err := storage.NewCleanupBucket(endpoint, env[tier+"_ACCESS_KEY"], env[tier+"_SECRET_KEY"], name)
		if err != nil {
			return invalid(tier + "_ENDPOINT")
		}
		buckets[tier] = bucket
	}
	address := url.URL{
		Scheme: "postgres", Host: net.JoinHostPort(env["DB_HOST"], env["DB_PORT"]),
		User: url.UserPassword(env["POSTGRES_USER"], env["POSTGRES_PASSWORD"]),
		Path: "/" + env["POSTGRES_DB"], RawPath: "/" + url.PathEscape(env["POSTGRES_DB"]), RawQuery: "sslmode=disable",
	}
	dbCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	pool, err := pgxpool.New(dbCtx, address.String())
	if err != nil {
		return errors.New("не удалось настроить PostgreSQL для очистки")
	}
	defer pool.Close()
	err = pool.Ping(dbCtx)
	cancel()
	if err != nil {
		return errors.New("не удалось подключиться к PostgreSQL для очистки")
	}
	cleanup.New(pool, buckets, dbTimeout, minioTimeout).Run(ctx, started)
	return nil
}

func invalid(name string) error {
	return fmt.Errorf("отсутствует или некорректен параметр %s", name)
}

func validPort(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
}

func validHost(host string) bool {
	return host != "" && (net.ParseIP(host) != nil ||
		!strings.ContainsAny(host, ":/\\@?#%[] ") && strings.TrimSpace(host) == host)
}

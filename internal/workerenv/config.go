package workerenv

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7/pkg/s3utils"

	"smart-tiered-storage/internal/storage"
)

type Config struct {
	Buckets                 map[string]storage.Bucket
	DBTimeout, MinioTimeout time.Duration
	address                 string
}

func Load(newBucket func(string, string, string, string) (storage.Bucket, error)) (Config, error) {
	names := []string{
		"POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD", "DB_HOST", "DB_PORT", "DB_CONNECT_TIMEOUT", "MINIO_CONNECT_TIMEOUT",
		"SSD_ENDPOINT", "SSD_ACCESS_KEY", "SSD_SECRET_KEY", "SSD_BUCKET", "HDD_ENDPOINT", "HDD_ACCESS_KEY", "HDD_SECRET_KEY", "HDD_BUCKET",
	}
	env := make(map[string]string, len(names))
	for _, name := range names {
		env[name] = os.Getenv(name)
		if strings.TrimSpace(env[name]) == "" {
			return Config{}, invalid(name)
		}
	}
	dbTimeout, err := time.ParseDuration(env["DB_CONNECT_TIMEOUT"])
	if err != nil || dbTimeout <= 0 || dbTimeout > math.MaxInt64-30*time.Second {
		return Config{}, invalid("DB_CONNECT_TIMEOUT")
	}
	minioTimeout, err := time.ParseDuration(env["MINIO_CONNECT_TIMEOUT"])
	if err != nil || minioTimeout <= 0 {
		return Config{}, invalid("MINIO_CONNECT_TIMEOUT")
	}
	if !validPort(env["DB_PORT"]) {
		return Config{}, invalid("DB_PORT")
	}
	if !validHost(env["DB_HOST"]) {
		return Config{}, invalid("DB_HOST")
	}
	if strings.EqualFold(env["SSD_ENDPOINT"], env["HDD_ENDPOINT"]) {
		return Config{}, invalid("HDD_ENDPOINT")
	}
	buckets := make(map[string]storage.Bucket, 2)
	for _, tier := range []string{"SSD", "HDD"} {
		endpoint, name := env[tier+"_ENDPOINT"], env[tier+"_BUCKET"]
		host, port, err := net.SplitHostPort(endpoint)
		if err != nil || !validHost(host) || !validPort(port) {
			return Config{}, invalid(tier + "_ENDPOINT")
		}
		if s3utils.CheckValidBucketNameStrict(name) != nil {
			return Config{}, invalid(tier + "_BUCKET")
		}
		bucket, err := newBucket(endpoint, env[tier+"_ACCESS_KEY"], env[tier+"_SECRET_KEY"], name)
		if err != nil {
			return Config{}, invalid(tier + "_ENDPOINT")
		}
		buckets[tier] = bucket
	}
	address := url.URL{
		Scheme: "postgres", Host: net.JoinHostPort(env["DB_HOST"], env["DB_PORT"]),
		User: url.UserPassword(env["POSTGRES_USER"], env["POSTGRES_PASSWORD"]),
		Path: "/" + env["POSTGRES_DB"], RawPath: "/" + url.PathEscape(env["POSTGRES_DB"]), RawQuery: "sslmode=disable",
	}
	return Config{Buckets: buckets, DBTimeout: dbTimeout, MinioTimeout: minioTimeout, address: address.String()}, nil
}

func (cfg Config) Connect(ctx context.Context) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.DBTimeout)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.address)
	if err != nil {
		return nil, errors.New("не удалось настроить PostgreSQL для фонового процесса")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("не удалось подключиться к PostgreSQL для фонового процесса")
	}
	return pool, nil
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

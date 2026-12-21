//go:build integration

package storage

import (
	"errors"
	"math"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/database"
)

func TestUsageIntegration(t *testing.T) {
	dsn := os.Getenv("TASK007_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task007_test")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "task007_test" {
		t.Fatal("ожидалась конфигурация отдельной БД task007_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tables int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'").Scan(&tables); err != nil || tables != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	schema, err := database.Scripts.ReadFile("migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	seed, err := database.Scripts.ReadFile("seeds/001_defaults.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(schema), pgx.QueryExecModeSimpleProtocol)
	exec(string(seed), int64(20), int64(100))
	const a = "00000000-0000-4000-8000-000000000071"
	const b = "00000000-0000-4000-8000-000000000072"
	const empty = "00000000-0000-4000-8000-000000000073"
	exec(`INSERT INTO users (user_id, login, password_hash, role)
		VALUES ($1, 'a', 'фикстура', 'user'), ($2, 'b', 'фикстура', 'user'), ($3, 'пусто', 'фикстура', 'user')`, a, b, empty)
	exec(`INSERT INTO files (file_id, creator_id, object_id, name, size_bytes, hash, priority, storage_id, is_deleted, deleted_at)
		SELECT gen_random_uuid(), $1, '00000000-0000-4000-8000-000000000074', f.name, 10, repeat('0',64), f.priority,
			storage_id, f.deleted, CASE WHEN f.deleted THEN now() END
		FROM storages CROSS JOIN (VALUES ('файл X', 'low', false), ('копия X', 'high', true)) f(name, priority, deleted)
		WHERE type = 'HDD'`, a)
	const insertFile = `INSERT INTO files (file_id, creator_id, object_id, name, size_bytes, hash, priority, storage_id)
		SELECT gen_random_uuid(), $1, gen_random_uuid(), $2, $3, repeat('0',64), $4, storage_id FROM storages WHERE type = $5`
	exec(insertFile, a, "файл Y", int64(10), "medium", "SSD")
	exec(`INSERT INTO orphan_objects (storage_id, object_id) SELECT storage_id, gen_random_uuid() FROM storages`)

	checkBytes := func(label string, value *big.Int, want string) {
		t.Helper()
		if value == nil || value.String() != want {
			t.Fatalf("%s: получено %v, ожидалось %s", label, value, want)
		}
	}
	readUser := func(q UsageQueryer, owner string) UserUsage {
		t.Helper()
		result, err := ReadUserUsage(ctx, q, owner)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	readDisks := func(q UsageQueryer) map[string]DiskUsage {
		t.Helper()
		disks, err := ReadDiskUsage(ctx, q)
		if err != nil || len(disks) != 2 {
			t.Fatalf("оба хранилища: %v, ошибка %v", disks, err)
		}
		return map[string]DiskUsage{disks[0].Type: disks[0], disks[1].Type: disks[1]}
	}
	usage := readUser(pool, a)
	if usage.FileCount != 3 {
		t.Fatalf("ожидалось 3 ссылки, получено %d", usage.FileCount)
	}
	checkBytes("по строкам", usage.TotalBytes, "30")
	checkBytes("по объектам", usage.UsedBytes, "20")
	checkBytes("SSD", usage.ByStorage["SSD"], "10")
	checkBytes("HDD", usage.ByStorage["HDD"], "10")
	checkBytes("low", usage.ByPriority["low"], "0")
	checkBytes("medium", usage.ByPriority["medium"], "10")
	checkBytes("high из корзины", usage.ByPriority["high"], "10")
	blank := readUser(pool, empty)
	if blank.FileCount != 0 {
		t.Fatal("у пустого пользователя появились ссылки")
	}
	checkBytes("пустой общий объём", blank.TotalBytes, "0")
	checkBytes("пустая занятость", blank.UsedBytes, "0")
	checkBytes("пустой SSD", blank.ByStorage["SSD"], "0")
	checkBytes("пустой HDD", blank.ByStorage["HDD"], "0")
	for priority, used := range blank.ByPriority {
		checkBytes(priority, used, "0")
	}
	if result, err := ReadUserUsage(ctx, pool, "не UUID"); err == nil || result.UsedBytes != nil {
		t.Fatal("ошибка БД не должна выглядеть как нулевая занятость")
	}

	for _, statement := range []string{
		"UPDATE storages SET fill_threshold_percent=0",
		"UPDATE storages SET fill_threshold_percent=101",
		"UPDATE storages SET capacity_bytes=0",
	} {
		_, err := pool.Exec(ctx, statement)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Fatalf("ограничение A2 не сработало: %v", err)
		}
	}
	exec("UPDATE storages SET fill_threshold_percent=50 WHERE type='SSD'")
	exec("UPDATE storages SET capacity_bytes=1000, fill_threshold_percent=1, is_enabled=false WHERE type='HDD'")
	disks := readDisks(pool)
	ssd, hdd := disks["SSD"], disks["HDD"]
	checkBytes("свободно SSD", ssd.FreeBytes(), "10")
	if ssd.ThresholdExceeded || hdd.ThresholdExceeded || ssd.FillPercent().RatString() != "50" ||
		hdd.FillPercent().RatString() != "1" || hdd.Enabled || !ssd.CanSetCapacity(10) ||
		ssd.CanSetCapacity(9) || ssd.CanSetCapacity(0) {
		t.Fatalf("неверный порог, доля или проверка ёмкости: %+v %+v", ssd, hdd)
	}
	if err := ssd.CheckWrite(10, true); err != nil {
		t.Fatalf("ровно свободное место: %v", err)
	}
	if err := ssd.CheckWrite(11, true); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("превышение на байт: %v", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	txExec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	txExec("SELECT pg_advisory_xact_lock(1)")
	txExec(insertFile, b, "другой объект того же размера", int64(10), "low", "SSD")
	both := readDisks(tx)
	checkBytes("SSD внутри транзакции", both["SSD"].UsedBytes, "20")
	checkBytes("SSD вне транзакции", readDisks(pool)["SSD"].UsedBytes, "10")
	checkBytes("изолированная занятость А", readUser(tx, a).ByStorage["SSD"], "10")
	if !both["SSD"].ThresholdExceeded {
		t.Fatal("порог должен читаться из актуального снимка")
	}

	txExec("UPDATE storages SET capacity_bytes=$1, fill_threshold_percent=100", int64(math.MaxInt64))
	txExec(insertFile, b, "до bigint", int64(math.MaxInt64-20), "high", "SSD")
	full := readDisks(tx)["SSD"]
	if full.ThresholdExceeded || full.FillPercent().RatString() != "100" {
		t.Fatal("равенство порогу 100% на bigint")
	}
	txExec(insertFile, b, "байт выше порога", int64(1), "low", "SSD")
	over := readDisks(tx)["SSD"]
	checkBytes("занято сверх bigint", over.UsedBytes, "9223372036854775808")
	checkBytes("отрицательный остаток", over.FreeBytes(), "-1")
	if !over.ThresholdExceeded || !errors.Is(over.CheckWrite(0, true), ErrNoSpace) ||
		over.FillPercent().Cmp(big.NewRat(100, 1)) <= 0 || over.CanSetCapacity(math.MaxInt64) {
		t.Fatal("превышение порога на байт должно сохранять точность")
	}
	txExec(insertFile, b, "большой HDD", int64(math.MaxInt64), "medium", "HDD")
	checkBytes("агрегат владельца сверх bigint", readUser(tx, b).UsedBytes, "18446744073709551605")
}

func TestBucketAvailabilityIntegration(t *testing.T) {
	ssdEndpoint, hddEndpoint := os.Getenv("TASK007_TEST_SSD_ENDPOINT"), os.Getenv("TASK007_TEST_HDD_ENDPOINT")
	if ssdEndpoint == "" && hddEndpoint == "" {
		t.Skip("требуются два отдельных тестовых экземпляра MinIO")
	}
	if ssdEndpoint == "" || hddEndpoint == "" || ssdEndpoint == hddEndpoint {
		t.Fatal("ожидались два разных тестовых адреса MinIO")
	}
	newBucket := func(endpoint, name string) Bucket {
		t.Helper()
		bucket, err := NewBucket(endpoint, os.Getenv("TASK007_TEST_MINIO_USER"), os.Getenv("TASK007_TEST_MINIO_PASSWORD"), name)
		if err != nil {
			t.Fatal(err)
		}
		return bucket
	}
	ssd, hdd := newBucket(ssdEndpoint, "fixture-task007-ssd"), newBucket(hddEndpoint, "fixture-task007-hdd")
	ctx := t.Context()
	const timeout = 3 * time.Second
	if err := hdd.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if ssd.Available(ctx, timeout) || !hdd.Available(ctx, timeout) {
		t.Fatal("отсутствующий SSD-бакет не должен скрывать доступный HDD")
	}
	if err := ssd.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if !ssd.Available(ctx, timeout) || !hdd.Available(ctx, timeout) {
		t.Fatal("оба созданных тестовых бакета должны быть доступны")
	}
}

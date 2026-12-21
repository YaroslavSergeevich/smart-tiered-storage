//go:build integration

package migration

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/database"
	"smart-tiered-storage/internal/storage"
)

type testBucket struct {
	storage.Bucket
	failPut, corruptRead string
}

type blockingPutBucket struct {
	storage.Bucket
	put func(context.Context) error
}

func (b blockingPutBucket) Put(ctx context.Context, _ string, _ io.Reader, _ int64, _ string) error {
	return b.put(ctx)
}

func (b testBucket) Put(ctx context.Context, key string, body io.Reader, size int64, kind string) error {
	if key == b.failPut {
		return storage.ErrStorageUnavailable
	}
	return b.Bucket.Put(ctx, key, body, size, kind)
}

func (b testBucket) Open(ctx context.Context, timeout time.Duration, key string, size int64) (io.ReadCloser, error) {
	body, err := b.Bucket.Open(ctx, timeout, key, size)
	if err == nil && key == b.corruptRead {
		if err := body.Close(); err != nil {
			return nil, err
		}
		return io.NopCloser(strings.NewReader(strings.Repeat("!", int(size)))), nil
	}
	return body, err
}

func TestMigrationIntegration(t *testing.T) {
	dsn := os.Getenv("TASK016_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется пустая БД task016_test и два тестовых MinIO")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Database != "task016_test" {
		t.Fatal("требуется отдельная БД task016_test")
	}
	ssdEndpoint, hddEndpoint := os.Getenv("TASK016_TEST_SSD_ENDPOINT"), os.Getenv("TASK016_TEST_HDD_ENDPOINT")
	if ssdEndpoint == "" || hddEndpoint == "" || ssdEndpoint == hddEndpoint {
		t.Fatal("требуются два независимых тестовых MinIO")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal("не удалось подключиться к тестовой БД")
	}
	defer conn.Close(context.Background())
	count := func(t *testing.T, query string, args ...any) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	if count(t, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'") != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	for _, path := range []string{"migrations/001_schema.sql", "seeds/001_defaults.sql"} {
		script, err := database.Scripts.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(path, "migrations/") {
			exec(t, string(script), pgx.QueryExecModeSimpleProtocol)
		} else {
			exec(t, string(script), int64(100), int64(100))
		}
	}
	exec(t, "SELECT pg_advisory_lock(2)")
	buckets := make(map[string]storage.Bucket)
	for tier, endpoint := range map[string]string{"SSD": ssdEndpoint, "HDD": hddEndpoint} {
		bucket, err := storage.NewBucket(endpoint, os.Getenv("TASK016_TEST_MINIO_USER"),
			os.Getenv("TASK016_TEST_MINIO_PASSWORD"), "task016-"+strings.ToLower(tier)+"-"+uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		if err := bucket.Ensure(ctx); err != nil {
			t.Fatal(err)
		}
		buckets[tier] = bucket
	}
	w := New(map[string]Bucket{"SSD": buckets["SSD"], "HDD": buckets["HDD"]}, 15*time.Second, 8*time.Second)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	owner := uuid.NewString()
	exec(t, "INSERT INTO users (user_id, login, password_hash, role) VALUES ($1, 'migration-test', 'фикстура', 'user')", owner)
	run := func(t *testing.T, worker *Worker, reason string) {
		t.Helper()
		if err := worker.RunPass(ctx, conn, reason, now); err != nil {
			t.Fatal(err)
		}
	}
	data := func(id string, size int) string {
		return strings.Repeat(id, size/len(id)+1)[:size]
	}
	addRef := func(t *testing.T, tier, id string, size int, priority string, lastUsed *time.Time, deleted bool) {
		t.Helper()
		exec(t, `INSERT INTO files (file_id, creator_id, name, size_bytes, hash, object_id, storage_id, priority, last_used_at, is_deleted, deleted_at)
			SELECT $1, $2, $1::uuid::text, $3, $4, $5, storage_id, $6, $7, $8, CASE WHEN $8 THEN $9::timestamptz END
			FROM storages WHERE type = $10`,
			uuid.NewString(), owner, size, fmt.Sprintf("%x", sha256.Sum256([]byte(data(id, size)))), id, priority, lastUsed, deleted, now, tier)
	}
	put := func(t *testing.T, tier, id string, size int) {
		t.Helper()
		if err := buckets[tier].Put(ctx, id, strings.NewReader(data(id, size)), int64(size), "text/plain"); err != nil {
			t.Fatal(err)
		}
	}
	add := func(t *testing.T, tier string, size int, priority string, lastUsed *time.Time) string {
		t.Helper()
		id := uuid.NewString()
		addRef(t, tier, id, size, priority, lastUsed, false)
		put(t, tier, id, size)
		return id
	}
	assertRefs := func(t *testing.T, tier, id string, want int) {
		t.Helper()
		got := count(t, "SELECT count(*) FROM files JOIN storages USING (storage_id) WHERE object_id = $1 AND type = $2", id, tier)
		if got != want {
			t.Fatalf("%s, объект %s: ссылок %d, ожидалось %d", tier, id, got, want)
		}
	}
	assertCopy := func(t *testing.T, tier, id string, size int) {
		t.Helper()
		body, err := buckets[tier].Open(ctx, time.Second, id, int64(size))
		if err != nil {
			t.Fatal(err)
		}
		defer body.Close()
		got, err := io.ReadAll(body)
		if err != nil || string(got) != data(id, size) {
			t.Fatalf("%s, объект %s: содержимое копии не совпало", tier, id)
		}
	}
	assertEvent := func(t *testing.T, event, id, result string, rows int) {
		t.Helper()
		if n := count(t, `SELECT count(*) FROM action_log WHERE event_type = $1 AND actor_type = 'system'
			AND user_id IS NULL AND file_id IS NULL AND details->>'object_id' = $2 AND details->>'result' = $3
			AND details->>'affected_rows' = $4`, event, id, result, fmt.Sprint(rows)); n != 1 {
			t.Fatalf("ожидалось одно событие %s результата %s для %s, получено %d", event, result, id, n)
		}
	}
	reset := func(t *testing.T) {
		t.Helper()
		exec(t, "DELETE FROM files")
		exec(t, "DELETE FROM action_log")
		exec(t, "DELETE FROM orphan_objects")
		exec(t, "UPDATE storages SET is_enabled = true, fill_threshold_percent = 80")
	}

	t.Run("пустая очередь", func(t *testing.T) {
		run(t, w, "manual")
		if n := count(t, `SELECT count(*) FROM action_log WHERE event_type = 'object_migration_skipped'
			AND details->>'reason' = 'нет подходящих объектов для переноса'`); n != 1 {
			t.Fatal("нет причины пропуска пустой очереди")
		}
	})

	t.Run("порог и все ссылки", func(t *testing.T) {
		add(t, "SSD", 60, "high", &now)
		add(t, "SSD", 20, "medium", &now)
		run(t, w, "threshold")
		if got := count(t, "SELECT count(*) FROM action_log WHERE event_type = 'object_migrated'"); got != 0 {
			t.Fatal("при равенстве порогу миграция запрещена")
		}
		key := add(t, "SSD", 10, "low", nil)
		addRef(t, "SSD", key, 10, "low", nil, false)
		addRef(t, "SSD", key, 10, "low", nil, true)
		exec(t, "UPDATE storages SET is_enabled = false WHERE type = 'SSD'")
		run(t, w, "threshold")
		assertRefs(t, "SSD", key, 0)
		assertRefs(t, "HDD", key, 3)
		assertCopy(t, "HDD", key, 10)
		assertCopy(t, "SSD", key, 10)
		assertEvent(t, "object_migrated", key, "success", 3)
		if got := count(t, `SELECT count(*) FROM action_log WHERE event_type = 'object_migrated'
			AND details->>'owner_id' = $1 AND details->>'trigger' = 'threshold'
			AND details->>'source_storage' IS NOT NULL AND details->>'target_storage' IS NOT NULL
			AND jsonb_array_length(details->'file_names') = 3`, owner); got != 1 {
			t.Fatal("в журнале отсутствует полное описание переноса")
		}
	})

	t.Run("нехватка места и исчерпание очереди", func(t *testing.T) {
		reset(t)
		large := add(t, "SSD", 60, "low", nil)
		medium := add(t, "SSD", 20, "medium", nil)
		small := add(t, "SSD", 10, "high", &now)
		add(t, "HDD", 90, "low", nil)
		run(t, w, "scheduled")
		assertEvent(t, "object_migration_skipped", large, "skipped", 0)
		assertEvent(t, "object_migration_skipped", medium, "skipped", 0)
		assertRefs(t, "SSD", large, 1)
		assertRefs(t, "SSD", medium, 1)
		assertRefs(t, "HDD", small, 1)
		exec(t, "UPDATE storages SET fill_threshold_percent = 75 WHERE type = 'SSD'")
		run(t, w, "scheduled")
		if n := count(t, `SELECT count(*) FROM action_log WHERE details->>'reason' = 'не удалось снизить заполнение SSD до порога'`); n != 1 {
			t.Fatal("нет причины исчерпания очереди")
		}
	})

	t.Run("обратный перенос и резервирование пары", func(t *testing.T) {
		reset(t)
		add(t, "SSD", 70, "low", nil)
		key := add(t, "HDD", 10, "low", nil)
		addRef(t, "HDD", key, 10, "high", &now, true)
		put(t, "SSD", key, 10)
		exec(t, "INSERT INTO orphan_objects (storage_id, object_id) SELECT storage_id, $1 FROM storages WHERE type = 'SSD'", key)
		run(t, w, "manual")
		assertRefs(t, "HDD", key, 2)
		assertEvent(t, "object_migration_skipped", key, "skipped", 0)
		if err := buckets["SSD"].Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
		run(t, w, "manual")
		assertRefs(t, "HDD", key, 2)
		if _, err := buckets["SSD"].StatSize(ctx, key); err == nil {
			t.Fatal("целевой ключ записан до снятия резервирования")
		}
		exec(t, "DELETE FROM orphan_objects WHERE object_id = $1", key)
		exec(t, "UPDATE storages SET is_enabled = false WHERE type = 'SSD'")
		run(t, w, "manual")
		assertRefs(t, "HDD", key, 2)
		exec(t, "UPDATE storages SET is_enabled = true WHERE type = 'SSD'")
		run(t, w, "threshold")
		assertRefs(t, "HDD", key, 2)
		exec(t, "UPDATE storages SET fill_threshold_percent = 79 WHERE type = 'SSD'")
		run(t, w, "manual")
		assertRefs(t, "HDD", key, 2)
		exec(t, "UPDATE storages SET fill_threshold_percent = 80 WHERE type = 'SSD'")
		exec(t, "UPDATE settings SET value = '0.5' WHERE key = 'migration_weight_priority'")
		exec(t, "UPDATE settings SET value = '0' WHERE key = 'migration_weight_size'")
		exec(t, "UPDATE files SET last_used_at = NULL WHERE object_id = $1", key)
		run(t, w, "manual")
		assertRefs(t, "SSD", key, 2)
		assertCopy(t, "SSD", key, 10)
		assertEvent(t, "object_migrated", key, "success", 2)
		exec(t, "UPDATE settings SET value = '0.3' WHERE key = 'migration_weight_priority'")
		exec(t, "UPDATE settings SET value = '0.2' WHERE key = 'migration_weight_size'")
	})

	t.Run("баллы дубликатов не суммируются", func(t *testing.T) {
		reset(t)
		add(t, "SSD", 70, "low", nil)
		duplicate := add(t, "HDD", 10, "high", &now)
		addRef(t, "HDD", duplicate, 10, "high", &now, false)
		better := add(t, "HDD", 1, "high", &now)
		run(t, w, "scheduled")
		assertRefs(t, "SSD", better, 1)
		assertRefs(t, "HDD", duplicate, 2)
		assertEvent(t, "object_migrated", better, "success", 1)
	})

	t.Run("смена направления без обратного переноса", func(t *testing.T) {
		reset(t)
		resident := add(t, "SSD", 60, "low", nil)
		first := add(t, "HDD", 15, "high", &now)
		yesterday := now.Add(-24 * time.Hour)
		second := add(t, "HDD", 5, "high", &yesterday)
		// Изменение порога фиксируется вместе с первым переносом, чтобы следующий
		// шаг детерминированно увидел новое заполнение вместо прежнего снимка прохода.
		exec(t, fmt.Sprintf(`CREATE FUNCTION test_lower_ssd_threshold() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN IF OLD.object_id = '%s' THEN
				UPDATE storages SET fill_threshold_percent = 70 WHERE type = 'SSD';
			END IF; RETURN NEW; END; $$`, first))
		exec(t, "CREATE TRIGGER test_lower_ssd_threshold AFTER UPDATE OF storage_id ON files FOR EACH ROW EXECUTE FUNCTION test_lower_ssd_threshold()")
		run(t, w, "manual")
		assertRefs(t, "SSD", first, 1)
		assertRefs(t, "HDD", resident, 1)
		assertRefs(t, "HDD", second, 1)
		assertEvent(t, "object_migrated", first, "success", 1)
		assertEvent(t, "object_migrated", resident, "success", 1)
	})

	t.Run("сбой одного объекта сохраняет остальные", func(t *testing.T) {
		reset(t)
		exec(t, "UPDATE storages SET fill_threshold_percent = 20 WHERE type = 'SSD'")
		missing := uuid.NewString()
		addRef(t, "SSD", missing, 10, "low", nil, false)
		failPut := add(t, "SSD", 10, "low", nil)
		failRead := add(t, "SSD", 10, "low", nil)
		failUpdate := add(t, "SSD", 10, "low", nil)
		healthy := add(t, "SSD", 10, "high", &now)
		exec(t, fmt.Sprintf(`CREATE FUNCTION test_refuse_migration() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN IF OLD.object_id = '%s' THEN RAISE EXCEPTION 'test update failure'; END IF; RETURN NEW; END; $$`, failUpdate))
		exec(t, "CREATE TRIGGER test_refuse_migration BEFORE UPDATE OF storage_id ON files FOR EACH ROW EXECUTE FUNCTION test_refuse_migration()")
		bucket := testBucket{Bucket: buckets["HDD"], failPut: failPut, corruptRead: failRead}
		faulty := New(map[string]Bucket{"SSD": buckets["SSD"], "HDD": bucket}, 15*time.Second, 8*time.Second)
		run(t, faulty, "scheduled")
		for _, id := range []string{missing, failPut, failRead, failUpdate} {
			assertRefs(t, "SSD", id, 1)
			assertRefs(t, "HDD", id, 0)
			assertEvent(t, "migration_failed", id, "error", 0)
		}
		for _, id := range []string{failPut, failRead, failUpdate} {
			assertCopy(t, "SSD", id, 10)
		}
		for _, id := range []string{failRead, failUpdate} {
			assertCopy(t, "HDD", id, 10)
		}
		assertRefs(t, "HDD", healthy, 1)
		assertEvent(t, "object_migrated", healthy, "success", 1)
		if got := count(t, `SELECT count(*) FROM action_log WHERE event_type = 'migration_completed'
			AND details->>'result' = 'error' AND details->>'error_count' = '4'`); got != 1 {
			t.Fatal("нет сводки о частичном сбое")
		}
	})

	t.Run("разрыв соединения отменяет копирование и проход", func(t *testing.T) {
		reset(t)
		add(t, "SSD", 80, "high", &now)
		key := add(t, "SSD", 10, "low", nil)
		probe, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal("не удалось открыть проверочное соединение")
		}
		defer probe.Close(context.Background())
		pid := conn.PgConn().PID()
		blocked := blockingPutBucket{Bucket: buckets["HDD"], put: func(ioCtx context.Context) error {
			var killed bool
			if err := probe.QueryRow(ioCtx, "SELECT pg_terminate_backend($1::integer)", int32(pid)).Scan(&killed); err != nil || !killed {
				t.Fatalf("не удалось завершить сеанс миграции: %v", err)
			}
			<-ioCtx.Done()
			return ioCtx.Err()
		}}
		faulty := New(map[string]Bucket{"SSD": buckets["SSD"], "HDD": blocked}, 3*time.Second, 10*time.Second)
		started := time.Now()
		if err := faulty.RunPass(ctx, conn, "threshold", now); err == nil {
			t.Fatal("после потери сеанса проход должен вернуть ошибку")
		}
		if time.Since(started) >= 8*time.Second {
			t.Fatal("копирование дождалось общего таймаута MinIO после разрыва")
		}
		conn = probe
		assertRefs(t, "SSD", key, 1)
		assertRefs(t, "HDD", key, 0)
		assertCopy(t, "SSD", key, 10)
		if got := count(t, "SELECT count(*) FROM action_log WHERE event_type = 'object_migrated'"); got != 0 {
			t.Fatal("зафиксирован перенос после потери сеанса")
		}
	})
}

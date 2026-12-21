//go:build integration

package cleanup

import (
	"context"
	"iter"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/database"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/storage"
)

type interruptedBucket struct {
	Bucket
	rejectKey string
	failList  bool
}

func (b *interruptedBucket) Delete(ctx context.Context, key string) error {
	if key == b.rejectKey {
		return storage.ErrStorageUnavailable
	}
	return b.Bucket.Delete(ctx, key)
}

func (b *interruptedBucket) Keys(ctx context.Context, timeout time.Duration) iter.Seq2[string, error] {
	if b.failList {
		return func(yield func(string, error) bool) { yield("", storage.ErrStorageUnavailable) }
	}
	return b.Bucket.Keys(ctx, timeout)
}

func TestCleanupIntegration(t *testing.T) {
	dsn := os.Getenv("TASK013_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task013_test и два тестовых MinIO")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	pg, err := pgxpool.ParseConfig(dsn)
	if err != nil || pg.ConnConfig.Database != "task013_test" {
		t.Fatal("требуется конфигурация отдельной БД task013_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, pg)
	if err != nil {
		t.Fatal("не удалось настроить тестовый PostgreSQL")
	}
	defer pool.Close()
	count := func(sql string, args ...any) int {
		t.Helper()
		var got int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	if count("SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'") != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	for _, script := range []string{"migrations/001_schema.sql", "seeds/001_defaults.sql"} {
		sql, err := database.Scripts.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(script, "migrations/") {
			exec(string(sql), pgx.QueryExecModeSimpleProtocol)
		} else {
			exec(string(sql), int64(1024), int64(1024))
		}
	}
	makeBucket := func(tier string) storage.Bucket {
		t.Helper()
		endpoint := os.Getenv("TASK013_TEST_" + tier + "_ENDPOINT")
		if endpoint == "" {
			t.Fatal("требуются два отдельных тестовых MinIO")
		}
		bucket, err := storage.NewCleanupBucket(endpoint, os.Getenv("TASK013_TEST_MINIO_USER"),
			os.Getenv("TASK013_TEST_MINIO_PASSWORD"), "task013-"+strings.ToLower(tier)+"-"+uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		if err := bucket.Ensure(ctx); err != nil {
			t.Fatal(err)
		}
		return bucket
	}
	ssd, hdd := makeBucket("SSD"), makeBucket("HDD")
	faulty := &interruptedBucket{Bucket: hdd}
	w := New(pool, map[string]Bucket{"SSD": ssd, "HDD": faulty}, 5*time.Second, 5*time.Second)
	first := time.Now().UTC().Truncate(time.Second)
	now := first
	w.now = func(context.Context, queryRow) (time.Time, error) { return now, nil }
	cfg, err := settings.Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		w.runPass(ctx, cfg, time.Now().Add(-time.Minute))
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
	}

	const shared = "00000000-0000-4000-8000-000000000010"
	const retry = "00000000-0000-4000-8000-000000000011"
	const next = "00000000-0000-4000-8000-000000000012"
	returned, recent, expired, missing := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	owner := uuid.NewString()
	exec("INSERT INTO users (user_id, login, password_hash, role) VALUES ($1, 'cleanup-test', 'фикстура', 'user')", owner)
	exec("UPDATE storages SET is_enabled = false WHERE type = 'HDD'")
	parent, oldLeaf, recentLeaf := uuid.NewString(), uuid.NewString(), uuid.NewString()
	cutoff := first.Add(-cfg.TrashRetention)
	exec(`INSERT INTO folders (folder_id, owner_id, parent_id, name, is_deleted, deleted_at)
		VALUES ($1, $4, NULL, 'Ветка', true, $5), ($2, $4, $1, 'Старая', true, $5), ($3, $4, $1, 'Недавняя', true, $6)`,
		parent, oldLeaf, recentLeaf, owner, cutoff, cutoff.Add(time.Second))
	addFile := func(folder *string, key, tier, name string, at *time.Time) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO files (file_id, creator_id, folder_id, name, size_bytes, hash, object_id, storage_id, is_deleted, deleted_at)
			SELECT $1, $2, $3, $4, 5, repeat('0',64), $5, storage_id, $7::timestamptz IS NOT NULL, $7
			FROM storages WHERE type = $6`, id, owner, folder, name, key, tier, at)
		return id
	}
	put := func(bucket storage.Bucket, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if err := bucket.Put(ctx, key, strings.NewReader("байт!"), int64(len("байт!")), "text/plain"); err != nil {
				t.Fatal(err)
			}
		}
	}
	has := func(bucket storage.Bucket, key string) bool {
		t.Helper()
		for object, err := range bucket.Keys(ctx, 5*time.Second) {
			if err != nil {
				t.Fatal(err)
			}
			if object == key {
				return true
			}
		}
		return false
	}
	candidate := func(key, tier string) int {
		t.Helper()
		return count(`SELECT count(*) FROM orphan_objects o JOIN storages s USING (storage_id)
			WHERE object_id = $1 AND s.type = $2`, key, tier)
	}
	active := addFile(nil, shared, "SSD", "Живой", nil)
	expiredFile := addFile(&oldLeaf, expired, "SSD", "Снимок", &cutoff)
	recentDate := cutoff.Add(time.Second)
	recentFile := addFile(&recentLeaf, recent, "SSD", "Недавний", &recentDate)
	exec(`INSERT INTO action_log (action_id, actor_type, user_id, file_id, event_type, details, occurred_at)
		VALUES (gen_random_uuid(), 'user', $1, $2, 'file_deleted', '{"file_name":"Снимок"}', $3)`,
		owner, expiredFile, first.Add(-365*24*time.Hour))
	put(ssd, shared, expired, recent, returned, "служебный/маркер")
	put(hdd, shared, retry, next)
	exec(`INSERT INTO orphan_objects (storage_id, object_id, first_detected_at)
		SELECT storage_id, $1, $2 FROM storages WHERE type = 'SSD'`, shared, first.Add(-48*time.Hour))
	run()
	if count("SELECT count(*) FROM files WHERE file_id IN ($1, $2)", active, recentFile) != 2 ||
		count("SELECT count(*) FROM files WHERE file_id = $1", expiredFile) != 0 ||
		count("SELECT count(*) FROM folders WHERE folder_id IN ($1, $2)", parent, recentLeaf) != 2 ||
		count("SELECT count(*) FROM folders WHERE folder_id = $1", oldLeaf) != 0 {
		t.Fatal("нарушен срок хранения или порядок удаления листьев")
	}
	if count(`SELECT count(*) FROM action_log WHERE file_id IS NULL AND details->>'file_name' = 'Снимок'
		AND event_type IN ('file_deleted', 'trash_file_purged')`) != 2 {
		t.Fatal("нулевой срок журнала или снимок удалённого файла обработаны неверно")
	}
	if candidate(shared, "SSD") != 0 || candidate(shared, "HDD") != 1 || candidate(returned, "SSD") != 1 ||
		!has(hdd, next) || !has(ssd, expired) {
		t.Fatal("обнаружение кандидатов или защита ссылки нарушены")
	}

	now = first.Add(time.Second)
	addFile(nil, returned, "SSD", "Ссылка из корзины", &now)
	run()
	if count("SELECT count(*) FROM folders WHERE folder_id IN ($1, $2)", parent, recentLeaf) != 0 ||
		count("SELECT count(*) FROM files WHERE file_id = $1", recentFile) != 0 ||
		candidate(returned, "SSD") != 0 || !has(ssd, returned) {
		t.Fatal("повторный проход нарушил границу срока или удалил объект со ссылкой из корзины")
	}
	now = first.Add(cfg.OrphanObjectGrace - time.Second)
	run()
	if !has(hdd, shared) || !has(hdd, retry) || !has(hdd, next) ||
		count(`SELECT count(*) FROM orphan_objects WHERE object_id = $1 AND first_detected_at = $2`, retry, first) != 1 {
		t.Fatal("объект удалён до выдержки или повторный обход изменил дату обнаружения")
	}

	now = first.Add(cfg.OrphanObjectGrace)
	exec(`INSERT INTO orphan_objects (storage_id, object_id, first_detected_at)
		SELECT storage_id, $1, $2 FROM storages WHERE type = 'HDD'`, missing, first)
	faulty.rejectKey, faulty.failList = retry, true
	run()
	if candidate(retry, "HDD") != 1 || !has(hdd, retry) || candidate(missing, "HDD") != 0 ||
		has(hdd, next) || has(hdd, shared) || !has(ssd, shared) ||
		!has(ssd, returned) || !has(ssd, "служебный/маркер") {
		t.Fatal("ошибка обхода или DELETE затронула соседний объект, другую пару или резервирование")
	}
	if count("SELECT count(*) FROM action_log WHERE event_type = 'cleanup_failed' AND details->>'phase' IN ('scan', 'delete')") != 2 ||
		count("SELECT count(*) FROM action_log WHERE event_type = 'orphan_object_deleted' AND details->>'object_id' = $1", missing) != 1 {
		t.Fatal("журнал не отражает сбои и подтверждённое удаление отсутствующего ключа")
	}

	faulty.rejectKey, faulty.failList = "", false
	now = now.Add(time.Second)
	cfg.ActionLogRetention = 7 * 24 * time.Hour
	logCutoff := now.Add(-cfg.ActionLogRetention)
	exec(`INSERT INTO action_log (action_id, actor_type, event_type, occurred_at)
		VALUES (gen_random_uuid(), 'system', 'older', $1), (gen_random_uuid(), 'system', 'border', $2)`, logCutoff.Add(-time.Second), logCutoff)
	run()
	if candidate(retry, "HDD") != 0 || has(hdd, retry) ||
		count("SELECT count(*) FROM action_log WHERE event_type = 'older'") != 0 ||
		count("SELECT count(*) FROM action_log WHERE event_type = 'border'") != 1 {
		t.Fatal("повтор DELETE или положительный срок хранения журнала обработаны неверно")
	}

	unchecked := uuid.NewString()
	put(ssd, unchecked)
	exec("UPDATE settings SET value = 'ошибка' WHERE key = 'trash_retention_days'")
	var pause time.Duration
	w.wait = func(_ context.Context, duration time.Duration) bool { pause = duration; return false }
	w.Run(ctx, time.Now())
	if pause != 5*time.Second || candidate(unchecked, "SSD") != 0 ||
		count("SELECT count(*) FROM action_log WHERE event_type = 'cleanup_failed' AND details->>'phase' = 'settings'") != 1 {
		t.Fatal("невалидные настройки привели к опасным действиям или не зафиксировали сбой")
	}

	exec("UPDATE settings SET value = '30' WHERE key = 'trash_retention_days'")
	exec(`INSERT INTO action_log (action_id, actor_type, event_type, occurred_at)
		VALUES (gen_random_uuid(), 'system', 'previous_cycle', $1)`, now.Add(-48*time.Hour))
	cycles := 0
	w.wait = func(_ context.Context, duration time.Duration) bool {
		if duration <= 0 {
			return true
		}
		cycles++
		if cycles == 1 {
			if duration != 24*time.Hour || count("SELECT count(*) FROM action_log WHERE event_type = 'previous_cycle'") != 1 {
				t.Fatal("первый проход не использовал прежние настройки")
			}
			exec(`UPDATE settings SET value = CASE key WHEN 'cleanup_interval_days' THEN '2' ELSE '1' END
				WHERE key IN ('cleanup_interval_days', 'action_log_retention_days')`)
			return true
		}
		if duration != 48*time.Hour || count("SELECT count(*) FROM action_log WHERE event_type = 'previous_cycle'") != 0 {
			t.Fatal("следующий проход не применил новые настройки")
		}
		return false
	}
	w.Run(ctx, time.Now().Add(-time.Minute))
	if cycles != 2 {
		t.Fatalf("ожидались два полных прохода, выполнено %d", cycles)
	}
}

//go:build integration

package cleanup

import (
	"context"
	"errors"
	"iter"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/database"
	"smart-tiered-storage/internal/dbtx"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/storage"
)

type faultBucket struct {
	key     string
	present *atomic.Bool
	remove  func(context.Context, string) error
}

func (b faultBucket) Keys(context.Context, time.Duration) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		if b.present != nil && b.present.Load() {
			yield(b.key, nil)
		}
	}
}

func (b faultBucket) Delete(ctx context.Context, key string) error {
	if b.remove == nil {
		return errors.New("неожиданный DELETE")
	}
	return b.remove(ctx, key)
}

func faultDatabase(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("TASK013_FAULT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("нужна отдельная БД task013_fault_test")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "task013_fault_test" {
		t.Fatal("разрешена только отдельная БД task013_fault_test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	admin, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := "fault_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.ConnConfig.RuntimeParams["application_name"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		pool.Close()
	})
	script, err := database.Scripts.ReadFile("migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(script)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO storages (storage_id, name, type, capacity_bytes)
		VALUES ('00000000-0000-4000-8000-000000000001', 'SSD', 'SSD', 1024),
		       ('00000000-0000-4000-8000-000000000002', 'HDD', 'HDD', 1024)`); err != nil {
		t.Fatal(err)
	}
	return ctx, pool
}

func TestOrphanDeleteConnectionLossAndRestart(t *testing.T) {
	ctx, pool := faultDatabase(t)
	p := pair{Disk: disk{ID: "00000000-0000-4000-8000-000000000001", Tier: "SSD"}, Key: uuid.NewString()}
	var present atomic.Bool
	present.Store(true)
	now := time.Now().UTC().Truncate(time.Second)
	grace := 24 * time.Hour
	detected := now.Add(-grace)
	if _, err := pool.Exec(ctx, `INSERT INTO orphan_objects (storage_id, object_id, first_detected_at)
		VALUES ($1, $2, $3)`, p.Disk.ID, p.Key, detected); err != nil {
		t.Fatal(err)
	}

	requestSent := make(chan struct{})
	requestCancelled := make(chan struct{})
	var deletes atomic.Int32
	bucket := faultBucket{key: p.Key, present: &present, remove: func(ctx context.Context, key string) error {
		if key != p.Key {
			return errors.New("получен посторонний ключ")
		}
		deletes.Add(1)
		close(requestSent)
		<-ctx.Done()
		close(requestCancelled)
		return ctx.Err()
	}}
	w := New(pool, map[string]Bucket{"SSD": bucket, "HDD": faultBucket{}}, 2*time.Second, 2*time.Second)
	w.now = func(context.Context, queryRow) (time.Time, error) { return now, nil }
	outcome := make(chan error, 1)
	go func() {
		removed, err := w.processCandidate(ctx, p, grace)
		if removed {
			err = errors.New("неподтверждённое удаление отмечено завершённым")
		}
		outcome <- err
	}()
	select {
	case <-requestSent:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var terminated bool
	if err := pool.QueryRow(ctx, `SELECT pg_terminate_backend(l.pid)
		FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.locktype = 'advisory' AND l.classid = 0 AND l.objid = 1 AND l.objsubid = 1 AND l.granted
		AND a.datname = current_database() AND a.application_name = current_setting('application_name')`).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("не удалось разорвать соединение владельца блокировки: %t, %v", terminated, err)
	}
	select {
	case err := <-outcome:
		if !errors.Is(err, errDBConnection) {
			t.Fatalf("ожидался обрыв соединения БД, получено %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-requestCancelled:
	default:
		t.Fatal("I/O не был отменён")
	}
	if deletes.Load() != 1 {
		t.Fatalf("ожидался один DELETE, получено %d", deletes.Load())
	}
	checkReserved := func(want bool) {
		t.Helper()
		err := dbtx.Write(ctx, pool, func(tx pgx.Tx) error {
			reserved, err := storage.HasCandidate(ctx, tx, p.Disk.ID, p.Key)
			if err == nil && reserved != want {
				t.Errorf("разрешение повторной записи: кандидат=%t, ожидалось %t", reserved, want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	checkReserved(true)
	var first time.Time
	if err := pool.QueryRow(ctx, `SELECT first_detected_at FROM orphan_objects
		WHERE storage_id = $1 AND object_id = $2`, p.Disk.ID, p.Key).Scan(&first); err != nil || !first.Equal(detected) {
		t.Fatalf("исходная отметка кандидата потеряна: %v, %v", first, err)
	}

	// Сканирование началось сразу, а отправленный до обрыва запрос завершился на 40-й секунде.
	started := time.Now().Add(-40 * time.Second)
	waiting := make(chan time.Duration, 1)
	afterMinute := make(chan struct{})
	bucket.remove = func(_ context.Context, key string) error {
		if key != p.Key || present.Load() {
			return errors.New("к моменту подтверждения поздний DELETE ещё не завершён")
		}
		deletes.Add(1)
		return nil
	}
	restarted := New(pool, map[string]Bucket{"SSD": bucket, "HDD": faultBucket{}}, 2*time.Second, 2*time.Second)
	restarted.now = w.now
	restarted.wait = func(ctx context.Context, delay time.Duration) bool {
		waiting <- delay
		select {
		case <-afterMinute:
			return true
		case <-ctx.Done():
			return false
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		restarted.runPass(ctx, settings.Settings{TrashRetention: 30 * 24 * time.Hour, OrphanObjectGrace: grace}, started)
	}()
	select {
	case delay := <-waiting:
		if delay <= 0 || (time.Until(started.Add(time.Minute))-delay).Abs() > time.Second {
			t.Fatalf("ожидался остаток первой минуты, получено %v", delay)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	present.Store(false)
	checkReserved(true)
	if deletes.Load() != 1 {
		t.Fatal("после рестарта DELETE повторён до истечения минуты")
	}
	close(afterMinute)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	checkReserved(false)
	if deletes.Load() != 2 {
		t.Fatalf("отсутствие ключа должно быть подтверждено один раз, получено %d вызовов DELETE", deletes.Load())
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM action_log WHERE event_type = 'orphan_object_deleted'
		AND details->>'object_id' = $1 AND details->>'result' = 'success'`, p.Key).Scan(&events); err != nil || events != 1 {
		t.Fatalf("ожидалось одно подтверждённое удаление в журнале, получено %d, %v", events, err)
	}
}

func TestOrphanDeleteRechecksLinkAfterLock(t *testing.T) {
	ctx, pool := faultDatabase(t)
	p := pair{Disk: disk{ID: "00000000-0000-4000-8000-000000000001", Tier: "SSD"}, Key: uuid.NewString()}
	if _, err := pool.Exec(ctx, `INSERT INTO orphan_objects (storage_id, object_id, first_detected_at)
		VALUES ($1, $2, now() - interval '25 hours')`, p.Disk.ID, p.Key); err != nil {
		t.Fatal(err)
	}
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if _, err := writer.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
		t.Fatal(err)
	}
	var deletes atomic.Int32
	w := New(pool, map[string]Bucket{"SSD": faultBucket{remove: func(context.Context, string) error {
		deletes.Add(1)
		return nil
	}}}, 2*time.Second, 2*time.Second)
	done := make(chan error, 1)
	go func() {
		_, err := w.processCandidate(ctx, p, 24*time.Hour)
		done <- err
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks l JOIN pg_stat_activity a USING (pid)
			WHERE l.locktype = 'advisory' AND l.classid = 0 AND l.objid = 1 AND l.objsubid = 1 AND NOT l.granted
			AND a.datname = current_database() AND a.application_name = current_setting('application_name'))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("очистка завершилась без ожидания A5: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
		}
	}
	owner := uuid.NewString()
	if _, err := writer.Exec(ctx, `INSERT INTO users (user_id, login, password_hash, role)
		VALUES ($1, 'fixture', 'fixture', 'user')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `INSERT INTO files (file_id, creator_id, object_id, name, size_bytes, hash, storage_id, is_deleted, deleted_at)
		VALUES (gen_random_uuid(), $1, $2, 'Ссылка в корзине', 1, repeat('a', 64), $3, true, now())`, owner, p.Key, p.Disk.ID); err != nil {
		t.Fatal(err)
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var referenced, candidate bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM files WHERE storage_id = $1 AND object_id = $2),
		EXISTS (SELECT 1 FROM orphan_objects WHERE storage_id = $1 AND object_id = $2)`, p.Disk.ID, p.Key).
		Scan(&referenced, &candidate); err != nil || !referenced || candidate || deletes.Load() != 0 {
		t.Fatalf("ожидалась сохранённая ссылка без кандидата и DELETE: ссылка=%t, кандидат=%t, удалений=%d, ошибка=%v",
			referenced, candidate, deletes.Load(), err)
	}
}

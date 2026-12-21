//go:build integration

package migration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/database"
)

type invocation struct {
	reason string
	pid    uint32
	end    chan error
	at     time.Time
}

func TestMigrationWorkerIntegration(t *testing.T) {
	dsn := os.Getenv("TASK017_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная БД task017_test")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "task017_test" {
		t.Fatal("требуется конфигурация БД task017_test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var tables int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("требуется пустая схема public, количество таблиц %d, ошибка %v", tables, err)
	}
	for _, path := range []string{"migrations/001_schema.sql", "seeds/001_defaults.sql"} {
		data, err := database.Scripts.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(path, "migrations/") {
			exec(t, string(data), pgx.QueryExecModeSimpleProtocol)
		} else {
			exec(t, string(data), int64(100), int64(100))
		}
	}
	exec(t, "INSERT INTO users (user_id, login, password_hash, role) VALUES ($1, 'worker-test', 'test', 'user')", uuid.NewString())
	fillSSD := func(t *testing.T) {
		t.Helper()
		exec(t, `INSERT INTO files (file_id, creator_id, storage_id, name, size_bytes, hash, object_id)
			SELECT gen_random_uuid(), user_id, storage_id, 'test', 81, repeat('0', 64), gen_random_uuid()
			FROM users CROSS JOIN storages WHERE type = 'SSD'`)
	}
	setDays := func(t *testing.T, days string) {
		t.Helper()
		exec(t, "UPDATE settings SET value = $1 WHERE key = 'migration_interval_days'", days)
	}
	reset := func(t *testing.T) {
		t.Helper()
		exec(t, "TRUNCATE action_log, files")
		setDays(t, "7")
	}
	notify := func(t *testing.T, reason string) string {
		t.Helper()
		s := signal{Reason: reason, ID: uuid.NewString()}
		payload, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, "SELECT pg_notify('migration_requested', $1)", string(payload))
		return s.ID
	}
	waitEvent := func(t *testing.T, name, trigger, reason, id string) {
		t.Helper()
		requireEventually(t, ctx, func() bool {
			var exists bool
			err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM action_log WHERE event_type = $1
				AND details->>'trigger' = $2 AND details->>'reason' = $3
				AND ($4 = '' OR details->>'signal_id' = $4))`, name, trigger, reason, id).Scan(&exists)
			if err != nil {
				t.Fatal(err)
			}
			return exists
		}, name+" "+trigger+" "+reason)
	}
	start := func(t *testing.T, db *pgxpool.Pool, delay func(time.Duration) time.Duration) (<-chan invocation, func()) {
		t.Helper()
		calls := make(chan invocation)
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		w := New(nil, 3*time.Second, time.Second)
		go func() {
			defer close(done)
			w.run(runCtx, db, func(ctx context.Context, conn *pgx.Conn, reason string, now time.Time) error {
				if now.IsZero() {
					t.Error("проход не получил время PostgreSQL")
				}
				call := invocation{reason: reason, pid: conn.PgConn().PID(), end: make(chan error, 1), at: time.Now()}
				select {
				case calls <- call:
				case <-ctx.Done():
					return ctx.Err()
				}
				select {
				case err := <-call.end:
					return err
				case <-ctx.Done():
					return ctx.Err()
				}
			}, delay)
		}()
		shutdown := func() {
			stop()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Error("worker не остановился по отмене контекста")
			}
		}
		t.Cleanup(shutdown)
		return calls, shutdown
	}
	take := func(t *testing.T, calls <-chan invocation, reason string) invocation {
		t.Helper()
		select {
		case call := <-calls:
			if call.reason != reason {
				t.Fatalf("вызов %s, ожидался %s", call.reason, reason)
			}
			return call
		case <-time.After(5 * time.Second):
			t.Fatalf("проход %s не начался", reason)
			return invocation{}
		}
	}
	checkLock := func(t *testing.T, want bool) {
		t.Helper()
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		var got bool
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(2)").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got {
			if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock(2)"); err != nil {
				t.Fatal(err)
			}
		}
		if got != want {
			t.Fatalf("доступность lock = %v, ожидалась %v", got, want)
		}
	}
	waitGone := func(t *testing.T, call invocation) {
		t.Helper()
		requireEventually(t, ctx, func() bool {
			var gone bool
			err := pool.QueryRow(ctx, "SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)", int32(call.pid)).Scan(&gone)
			return err == nil && gone
		}, "закрытие сеанса прохода")
	}
	t.Run("занятость, перепроверка и изменение расписания", func(t *testing.T) {
		reset(t)
		fillSSD(t)
		other, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Release()
		if _, err := other.Exec(ctx, "SELECT pg_advisory_lock(2)"); err != nil {
			t.Fatal(err)
		}
		defer other.Exec(ctx, "SELECT pg_advisory_unlock(2)")
		type reading struct {
			interval time.Duration
			at       time.Time
		}
		reads := make(chan reading, 20)
		calls, _ := start(t, pool, func(interval time.Duration) time.Duration {
			reads <- reading{interval, time.Now()}
			if interval == 2*24*time.Hour {
				return time.Second
			}
			return 700 * time.Millisecond
		})
		waitEvent(t, "migration_signal_ignored", "scheduled", "lock_unavailable", "")
		if got := <-reads; got.interval != 7*24*time.Hour {
			t.Fatalf("исходный интервал %v", got.interval)
		}
		if _, err := other.Exec(ctx, "SELECT pg_advisory_unlock(2)"); err != nil {
			t.Fatal(err)
		}
		notify(t, "manual")
		manual := take(t, calls, "manual")
		checkLock(t, false)
		setDays(t, "2")
		second, third := notify(t, "manual"), notify(t, "threshold")
		waitEvent(t, "migration_signal_ignored", "manual", "worker_busy", second)
		waitEvent(t, "migration_signal_ignored", "threshold", "worker_busy", third)
		waitEvent(t, "migration_signal_ignored", "scheduled", "worker_busy", "")
		changed := <-reads
		if changed.interval != 2*24*time.Hour {
			t.Fatalf("интервал на следующем тике %v", changed.interval)
		}
		manual.end <- nil
		recheck := take(t, calls, "threshold")
		recheck.end <- nil
		next := take(t, calls, "scheduled")
		if next.at.Sub(changed.at) < time.Second {
			t.Fatal("после занятого тика выдержана неполная пауза")
		}
		next.end <- nil
	})
	t.Run("после ошибки прохода следующий сигнал выполняется", func(t *testing.T) {
		reset(t)
		const pause = 450 * time.Millisecond
		calls, shutdown := start(t, pool, func(time.Duration) time.Duration { return pause })
		first := take(t, calls, "scheduled")
		checkLock(t, false)
		failed := time.Now()
		first.end <- errors.New("проверочный сбой")
		waitGone(t, first)
		checkLock(t, true)
		retry := take(t, calls, "scheduled")
		if retry.at.Sub(failed) < pause {
			t.Fatal("после ошибки прохода выдержана неполная пауза")
		}
		retry.end <- nil
		waitGone(t, retry)
		notify(t, "threshold")
		next := take(t, calls, "threshold")
		checkLock(t, false)
		exec(t, "SELECT pg_terminate_backend($1::integer)", int32(next.pid))
		next.end <- errors.New("сеанс завершён")
		waitGone(t, next)
		checkLock(t, true)
		notify(t, "manual")
		take(t, calls, "manual")
		shutdown()
		checkLock(t, true)
	})
	t.Run("переподключение слушателя проверяет порог", func(t *testing.T) {
		reset(t)
		calls, _ := start(t, pool, func(time.Duration) time.Duration { return time.Hour })
		first := take(t, calls, "scheduled")
		first.end <- nil
		waitGone(t, first)
		fillSSD(t)
		exec(t, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'storage-migration-listener'")
		check := take(t, calls, "threshold")
		check.end <- nil
		waitGone(t, check)
		exec(t, "DELETE FROM files")
		notify(t, "manual")
		take(t, calls, "manual").end <- nil
	})
	t.Run("ошибка try_lock отмечается и освобождает соединение", func(t *testing.T) {
		reset(t)
		exec(t, "CREATE ROLE task017_limited")
		t.Cleanup(func() {
			exec(t, "DROP OWNED BY task017_limited")
			exec(t, "DROP ROLE task017_limited")
			exec(t, "GRANT EXECUTE ON FUNCTION pg_catalog.pg_try_advisory_lock(bigint) TO PUBLIC")
		})
		exec(t, "GRANT SELECT ON settings TO task017_limited")
		exec(t, "GRANT INSERT ON action_log TO task017_limited")
		exec(t, "REVOKE EXECUTE ON FUNCTION pg_catalog.pg_try_advisory_lock(bigint) FROM PUBLIC")
		limitedCfg := cfg.Copy()
		limitedCfg.ConnConfig.RuntimeParams["role"] = "task017_limited"
		limited, err := pgxpool.NewWithConfig(ctx, limitedCfg)
		if err != nil {
			t.Fatal(err)
		}
		defer limited.Close()
		const pause = 450 * time.Millisecond
		started := time.Now()
		calls, shutdown := start(t, limited, func(time.Duration) time.Duration { return pause })
		defer shutdown()
		waitEvent(t, "migration_failed", "scheduled", "lock_failed", "")
		checkLock(t, true)
		exec(t, "GRANT EXECUTE ON FUNCTION pg_catalog.pg_try_advisory_lock(bigint) TO task017_limited")
		next := take(t, calls, "scheduled")
		if next.at.Sub(started) < pause {
			t.Fatal("после ошибки try_lock выдержана неполная пауза")
		}
		next.end <- nil
	})
}

func requireEventually(t *testing.T, ctx context.Context, ready func() bool, label string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("не подтверждено: %s", label)
		case <-tick.C:
		}
	}
}

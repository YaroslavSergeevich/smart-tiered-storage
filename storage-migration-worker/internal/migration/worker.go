package migration

import (
	"context"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/settings"
)

type signal struct {
	Reason string `json:"reason"`
	ID     string `json:"signal_id"`
}

type runPass func(context.Context, *pgx.Conn, string, time.Time) error

func (w *Worker) Run(ctx context.Context, pool *pgxpool.Pool) {
	w.run(ctx, pool, w.RunPass, func(d time.Duration) time.Duration { return d })
}

func (w *Worker) run(ctx context.Context, pool *pgxpool.Pool, pass runPass, delay func(time.Duration) time.Duration) {
	cfg := pool.Config().ConnConfig
	signals := make(chan signal)
	listenerDone := make(chan struct{})
	go func() {
		defer close(listenerDone)
		w.listen(ctx, cfg, signals)
	}()
	defer func() { <-listenerDone }()

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var tick <-chan time.Time
	var done chan struct{}
	var scheduledPause time.Duration
	listening, recheck := false, false
	schedule := func(pause time.Duration) {
		timer.Reset(pause)
		tick = timer.C
	}
	start := func(s signal, checkOnly bool) {
		done = make(chan struct{})
		go func(finished chan struct{}) {
			defer close(finished)
			w.attempt(ctx, pool, cfg, pass, s, checkOnly)
		}(done)
	}
	finish := func() {
		done = nil
		if scheduledPause != 0 {
			schedule(scheduledPause)
			scheduledPause = 0
		}
	}
	settle := func() {
		select {
		case <-done:
			finish()
		default:
		}
	}
	scheduled := func() {
		tick = nil
		s := signal{Reason: "scheduled"}
		readCtx, cancel := context.WithTimeout(ctx, w.dbTimeout)
		cfg, err := settings.Load(readCtx, pool)
		cancel()
		pause := 5 * time.Second
		if err != nil {
			w.signalEvent(ctx, pool, "migration_failed", s, "error", "settings_unavailable")
		} else {
			pause = delay(cfg.MigrationInterval)
		}
		switch {
		case done != nil:
			w.signalEvent(ctx, pool, "migration_signal_ignored", s, "skipped", "worker_busy")
			recheck = true
			schedule(pause)
		case err != nil:
			schedule(pause)
		default:
			scheduledPause = pause
			start(s, false)
		}
	}

	for {
		select {
		case <-ctx.Done():
			if done != nil {
				<-done
			}
			return
		case s := <-signals:
			settle()
			if s.Reason == "" {
				if !listening {
					listening = true
					scheduled()
				} else {
					recheck = true
				}
			} else if done == nil {
				start(s, false)
			} else {
				w.signalEvent(ctx, pool, "migration_signal_ignored", s, "skipped", "worker_busy")
				recheck = true
			}
		case <-tick:
			settle()
			scheduled()
		case <-done:
			finish()
		}
		if done == nil && recheck {
			recheck = false
			start(signal{Reason: "threshold"}, true)
		}
	}
}

func (w *Worker) attempt(ctx context.Context, pool *pgxpool.Pool, cfg *pgx.ConnConfig, pass runPass, s signal, checkOnly bool) {
	dbCtx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(dbCtx, cfg)
	if err != nil {
		w.signalEvent(ctx, pool, "migration_failed", s, "error", "connection_failed")
		return
	}
	// Физическое закрытие сеанса освобождает lock и при ошибке прохода.
	defer w.close(ctx, conn)
	var locked bool
	err = conn.QueryRow(dbCtx, "SELECT pg_try_advisory_lock(2)").Scan(&locked)
	if err != nil {
		w.signalEvent(ctx, pool, "migration_failed", s, "error", "lock_failed")
		return
	}
	if !locked {
		w.signalEvent(ctx, pool, "migration_signal_ignored", s, "skipped", "lock_unavailable")
		return
	}
	if checkOnly {
		ssd, err := w.currentSSD(dbCtx, conn)
		if err != nil {
			w.signalEvent(ctx, pool, "migration_failed", s, "error", "threshold_check_failed")
			return
		}
		if !ssd.ThresholdExceeded {
			return
		}
	}
	var now time.Time
	if err := conn.QueryRow(dbCtx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		w.signalEvent(ctx, pool, "migration_failed", s, "error", "clock_unavailable")
		return
	}
	cancel()
	if err := pass(ctx, conn, s.Reason, now); err != nil && ctx.Err() == nil {
		log.Print("миграция: проход завершился ошибкой")
	}
}

func (w *Worker) signalEvent(ctx context.Context, pool *pgxpool.Pool, name string, s signal, result, reason string) {
	if ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	details := map[string]any{"trigger": s.Reason, "result": result, "reason": reason}
	if s.ID != "" {
		details["signal_id"] = s.ID
	}
	if err := actionlog.Append(ctx, pool, actionlog.Event{ActorType: "system", Type: name, Details: details}); err != nil {
		log.Print("миграция: не удалось записать событие диспетчера")
	}
}

func (w *Worker) close(ctx context.Context, conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.dbTimeout)
	defer cancel()
	_ = conn.Close(ctx)
}

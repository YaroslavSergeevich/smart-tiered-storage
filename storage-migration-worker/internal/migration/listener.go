package migration

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (w *Worker) listen(ctx context.Context, cfg *pgx.ConnConfig, signals chan<- signal) {
	for ctx.Err() == nil {
		w.receive(ctx, cfg, signals)
		if ctx.Err() != nil {
			return
		}
		log.Print("миграция: соединение LISTEN потеряно или недоступно")
		pause := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			pause.Stop()
		case <-pause.C:
		}
	}
}

func (w *Worker) receive(ctx context.Context, cfg *pgx.ConnConfig, signals chan<- signal) {
	connectCtx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	listenCfg := cfg.Copy()
	listenCfg.RuntimeParams["application_name"] = "storage-migration-listener"
	conn, err := pgx.ConnectConfig(connectCtx, listenCfg)
	if err != nil {
		return
	}
	defer w.close(ctx, conn)
	_, err = conn.Exec(connectCtx, "LISTEN migration_requested")
	cancel()
	if err != nil {
		return
	}
	select {
	case <-ctx.Done():
		return
	case signals <- signal{}:
	}
	for {
		notice, err := conn.WaitForNotification(ctx)
		if err != nil {
			return
		}
		var s signal
		if json.Unmarshal([]byte(notice.Payload), &s) != nil || (s.Reason != "manual" && s.Reason != "threshold") {
			continue
		}
		id, err := uuid.Parse(s.ID)
		if err != nil {
			continue
		}
		s.ID = id.String()
		select {
		case <-ctx.Done():
			return
		case signals <- s:
		}
	}
}

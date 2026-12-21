package actionlog

import (
	"context"

	"github.com/jackc/pgx/v5/pgconn"
)

type Event struct {
	ActorType string
	UserID    *string
	FileID    *string
	Type      string
	Details   map[string]any
}

func Append(ctx context.Context, tx interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, event Event) error {
	_, err := tx.Exec(ctx, `INSERT INTO action_log (action_id, actor_type, user_id, file_id, event_type, details)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5)`,
		event.ActorType, event.UserID, event.FileID, event.Type, event.Details)
	return err
}

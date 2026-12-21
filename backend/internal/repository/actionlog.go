package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"smart-tiered-storage/backend/internal/model"
)

func ActionLog(ctx context.Context, tx pgx.Tx, filter model.ActionLogFilter) (model.Page[model.ActionLogEntry], error) {
	const filtered = `FROM action_log a
		LEFT JOIN users actor ON actor.user_id = a.user_id
		LEFT JOIN users owner ON a.actor_type = 'system' AND owner.user_id::text = a.details->>'owner_id'
		LEFT JOIN storages source ON source.storage_id::text = a.details->>'source_storage'
		LEFT JOIN storages target ON target.storage_id::text = a.details->>'target_storage'
		LEFT JOIN storages disk ON disk.storage_id::text = a.details->>'storage_id'
		WHERE ($2::timestamptz IS NULL OR a.occurred_at >= $2)
		AND ($3::timestamptz IS NULL OR a.occurred_at < $3)
		AND ($4::text = '' OR a.actor_type = $4)
		AND ($5::text IS NULL OR $5 IN (a.user_id::text, owner.user_id::text, a.details->>'target_user_id'))
		AND ($6::text = '' OR a.event_type = $6)
		AND ($7::text = '' OR a.details->>'result' = $7)
		AND ($8::text = '' OR $8 IN (source.type, target.type, disk.type, a.details->>'storage'))
		AND ($1::text = '' OR EXISTS (
			SELECT FROM unnest(ARRAY[
				a.details->>'file_name', actor.login, actor.display_name, owner.login, owner.display_name,
				a.details->>'login', a.details->>'target_login', a.details->>'target_display_name',
				CASE WHEN a.event_type = 'file_renamed' THEN a.details #>> '{old,name}' END
			]) AS names(name) WHERE strpos(lower(name), lower($1)) > 0
		) OR EXISTS (
			SELECT FROM jsonb_array_elements_text(
				CASE WHEN jsonb_typeof(a.details->'file_names') = 'array'
					THEN a.details->'file_names' ELSE '[]'::jsonb END
			) AS names(name) WHERE strpos(lower(name), lower($1)) > 0
		))`
	result := model.Page[model.ActionLogEntry]{
		Items: []model.ActionLogEntry{}, Number: filter.Page, PageSize: model.ActionLogPageSize,
	}
	args := []any{filter.Query, filter.From, filter.To, filter.ActorType, filter.UserID,
		filter.EventType, filter.Result, filter.Storage}
	err := tx.QueryRow(ctx, "SELECT count(*) "+filtered, args...).Scan(&result.Total)
	offset := (filter.Page - 1) * model.ActionLogPageSize
	if err != nil || offset >= result.Total {
		return result, err
	}
	rows, err := tx.Query(ctx, `SELECT a.action_id::text, a.occurred_at, a.actor_type,
		a.user_id::text, actor.login, actor.display_name, CASE WHEN a.actor_type = 'system' THEN a.details->>'owner_id' END,
		owner.login, owner.display_name, a.file_id::text, a.event_type, source.type, target.type, a.details `+filtered+
		" ORDER BY a.occurred_at DESC, a.action_id LIMIT $9 OFFSET $10", append(args, model.ActionLogPageSize, offset)...)
	if err != nil {
		return result, err
	}
	result.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.ActionLogEntry, error) {
		var entry model.ActionLogEntry
		err := row.Scan(&entry.ActionID, &entry.OccurredAt, &entry.ActorType, &entry.UserID,
			&entry.Login, &entry.DisplayName, &entry.OwnerID, &entry.OwnerLogin, &entry.OwnerDisplayName,
			&entry.FileID, &entry.EventType, &entry.SourceStorage, &entry.TargetStorage, &entry.Details)
		entry.OccurredAt = entry.OccurredAt.UTC()
		return entry, err
	})
	return result, err
}

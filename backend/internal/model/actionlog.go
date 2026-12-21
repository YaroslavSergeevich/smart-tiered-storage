package model

import (
	"encoding/json"
	"time"
)

const ActionLogPageSize = 50

type ActionLogFilter struct {
	Query, ActorType, EventType, Result, Storage string
	UserID                                       *string
	From, To                                     *time.Time
	Page                                         int64
}

type ActionLogEntry struct {
	ActionID         string          `json:"action_id"`
	OccurredAt       time.Time       `json:"occurred_at"`
	ActorType        string          `json:"actor_type"`
	UserID           *string         `json:"user_id"`
	Login            *string         `json:"login"`
	DisplayName      *string         `json:"display_name"`
	OwnerID          *string         `json:"owner_id"`
	OwnerLogin       *string         `json:"owner_login"`
	OwnerDisplayName *string         `json:"owner_display_name"`
	FileID           *string         `json:"file_id"`
	EventType        string          `json:"event_type"`
	SourceStorage    *string         `json:"source_storage"`
	TargetStorage    *string         `json:"target_storage"`
	Details          json.RawMessage `json:"details"`
}

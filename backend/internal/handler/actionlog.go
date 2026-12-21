package handler

import (
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/service"
)

var actionLogEvents = []string{
	"user_registered", "user_login", "user_logout", "profile_updated",
	"folder_created", "folder_renamed", "folder_moved", "folder_deleted", "folder_restored",
	"file_uploaded", "file_duplicate_detected", "file_moved", "file_deleted", "file_restored", "file_used", "trash_emptied",
	"file_renamed", "file_priority_changed", "user_role_changed",
	"setting_updated", "storage_updated", "migration_manual_requested",
	"cleanup_started", "cleanup_completed", "cleanup_failed", "orphan_object_detected", "orphan_object_deleted",
	"trash_file_purged", "trash_folder_purged",
	"migration_started", "migration_completed", "migration_failed", "object_migrated", "object_migration_skipped", "migration_signal_ignored",
}

func (h accounts) actionLog(w http.ResponseWriter, r *http.Request) {
	query, page, err := listQuery(r, "q", "from", "to", "actor_type", "user_id", "event_type", "result", "storage")
	if err != nil || page > math.MaxInt64/model.ActionLogPageSize+1 {
		writeError(w, service.ErrInvalidInput)
		return
	}
	filter := model.ActionLogFilter{
		Query: strings.TrimSpace(query.Get("q")), ActorType: query.Get("actor_type"), EventType: query.Get("event_type"),
		Result: query.Get("result"), Storage: query.Get("storage"), Page: page,
	}
	if !slices.Contains([]string{"", "user", "system"}, filter.ActorType) ||
		!slices.Contains([]string{"", "success", "error", "skipped"}, filter.Result) ||
		!slices.Contains([]string{"", "SSD", "HDD"}, filter.Storage) ||
		(filter.EventType != "" && !slices.Contains(actionLogEvents, filter.EventType)) {
		writeError(w, service.ErrInvalidInput)
		return
	}
	filter.UserID, err = folderID(queryValue(query, "user_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	for key, field := range map[string]**time.Time{"from": &filter.From, "to": &filter.To} {
		if raw := query.Get(key); raw != "" {
			at, err := time.Parse(time.RFC3339, raw)
			if err != nil || at.Year() < 1 {
				writeError(w, service.ErrInvalidInput)
				return
			}
			*field = &at
		}
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		writeError(w, service.ErrInvalidInput)
		return
	}
	result, err := h.service.ActionLog(r.Context(), filter)
	folderResponse(w, http.StatusOK, result, err)
}

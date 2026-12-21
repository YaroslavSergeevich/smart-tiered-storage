package handler

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/service"
)

var settingKeys = []string{
	"max_file_size_bytes", "trash_retention_days", "orphan_object_grace_hours", "cleanup_interval_days",
	"action_log_retention_days", "migration_usage_period_days", "migration_weight_recency",
	"migration_weight_priority", "migration_weight_size", "migration_interval_days",
}

func (h accounts) settings(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	result, err := h.service.Settings(r.Context())
	folderResponse(w, http.StatusOK, result, err)
}

func (h accounts) updateSettings(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	body, err := httpx.ReadStrings(w, r, settingKeys...)
	if err != nil {
		writeError(w, err)
		return
	}
	actor, _ := middleware.Profile(r)
	result, err := h.service.UpdateSettings(r.Context(), actor.UserID, body)
	folderResponse(w, http.StatusOK, result, err)
}

func (h files) storages(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	result, err := h.service.Storages(r.Context())
	folderResponse(w, http.StatusOK, result, err)
}

func (h files) updateStorage(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil || r.URL.RawQuery != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	body, err := httpx.ReadFields(w, r, 16<<10, nil, "name", "capacity_bytes", "fill_threshold_percent", "is_enabled")
	if err != nil || len(body) == 0 {
		writeError(w, httpx.ErrJSON)
		return
	}
	var patch model.DiskPatch
	for _, field := range []struct {
		key    string
		target any
	}{
		{"name", &patch.Name}, {"capacity_bytes", &patch.CapacityBytes},
		{"fill_threshold_percent", &patch.FillThresholdPercent}, {"is_enabled", &patch.Enabled},
	} {
		if raw, ok := body[field.key]; ok && (string(raw) == "null" || json.Unmarshal(raw, field.target) != nil) {
			writeError(w, httpx.ErrJSON)
			return
		}
	}
	actor, _ := middleware.Profile(r)
	result, err := h.service.UpdateStorage(r.Context(), actor.UserID, *id, patch)
	folderResponse(w, http.StatusOK, result, err)
}

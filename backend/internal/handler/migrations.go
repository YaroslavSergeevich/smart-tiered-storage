package handler

import (
	"net/http"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
)

func (h accounts) requestMigration(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		httpx.Error(w, http.StatusBadRequest, "INVALID_INPUT", "Запрос не принимает тело или параметры")
		return
	}
	profile, _ := middleware.Profile(r)
	id, err := h.service.RequestMigration(r.Context(), profile.UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	httpx.Data(w, http.StatusAccepted, map[string]string{"signal_id": id})
}

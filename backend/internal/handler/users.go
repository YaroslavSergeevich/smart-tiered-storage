package handler

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/service"
)

func (h accounts) statistics(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Statistics(r.Context(), profile.UserID)
	folderResponse(w, http.StatusOK, result, err)
}

func (h accounts) users(w http.ResponseWriter, r *http.Request) {
	query, page, err := listQuery(r, "q", "role", "sort")
	if err != nil {
		writeError(w, err)
		return
	}
	role, sort := query.Get("role"), query.Get("sort")
	if role != "" && role != "user" && role != "admin" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	switch sort {
	case "":
		sort = "registered_desc"
	case "registered_desc", "used_asc", "used_desc", "display_name_asc", "display_name_desc", "login_asc", "login_desc":
	default:
		writeError(w, service.ErrInvalidInput)
		return
	}
	result, err := h.service.Users(r.Context(), strings.TrimSpace(query.Get("q")), role, sort, page)
	folderResponse(w, http.StatusOK, result, err)
}

func (h accounts) changeRole(w http.ResponseWriter, r *http.Request) {
	raw := chi.URLParam(r, "id")
	id, err := folderID(&raw)
	if err != nil || r.URL.RawQuery != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	fields, err := httpx.ReadStrings(w, r, "role")
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.ChangeRole(r.Context(), profile.UserID, *id, fields["role"])
	folderResponse(w, http.StatusOK, result, err)
}

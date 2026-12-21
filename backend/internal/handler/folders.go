package handler

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/service"
)

type folders struct {
	service *service.Folders
}

func (h folders) routes(r chi.Router) {
	r.Get("/folders", h.children)
	r.Get("/folders/contents", h.contents)
	r.Post("/folders", h.create)
	r.Patch("/folders/{id}", h.rename)
	r.Post("/folders/{id}/move", h.move)
}

func (h folders) children(w http.ResponseWriter, r *http.Request) {
	query, page, err := listQuery(r, "parent_id")
	if err != nil {
		writeError(w, err)
		return
	}
	parent, err := folderID(queryValue(query, "parent_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Children(r.Context(), profile.UserID, parent, page)
	folderResponse(w, http.StatusOK, result, err)
}

func (h folders) contents(w http.ResponseWriter, r *http.Request) {
	query, page, err := listQuery(r, "folder_id", "sort", "file_type", "storage", "priority")
	if err != nil {
		writeError(w, err)
		return
	}
	id, err := folderID(queryValue(query, "folder_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	sort, disk, priority := query.Get("sort"), query.Get("storage"), query.Get("priority")
	if (sort != "" && sort != "name" && sort != "date") ||
		(disk != "" && disk != "SSD" && disk != "HDD") ||
		(priority != "" && priority != "low" && priority != "medium" && priority != "high") {
		writeError(w, service.ErrInvalidInput)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Contents(r.Context(), profile.UserID, id, page, model.FolderFilter{
		ByDate: sort == "date", FileType: queryValue(query, "file_type"),
		Storage: queryValue(query, "storage"), Priority: queryValue(query, "priority"),
	})
	folderResponse(w, http.StatusOK, result, err)
}

func (h folders) create(w http.ResponseWriter, r *http.Request) {
	fields, err := httpx.ReadNullableStrings(w, r, "parent_id", []string{"parent_id", "name"})
	if err != nil {
		writeError(w, err)
		return
	}
	parent, err := folderID(fields["parent_id"])
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	folder, err := h.service.Create(r.Context(), profile.UserID, parent, *fields["name"])
	folderResponse(w, http.StatusCreated, folder, err)
}

func (h folders) rename(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil {
		writeError(w, err)
		return
	}
	fields, err := httpx.ReadStrings(w, r, "name")
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	folder, err := h.service.Rename(r.Context(), profile.UserID, *id, fields["name"])
	folderResponse(w, http.StatusOK, folder, err)
}

func (h folders) move(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil {
		writeError(w, err)
		return
	}
	fields, err := httpx.ReadNullableStrings(w, r, "parent_id", []string{"parent_id"})
	if err != nil {
		writeError(w, err)
		return
	}
	parent, err := folderID(fields["parent_id"])
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	folder, err := h.service.Move(r.Context(), profile.UserID, *id, parent)
	folderResponse(w, http.StatusOK, folder, err)
}

func folderResponse(w http.ResponseWriter, status int, result any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	httpx.Data(w, status, result)
}

func folderID(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	id, err := uuid.Parse(*raw)
	if err != nil || len(*raw) != 36 {
		return nil, service.ErrInvalidInput
	}
	canonical := id.String()
	return &canonical, nil
}

func queryValue(query url.Values, key string) *string {
	if !query.Has(key) {
		return nil
	}
	value := query.Get(key)
	return &value
}

func listQuery(r *http.Request, keys ...string) (url.Values, int64, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, 0, service.ErrInvalidInput
	}
	for key, values := range query {
		allowed := key == "page"
		for _, candidate := range keys {
			allowed = allowed || key == candidate
		}
		if !allowed || len(values) != 1 {
			return nil, 0, service.ErrInvalidInput
		}
		value := values[0]
		if key == "q" {
			value = strings.TrimSpace(value)
		}
		if strings.TrimSpace(value) == "" || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return nil, 0, service.ErrInvalidInput
		}
	}
	if !query.Has("page") {
		return query, 1, nil
	}
	raw := query.Get("page")
	page, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || page < 1 || page > math.MaxInt64/model.PageSize+1 || raw[0] == '+' {
		return nil, 0, service.ErrInvalidInput
	}
	return query, page, nil
}

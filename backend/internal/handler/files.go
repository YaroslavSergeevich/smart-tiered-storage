package handler

import (
	"context"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/service"
)

type files struct {
	service *service.Files
}

func (h files) routes(r chi.Router) {
	r.Get("/files/search", h.search)
	r.Get("/files/{id}", h.properties)
	r.Patch("/files/{id}", h.update)
	r.Post("/files/{id}/move", h.move)
}

func (h files) search(w http.ResponseWriter, r *http.Request) {
	query, page, err := listQuery(r, "q", "sort")
	if err != nil {
		writeError(w, err)
		return
	}
	sort := query.Get("sort")
	if sort != "" && sort != "name" && sort != "date" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Search(r.Context(), profile.UserID, query.Get("q"), sort == "date", page)
	folderResponse(w, http.StatusOK, result, err)
}

func (h files) properties(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Properties(r.Context(), profile.UserID, *id)
	folderResponse(w, http.StatusOK, result, err)
}

func (h files) update(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil {
		writeError(w, err)
		return
	}
	fields, err := httpx.ReadNullableStrings(w, r, "", nil, "name", "priority")
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Update(r.Context(), profile.UserID, *id, fields["name"], fields["priority"])
	folderResponse(w, http.StatusOK, result, err)
}

func (h files) move(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil {
		writeError(w, err)
		return
	}
	fields, err := httpx.ReadNullableStrings(w, r, "folder_id", []string{"folder_id"})
	if err != nil {
		writeError(w, err)
		return
	}
	destination, err := folderID(fields["folder_id"])
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Move(r.Context(), profile.UserID, *id, destination)
	folderResponse(w, http.StatusOK, result, err)
}

func (h files) download(w http.ResponseWriter, r *http.Request) {
	rawID := chi.URLParam(r, "id")
	id, err := folderID(&rawID)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	ctx := r.Context()
	file, body, err := h.service.OpenDownload(ctx, profile.UserID, *id)
	if err != nil {
		writeError(w, err)
		return
	}
	defer body.Close()

	w.Header().Set("Content-Length", strconv.FormatInt(file.Size, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	written, err := io.Copy(w, body)
	if err != nil || written != file.Size || ctx.Err() != nil || http.NewResponseController(w).Flush() != nil {
		panic(http.ErrAbortHandler)
	}
	// После полной отправки прокси может завершить запрос раньше транзакции журнала.
	if err := h.service.MarkUsed(context.WithoutCancel(ctx), profile.UserID, file.File); err != nil {
		log.Print("не удалось записать событие скачивания")
	}
}

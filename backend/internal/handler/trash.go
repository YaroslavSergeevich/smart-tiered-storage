package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/service"
)

type trash struct {
	service *service.Trash
}

const trashJSONLimit = 1 << 20

func (h trash) routes(r chi.Router) {
	r.Delete("/folders/{id}", h.deleteFolder)
	r.Delete("/files/{id}", h.deleteFile)
	r.Get("/trash", h.contents)
	r.Post("/trash/files", h.deleteFiles)
	r.Post("/trash/{kind}/{id}/restore", h.restore)
	r.Delete("/trash", h.empty)
}

func (h trash) deleteFolder(w http.ResponseWriter, r *http.Request) {
	raw := chi.URLParam(r, "id")
	id, err := folderID(&raw)
	if err == nil {
		profile, _ := middleware.Profile(r)
		err = h.service.DeleteFolder(r.Context(), profile.UserID, *id)
	}
	trashDeleted(w, err)
}

func (h trash) deleteFile(w http.ResponseWriter, r *http.Request) {
	raw := chi.URLParam(r, "id")
	id, err := folderID(&raw)
	if err == nil {
		profile, _ := middleware.Profile(r)
		err = h.service.DeleteFiles(r.Context(), profile.UserID, nil, []string{*id}, false)
	}
	trashDeleted(w, err)
}

func (h trash) deleteFiles(w http.ResponseWriter, r *http.Request) {
	fields, err := httpx.ReadFields(w, r, trashJSONLimit, []string{"folder_id", "file_ids"})
	if err != nil {
		writeError(w, err)
		return
	}
	var parent *string
	var rawIDs []string
	if json.Unmarshal(fields["folder_id"], &parent) != nil ||
		json.Unmarshal(fields["file_ids"], &rawIDs) != nil || len(rawIDs) == 0 {
		writeError(w, httpx.ErrJSON)
		return
	}
	parent, err = folderID(parent)
	if err != nil {
		writeError(w, err)
		return
	}
	seen := make(map[string]bool, len(rawIDs))
	for index, raw := range rawIDs {
		id, err := folderID(&raw)
		if err != nil || seen[*id] {
			writeError(w, service.ErrInvalidInput)
			return
		}
		seen[*id] = true
		rawIDs[index] = *id
	}
	profile, _ := middleware.Profile(r)
	trashDeleted(w, h.service.DeleteFiles(r.Context(), profile.UserID, parent, rawIDs, true))
}

func (h trash) contents(w http.ResponseWriter, r *http.Request) {
	_, page, err := listQuery(r)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Contents(r.Context(), profile.UserID, page)
	folderResponse(w, http.StatusOK, result, err)
}

func (h trash) restore(w http.ResponseWriter, r *http.Request) {
	raw := chi.URLParam(r, "id")
	id, err := folderID(&raw)
	kind := chi.URLParam(r, "kind")
	if err != nil || (kind != "folders" && kind != "files") {
		writeError(w, service.ErrInvalidInput)
		return
	}
	renames, err := restoreRenames(w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Restore(r.Context(), profile.UserID, kind[:len(kind)-1], *id, renames)
	var conflicts *service.RestoreConflicts
	if errors.As(err, &conflicts) {
		httpx.Conflict(w, conflicts.Error(), conflicts.Items)
		return
	}
	folderResponse(w, http.StatusOK, result, err)
}

func restoreRenames(w http.ResponseWriter, r *http.Request) ([]model.ItemName, error) {
	if r.ContentLength == 0 {
		return nil, nil
	}
	fields, err := httpx.ReadFields(w, r, trashJSONLimit, nil, "renames")
	if err != nil || fields["renames"] == nil {
		return nil, err
	}
	var entries []json.RawMessage
	if json.Unmarshal(fields["renames"], &entries) != nil || entries == nil {
		return nil, httpx.ErrJSON
	}
	renames := make([]model.ItemName, 0, len(entries))
	for _, entry := range entries {
		row, err := httpx.ReadStringFields(bytes.NewReader(entry), "", []string{"kind", "id", "name"})
		if err != nil {
			return nil, err
		}
		kind := row["kind"]
		id, err := folderID(row["id"])
		if err != nil || (*kind != "file" && *kind != "folder") {
			return nil, service.ErrInvalidInput
		}
		renames = append(renames, model.ItemName{Kind: *kind, ID: *id, Name: *row["name"]})
	}
	return renames, nil
}

func (h trash) empty(w http.ResponseWriter, r *http.Request) {
	profile, _ := middleware.Profile(r)
	trashDeleted(w, h.service.Empty(r.Context(), profile.UserID))
}

func trashDeleted(w http.ResponseWriter, err error) {
	if errors.Is(err, service.ErrStaleSelection) {
		httpx.Error(w, http.StatusConflict, "STALE_STATE", err.Error())
	} else if err != nil {
		writeError(w, err)
	} else {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}

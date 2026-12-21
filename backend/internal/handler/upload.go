package handler

import (
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/service"
)

var uploadFields = []string{"name", "size_bytes", "folder_id", "hash"}

type uploads struct {
	service *service.Uploads
}

func (h uploads) check(w http.ResponseWriter, r *http.Request) {
	fields, err := httpx.ReadNullableStrings(w, r, "folder_id", uploadFields)
	if err != nil {
		writeError(w, err)
		return
	}
	meta, err := uploadMetadata(fields)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Check(r.Context(), profile.UserID, meta)
	status := http.StatusOK
	if _, duplicate := result.(service.UploadedFile); duplicate {
		status = http.StatusCreated
	}
	folderResponse(w, status, result, err)
}

func (h uploads) receive(w http.ResponseWriter, r *http.Request) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	boundary := params["boundary"]
	if err != nil || mediaType != "multipart/form-data" || boundary == "" || len(boundary) > 70 {
		writeError(w, service.ErrInvalidInput)
		return
	}
	// Сначала разрешаем только служебные данные, затем добавляем точный размер файла.
	const overhead = 64 << 10
	body := &io.LimitedReader{R: r.Body, N: overhead + 1}
	reader := multipart.NewReader(body, boundary)
	metadata, err := reader.NextRawPart()
	if err != nil || metadata.FormName() != "metadata" || metadata.Header.Get("Content-Transfer-Encoding") != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	fields, err := httpx.ReadStringFields(metadata, "folder_id", uploadFields, "storage", "priority")
	if err != nil {
		writeError(w, err)
		return
	}
	meta, err := uploadMetadata(fields)
	if err != nil {
		writeError(w, err)
		return
	}
	body.N += min(meta.Size, math.MaxInt64-overhead-1)
	file, err := reader.NextRawPart()
	if err != nil || file.FormName() != "file" || file.Header.Get("Content-Transfer-Encoding") != "" {
		writeError(w, service.ErrInvalidInput)
		return
	}
	finish := func() error {
		if _, err := reader.NextRawPart(); err != io.EOF {
			return service.ErrInvalidInput
		}
		if _, err := io.Copy(io.Discard, body); err != nil || body.N == 0 {
			return service.ErrInvalidInput
		}
		return nil
	}
	profile, _ := middleware.Profile(r)
	result, err := h.service.Upload(r.Context(), profile.UserID, meta, file, finish)
	folderResponse(w, http.StatusCreated, result, err)
}

func uploadMetadata(fields map[string]*string) (service.UploadMetadata, error) {
	folder, err := folderID(fields["folder_id"])
	if err != nil {
		return service.UploadMetadata{}, err
	}
	rawSize := *fields["size_bytes"]
	size, err := strconv.ParseInt(rawSize, 10, 64)
	if err != nil || strings.Trim(rawSize, "0123456789") != "" {
		return service.UploadMetadata{}, service.ErrInvalidInput
	}
	meta := service.UploadMetadata{Name: *fields["name"], Hash: *fields["hash"], Size: size,
		FolderID: folder, Storage: "HDD", Priority: "low"}
	if value := fields["storage"]; value != nil {
		meta.Storage = *value
	}
	if value := fields["priority"]; value != nil {
		meta.Priority = *value
	}
	if (meta.Storage != "SSD" && meta.Storage != "HDD") ||
		(meta.Priority != "low" && meta.Priority != "medium" && meta.Priority != "high") {
		return service.UploadMetadata{}, service.ErrInvalidInput
	}
	return meta, nil
}

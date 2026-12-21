package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/middleware"
	"smart-tiered-storage/backend/internal/service"
	"smart-tiered-storage/internal/storage"
)

type accounts struct {
	service *service.Accounts
	tokens  auth.Session
}

func Routes(r chi.Router, accountService *service.Accounts, folderService *service.Folders, uploadService *service.Uploads,
	fileService *service.Files, trashService *service.Trash, tokens auth.Session, timeout, checkTimeout, uploadTimeout, downloadTimeout time.Duration) {
	h := accounts{service: accountService, tokens: tokens}
	r.Group(func(r chi.Router) {
		r.Use(requestTimeout(timeout))
		r.Post("/auth/register", h.register)
		r.Post("/auth/login", h.login)
		r.Group(func(r chi.Router) {
			r.Use(middleware.Session(tokens, accountService))
			r.Post("/auth/logout", h.logout)
			r.Get("/profile", h.profile)
			r.Patch("/profile", h.rename)
			r.Get("/statistics", h.statistics)
			folders{service: folderService}.routes(r)
			files{service: fileService}.routes(r)
			trash{service: trashService}.routes(r)
			r.Route("/admin", func(r chi.Router) {
				r.Use(middleware.Admin)
				r.Get("/users", h.users)
				r.Patch("/users/{id}/role", h.changeRole)
				r.Get("/settings", h.settings)
				r.Put("/settings", h.updateSettings)
				r.Post("/migrations", h.requestMigration)
				r.Get("/action-log", h.actionLog)
			})
		})
	})
	transfer := uploads{service: uploadService}
	session := middleware.Session(tokens, accountService)
	disks := files{service: fileService}
	r.With(requestTimeout(checkTimeout), session, middleware.Admin).Get("/admin/storages", disks.storages)
	r.With(requestTimeout(checkTimeout), session, middleware.Admin).Patch("/admin/storages/{id}", disks.updateStorage)
	r.With(requestTimeout(checkTimeout), session).Post("/files/check", transfer.check)
	r.With(requestTimeout(uploadTimeout), session).Post("/files/upload", transfer.receive)
	r.With(requestTimeout(downloadTimeout), session).Get("/files/{id}/download", files{service: fileService}.download)
}

func requestTimeout(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (h accounts) register(w http.ResponseWriter, r *http.Request) {
	body, err := httpx.ReadStrings(w, r, "login", "password", "display_name")
	if err != nil {
		writeError(w, err)
		return
	}
	profile, err := h.service.Register(r.Context(), body["login"], body["password"], body["display_name"])
	if err != nil {
		writeError(w, err)
		return
	}
	httpx.Data(w, http.StatusCreated, profile)
}

func (h accounts) login(w http.ResponseWriter, r *http.Request) {
	body, err := httpx.ReadStrings(w, r, "login", "password")
	if err != nil {
		writeError(w, err)
		return
	}
	profile, err := h.service.Login(r.Context(), body["login"], body["password"])
	if err != nil {
		writeError(w, err)
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	token, err := h.tokens.Issue(profile.UserID, now)
	if err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, sessionCookie(r, token, now.Add(auth.SessionTTL), int(auth.SessionTTL/time.Second)))
	httpx.Data(w, http.StatusOK, profile)
}

func (h accounts) logout(w http.ResponseWriter, r *http.Request) {
	profile, _ := middleware.Profile(r)
	if err := h.service.Logout(r.Context(), profile.UserID); err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, sessionCookie(r, "", time.Unix(0, 0).UTC(), -1))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (h accounts) profile(w http.ResponseWriter, r *http.Request) {
	profile, _ := middleware.Profile(r)
	httpx.Data(w, http.StatusOK, profile)
}

func (h accounts) rename(w http.ResponseWriter, r *http.Request) {
	body, err := httpx.ReadStrings(w, r, "display_name")
	if err != nil {
		writeError(w, err)
		return
	}
	profile, _ := middleware.Profile(r)
	updated, err := h.service.Rename(r.Context(), profile.UserID, body["display_name"])
	if err != nil {
		writeError(w, err)
		return
	}
	httpx.Data(w, http.StatusOK, updated)
}

func sessionCookie(r *http.Request, value string, expires time.Time, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: middleware.CookieName, Value: value, Path: "/", Expires: expires, MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	}
}

func writeError(w http.ResponseWriter, err error) {
	var invalidSettings *service.InvalidSettings
	switch {
	case errors.Is(err, httpx.ErrJSON), errors.Is(err, service.ErrInvalidInput):
		httpx.Error(w, http.StatusBadRequest, "INVALID_INPUT", "Недопустимые данные")
	case errors.Is(err, service.ErrInvalidCredentials):
		httpx.Error(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Неверный логин или пароль")
	case errors.Is(err, service.ErrUserMissing):
		middleware.RequireSession(w)
	case errors.Is(err, service.ErrForbidden):
		httpx.Error(w, http.StatusForbidden, "FORBIDDEN", "Доступ запрещён")
	case errors.As(err, &invalidSettings):
		httpx.Error(w, http.StatusUnprocessableEntity, "INVALID_SETTINGS", invalidSettings.Message)
	case errors.Is(err, service.ErrDiskMissing):
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Хранилище не найдено")
	case errors.Is(err, service.ErrDiskNameConflict):
		httpx.Error(w, http.StatusConflict, "NAME_CONFLICT", "Хранилище с таким именем уже существует")
	case errors.Is(err, service.ErrUserNotFound):
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Пользователь не найден")
	case errors.Is(err, service.ErrSelfRoleChange):
		httpx.Error(w, http.StatusConflict, "SELF_ROLE_CHANGE", "Нельзя изменить свою роль")
	case errors.Is(err, service.ErrLastAdmin):
		httpx.Error(w, http.StatusConflict, "LAST_ADMIN", "Нельзя понизить последнего администратора")
	case errors.Is(err, service.ErrLoginTaken):
		httpx.Error(w, http.StatusConflict, "LOGIN_TAKEN", "Логин уже занят")
	case errors.Is(err, service.ErrFolderMissing):
		httpx.Error(w, http.StatusNotFound, "FOLDER_NOT_FOUND", "Папка не найдена")
	case errors.Is(err, service.ErrFileMissing):
		httpx.Error(w, http.StatusNotFound, "FILE_NOT_FOUND", "Файл не найден")
	case errors.Is(err, service.ErrNameConflict):
		httpx.Error(w, http.StatusConflict, "NAME_CONFLICT", "Папка с таким именем уже существует")
	case errors.Is(err, service.ErrFileNameConflict):
		httpx.Error(w, http.StatusConflict, "NAME_CONFLICT", "Файл с таким именем уже существует")
	case errors.Is(err, service.ErrFileTooLarge):
		httpx.Error(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "Превышен допустимый размер файла")
	case errors.Is(err, service.ErrHashMismatch):
		httpx.Error(w, http.StatusUnprocessableEntity, "HASH_MISMATCH", "Хеш потока не совпадает")
	case errors.Is(err, storage.ErrStorageDisabled):
		httpx.Error(w, http.StatusConflict, "STORAGE_DISABLED", "Хранилище отключено")
	case errors.Is(err, storage.ErrNoSpace):
		httpx.Error(w, http.StatusConflict, "NO_SPACE", "Недостаточно свободного места")
	case errors.Is(err, storage.ErrStorageUnavailable):
		httpx.Error(w, http.StatusServiceUnavailable, "STORAGE_UNAVAILABLE", "Хранилище недоступно")
	case errors.Is(err, service.ErrInvalidMove):
		httpx.Error(w, http.StatusConflict, "INVALID_MOVE", "Нельзя переместить папку в себя или своего потомка")
	default:
		httpx.InternalError(w)
	}
}

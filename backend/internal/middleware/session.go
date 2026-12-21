package middleware

import (
	"context"
	"errors"
	"net/http"
	"time"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/service"
)

const CookieName = "session"

type profileKey struct{}

func Profile(r *http.Request) (model.Profile, bool) {
	p, ok := r.Context().Value(profileKey{}).(model.Profile)
	return p, ok
}

type Profiles interface {
	Profile(context.Context, string) (model.Profile, error)
}

func Session(tokens auth.Session, profiles Profiles) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookie, err := r.Cookie(CookieName)
			if err != nil {
				RequireSession(w)
				return
			}
			id, err := tokens.UserID(cookie.Value, time.Now())
			switch {
			case errors.Is(err, auth.ErrExpiredSession):
				httpx.Error(w, http.StatusUnauthorized, "SESSION_EXPIRED", "Срок действия сессии истёк")
				return
			case err != nil:
				RequireSession(w)
				return
			}
			profile, err := profiles.Profile(r.Context(), id)
			switch {
			case errors.Is(err, service.ErrUserMissing):
				RequireSession(w)
			case err != nil:
				httpx.InternalError(w)
			default:
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), profileKey{}, profile)))
			}
		})
	}
}

func Admin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		profile, ok := Profile(r)
		if !ok {
			RequireSession(w)
			return
		}
		if profile.Role != "admin" {
			httpx.Error(w, http.StatusForbidden, "FORBIDDEN", "Доступ запрещён")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireSession(w http.ResponseWriter) {
	httpx.Error(w, http.StatusUnauthorized, "SESSION_REQUIRED", "Требуется вход в систему")
}

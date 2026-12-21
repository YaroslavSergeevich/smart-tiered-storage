package service

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
)

var (
	ErrInvalidInput       = errors.New("недопустимые данные")
	ErrInvalidCredentials = errors.New("неверный логин или пароль")
	ErrLoginTaken         = errors.New("логин уже занят")
	ErrUserMissing        = errors.New("нет пользователя сессии")
)

type Accounts struct {
	pool          *pgxpool.Pool
	dummyHash     string
	passwordSlots chan struct{}
}

func NewAccounts(pool *pgxpool.Pool) (*Accounts, error) {
	dummyHash, err := auth.HashPassword("")
	if err != nil {
		return nil, err
	}
	return &Accounts{pool: pool, dummyHash: dummyHash, passwordSlots: make(chan struct{}, 2)}, nil
}

func (s *Accounts) Register(ctx context.Context, login, password, name string) (model.Profile, error) {
	login, name = strings.TrimSpace(login), strings.TrimSpace(name)
	if !validText(login) || !validText(name) || !utf8.ValidString(password) || utf8.RuneCountInString(password) < 4 {
		return model.Profile{}, ErrInvalidInput
	}
	if err := s.acquirePasswordSlot(ctx); err != nil {
		return model.Profile{}, err
	}
	hash, err := auth.HashPassword(password)
	<-s.passwordSlots
	if err != nil {
		return model.Profile{}, err
	}
	var profile model.Profile
	err = repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		profile, err = repository.Register(ctx, tx, login, hash, name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLoginTaken
		}
		if err != nil {
			return err
		}
		return recordAccount(ctx, tx, profile, "user_registered", nil)
	})
	return profile, err
}

func (s *Accounts) Login(ctx context.Context, login, password string) (model.Profile, error) {
	login = strings.TrimSpace(login)
	if !validText(login) || !utf8.ValidString(password) || utf8.RuneCountInString(password) < 4 {
		return model.Profile{}, ErrInvalidCredentials
	}
	profile, hash, err := repository.Credentials(ctx, s.pool, login)
	missing := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !missing {
		return model.Profile{}, err
	}
	if missing {
		hash = s.dummyHash
	}
	if err := s.acquirePasswordSlot(ctx); err != nil {
		return model.Profile{}, err
	}
	verified := auth.VerifyPassword(password, hash)
	<-s.passwordSlots
	if !verified || missing {
		return model.Profile{}, ErrInvalidCredentials
	}

	err = repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		current, currentHash, err := repository.Credentials(ctx, tx, login)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidCredentials
		}
		if err != nil {
			return err
		}
		if current.UserID != profile.UserID || currentHash != hash {
			return ErrInvalidCredentials
		}
		profile = current
		return recordAccount(ctx, tx, profile, "user_login", nil)
	})
	return profile, err
}

func (s *Accounts) Profile(ctx context.Context, id string) (model.Profile, error) {
	return findProfile(ctx, s.pool, id)
}

func (s *Accounts) Rename(ctx context.Context, id, name string) (model.Profile, error) {
	name = strings.TrimSpace(name)
	if !validText(name) {
		return model.Profile{}, ErrInvalidInput
	}
	var updated model.Profile
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := findProfile(ctx, tx, id)
		if err != nil {
			return err
		}
		updated, err = repository.RenameProfile(ctx, tx, id, name)
		if err != nil {
			return err
		}
		return recordAccount(ctx, tx, updated, "profile_updated",
			map[string]any{"old": map[string]any{"display_name": before.DisplayName}, "new": map[string]any{"display_name": name}})
	})
	return updated, err
}

func (s *Accounts) Logout(ctx context.Context, id string) error {
	return repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		profile, err := findProfile(ctx, tx, id)
		if err != nil {
			return err
		}
		return recordAccount(ctx, tx, profile, "user_logout", nil)
	})
}

func (s *Accounts) acquirePasswordSlot(ctx context.Context) error {
	// Argon2id выделяет память на каждую проверку, поэтому ограничиваем число одновременных вызовов.
	select {
	case s.passwordSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func findProfile(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string) (model.Profile, error) {
	profile, err := repository.Profile(ctx, q, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Profile{}, ErrUserMissing
	}
	return profile, err
}

func recordAccount(ctx context.Context, tx pgx.Tx, profile model.Profile, eventType string, details map[string]any) error {
	if details == nil {
		details = make(map[string]any, 2)
	}
	details["result"] = "success"
	details["login"] = profile.Login
	return actionlog.Append(ctx, tx, actionlog.Event{
		ActorType: "user", UserID: &profile.UserID, Type: eventType, Details: details,
	})
}

func validText(value string) bool {
	return value != "" && !strings.ContainsFunc(value, unicode.IsControl)
}

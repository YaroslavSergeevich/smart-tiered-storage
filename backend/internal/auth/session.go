package auth

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const SessionTTL = 24 * time.Hour

var (
	ErrInvalidSession = errors.New("недействительная сессия")
	ErrExpiredSession = errors.New("сессия истекла")
)

type Session struct {
	key []byte
}

func NewSession(secret string) Session {
	return Session{key: []byte(secret)}
}

func (s Session) Issue(userID string, now time.Time) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"user_id": userID,
		"iat":     now.Unix(),
		"exp":     now.Add(SessionTTL).Unix(),
	}).SignedString(s.key)
}

func (s Session) UserID(encoded string, now time.Time) (string, error) {
	// Подпись проверяет библиотека, а временные поля проверяются ниже как целые секунды.
	token, err := jwt.Parse(encoded, func(_ *jwt.Token) (any, error) {
		return s.key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithJSONNumber(), jwt.WithoutClaimsValidation())
	if err != nil || !token.Valid {
		return "", ErrInvalidSession
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || len(claims) != 3 {
		return "", ErrInvalidSession
	}
	id, _ := claims["user_id"].(string)
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || parsed.String() != id {
		return "", ErrInvalidSession
	}
	issued, iatOK := claims["iat"].(json.Number)
	expires, expOK := claims["exp"].(json.Number)
	if !iatOK || !expOK {
		return "", ErrInvalidSession
	}
	iat, iatErr := issued.Int64()
	exp, expErr := expires.Int64()
	if iatErr != nil || expErr != nil || iat <= 0 || iat > now.Unix() ||
		exp <= iat || exp-iat != int64(SessionTTL/time.Second) {
		return "", ErrInvalidSession
	}
	if exp <= now.Unix() {
		return "", ErrExpiredSession
	}
	return id, nil
}

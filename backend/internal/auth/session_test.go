package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestSession(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	const secret = "fixture session signing secret only for testing"
	now := time.Unix(1800000000, 0)
	session := NewSession(secret)
	encoded, err := session.Issue(user, now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(encoded, ".")
	if len(parts) != 3 {
		t.Fatal("ожидались три части JWT")
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	if err != nil || json.Unmarshal(body, &claims) != nil || len(claims) != 3 ||
		claims["user_id"] != user || claims["iat"] != float64(now.Unix()) || claims["exp"] != float64(now.Unix()+86400) {
		t.Fatal("неверный состав полей или срок JWT")
	}
	if id, err := session.UserID(encoded, now.Add(24*time.Hour-time.Second)); err != nil || id != user {
		t.Fatal("действительная сессия отклонена")
	}
	if _, err := session.UserID(encoded, now.Add(24*time.Hour)); !errors.Is(err, ErrExpiredSession) {
		t.Fatal("истечение на границе срока не распознано")
	}
	if _, err := NewSession("other fixture session signing secret").UserID(encoded, now.Add(24*time.Hour)); !errors.Is(err, ErrInvalidSession) {
		t.Fatal("неверная подпись принята или распознана как истечение")
	}

	for _, test := range []struct {
		name   string
		method jwt.SigningMethod
		claims jwt.MapClaims
	}{
		{"неверный алгоритм", jwt.SigningMethodHS384, jwt.MapClaims{"user_id": user, "iat": now.Unix(), "exp": now.Unix() + 86400}},
		{"нет iat", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": user, "exp": now.Unix() + 86400}},
		{"нет exp", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": user, "iat": now.Unix()}},
		{"нет user_id", jwt.SigningMethodHS256, jwt.MapClaims{"iat": now.Unix(), "exp": now.Unix() + 86400}},
		{"роль в JWT", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": user, "iat": now.Unix(), "exp": now.Unix() + 86400, "role": "admin"}},
		{"не UUID", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": "other", "iat": now.Unix(), "exp": now.Unix() + 86400}},
		{"будущее iat", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": user, "iat": now.Unix() + 1, "exp": now.Unix() + 86401}},
		{"неверный срок", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": user, "iat": now.Unix(), "exp": now.Unix() + 86401}},
		{"дробное iat", jwt.SigningMethodHS256, jwt.MapClaims{"user_id": user, "iat": float64(now.Unix()) - 0.5, "exp": now.Unix() + 86400}},
	} {
		t.Run(test.name, func(t *testing.T) {
			token, err := jwt.NewWithClaims(test.method, test.claims).SignedString([]byte(secret))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := session.UserID(token, now); !errors.Is(err, ErrInvalidSession) {
				t.Fatal("недействительный JWT принят")
			}
		})
	}
}

package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	memory      = 64 * 1024
	iterations  = 3
	parallelism = 2
	saltSize    = 16
	keySize     = 32
)

var passwordParameters = fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$", argon2.Version, memory, iterations, parallelism)

func HashPassword(password string) (string, error) {
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, keySize)
	return passwordParameters + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key), nil
}

func VerifyPassword(password, encoded string) bool {
	// Фиксированный набор параметров ограничивает ресурсы при чтении хеша из БД.
	body, ok := strings.CutPrefix(encoded, passwordParameters)
	if !ok {
		return false
	}
	saltText, keyText, ok := strings.Cut(body, "$")
	if !ok || len(saltText) != base64.RawStdEncoding.EncodedLen(saltSize) ||
		len(keyText) != base64.RawStdEncoding.EncodedLen(keySize) {
		return false
	}
	salt, saltErr := base64.RawStdEncoding.Strict().DecodeString(saltText)
	key, keyErr := base64.RawStdEncoding.Strict().DecodeString(keyText)
	if saltErr != nil || keyErr != nil || len(salt) != saltSize || len(key) != keySize {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, keySize)
	return subtle.ConstantTimeCompare(actual, key) == 1
}

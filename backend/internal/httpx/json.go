package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"unicode/utf8"
)

var ErrJSON = errors.New("недопустимое тело JSON")

func Data(w http.ResponseWriter, status int, value any) {
	write(w, status, map[string]any{"data": value})
}

func Error(w http.ResponseWriter, status int, code, message string) {
	write(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func Conflict(w http.ResponseWriter, message string, conflicts any) {
	write(w, http.StatusConflict, map[string]any{"error": map[string]any{
		"code": "NAME_CONFLICT", "message": message, "conflicts": conflicts,
	}})
}

func InternalError(w http.ResponseWriter) {
	log.Print("операция API завершилась внутренней ошибкой")
	Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Внутренняя ошибка сервера")
}

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func ReadStrings(w http.ResponseWriter, r *http.Request, required ...string) (map[string]string, error) {
	values, err := ReadNullableStrings(w, r, "", required)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]string, len(values))
	for key, value := range values {
		fields[key] = *value
	}
	return fields, nil
}

func ReadNullableStrings(w http.ResponseWriter, r *http.Request, nullable string, required []string, optional ...string) (map[string]*string, error) {
	raw, err := ReadFields(w, r, 16<<10, required, optional...)
	return stringFields(raw, nullable, err)
}

func ReadFields(w http.ResponseWriter, r *http.Request, limit int64, required []string, optional ...string) (map[string]json.RawMessage, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, ErrJSON
	}
	return readFields(http.MaxBytesReader(w, r.Body, limit), limit, required, optional...)
}

func ReadStringFields(r io.Reader, nullable string, required []string, optional ...string) (map[string]*string, error) {
	raw, err := readFields(r, 16<<10, required, optional...)
	return stringFields(raw, nullable, err)
}

func stringFields(raw map[string]json.RawMessage, nullable string, err error) (map[string]*string, error) {
	if err != nil {
		return nil, err
	}
	fields := make(map[string]*string, len(raw))
	for key, value := range raw {
		var field *string
		if json.Unmarshal(value, &field) != nil || (field == nil && key != nullable) {
			return nil, ErrJSON
		}
		fields[key] = field
	}
	return fields, nil
}

func readFields(r io.Reader, limit int64, required []string, optional ...string) (map[string]json.RawMessage, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(body)) > limit || !utf8.Valid(body) {
		return nil, ErrJSON
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrJSON
	}

	fields := make(map[string]json.RawMessage, len(required))
	allowed := make(map[string]bool, len(required))
	for _, key := range required {
		allowed[key] = true
	}
	for _, key := range optional {
		allowed[key] = true
	}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || !allowed[key] {
			return nil, ErrJSON
		}
		delete(allowed, key)
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil || !validSurrogates(raw) {
			return nil, ErrJSON
		}
		fields[key] = raw
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return nil, ErrJSON
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, ErrJSON
	}
	for _, key := range required {
		if allowed[key] {
			return nil, ErrJSON
		}
	}
	return fields, nil
}

func validSurrogates(raw []byte) bool {
	// encoding/json заменяет одиночные суррогаты, поэтому проверяем их до принятия строки.
	for i := 0; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		unit, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		switch {
		case unit >= 0xDC00 && unit <= 0xDFFF:
			return false
		case unit >= 0xD800 && unit <= 0xDBFF:
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			next, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if next < 0xDC00 || next > 0xDFFF {
				return false
			}
			i += 6
		}
	}
	return true
}

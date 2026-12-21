//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
)

func TestAccountsIntegration(t *testing.T) {
	dsn := os.Getenv("TASK004_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task004_test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "task004_test" {
		t.Fatal("ожидалась конфигурация отдельной БД task004_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tables int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'").Scan(&tables); err != nil || tables != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	if err := repository.Bootstrap(ctx, pool, config.Config{
		AdminLogin: "administrator", AdminPassword: "fixture admin password", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 1000}, HDD: config.Storage{Capacity: 2000},
	}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("fixture session signing secret only for testing")
	handler := newRouter(accounts, service.NewFolders(pool), nil, nil, service.NewTrash(pool), tokens, config.Config{DBTimeout: 5 * time.Second})
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, code int, errorCode string) {
		t.Helper()
		if w.Code != code || (errorCode != "" && !strings.Contains(w.Body.String(), `"code":"`+errorCode+`"`)) {
			t.Fatalf("ожидался статус %d и код %q, получен статус %d, тело %s", code, errorCode, w.Code, w.Body)
		}
	}
	profile := func(w *httptest.ResponseRecorder) model.Profile {
		t.Helper()
		var result struct{ Data model.Profile }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Data.UserID == "" {
			t.Fatal("некорректный профиль")
		}
		return result.Data
	}
	expect(request("GET", "/profile", "", nil), 401, "SESSION_REQUIRED")
	methodError := request("DELETE", "/profile", "", nil)
	expect(methodError, 405, "METHOD_NOT_ALLOWED")
	if methodError.Header().Get("Allow") != "GET, PATCH" {
		t.Fatal("неверный список методов профиля")
	}
	expect(request("POST", "/auth/logout", "", nil), 401, "SESSION_REQUIRED")
	spec := request("GET", "/openapi.yaml", "", nil)
	expect(spec, 200, "")
	if !strings.Contains(spec.Body.String(), "/auth/register:") {
		t.Fatal("спецификация не содержит регистрацию")
	}
	expect(request("GET", "/ready", "", nil), 200, "")
	for _, body := range []string{
		`{"login":"tester","password":"123","display_name":"Тест"}`,
		`{"login":"tester","password":"1234","display_name":" "}`,
		`{"login":"tester","password":"1234","display_name":"Тест","role":"admin"}`,
		`{"login":"tester","password":"1234","display_name":"Тест","email":"test@example.test"}`,
		`{"login":"tester","password":"1234","display_name":null}`,
		`{"login":"tester","password":"123\uD800","display_name":"Тест"}`,
		`{"login":"tester","password":"123\uDC00","display_name":"Тест"}`,
		`{"login":"tester","login":"other","password":"1234","display_name":"Тест"}`,
		`{"Login":"tester","password":"1234","display_name":"Тест"}`,
		`{"login":"tester","password":"1234","display_name":"Тест"}{}`,
		`{"login":"tester","password":"1234","display_name":"` + strings.Repeat("a", 17<<10) + `"}`,
	} {
		expect(request("POST", "/auth/register", body, nil), 400, "INVALID_INPUT")
	}
	body := `{"login":" tester ","password":"\uD83D\uDE42абв","display_name":" Тест "}`
	results := make(chan *httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- request("POST", "/auth/register", body, nil)
		}()
	}
	wg.Wait()
	close(results)
	var user model.Profile
	for result := range results {
		if result.Code == 201 {
			user = profile(result)
			if result.Header().Get("Set-Cookie") != "" {
				t.Fatal("регистрация выдала cookie")
			}
		} else {
			expect(result, 409, "LOGIN_TAKEN")
		}
	}
	if user.Login != "tester" || user.Role != "user" || user.DisplayName == nil || *user.DisplayName != "Тест" {
		t.Fatal("регистрация вернула неверный профиль")
	}
	wrong := request("POST", "/auth/login", `{"login":"tester","password":"неверный"}`, nil)
	unknown := request("POST", "/auth/login", `{"login":"unknown","password":"неверный"}`, nil)
	expect(wrong, 401, "INVALID_CREDENTIALS")
	expect(unknown, 401, "INVALID_CREDENTIALS")
	if wrong.Body.String() != unknown.Body.String() || wrong.Header().Get("Set-Cookie") != "" {
		t.Fatal("ошибки входа различимы")
	}
	login := request("POST", "/auth/login", `{"login":"tester","password":"🙂абв"}`, nil)
	expect(login, 200, "")
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || profile(login).UserID != user.UserID {
		t.Fatal("вход вернул неверную сессию")
	}
	session := cookies[0]
	if session.Name != "session" || session.Path != "/" || !session.HttpOnly || session.Secure ||
		session.SameSite != http.SameSiteLaxMode || session.MaxAge != 86400 {
		t.Fatal("неверные атрибуты сессии")
	}
	expired, err := tokens.Issue(user.UserID, time.Now().Add(-auth.SessionTTL))
	if err != nil {
		t.Fatal(err)
	}
	expect(request("GET", "/profile", "", &http.Cookie{Name: "session", Value: expired}), 401, "SESSION_EXPIRED")
	missing, err := tokens.Issue("00000000-0000-4000-8000-000000000011", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	expect(request("GET", "/profile", "", &http.Cookie{Name: "session", Value: missing}), 401, "SESSION_REQUIRED")
	expect(request("PATCH", "/profile", `{"display_name":"новое","role":"admin"}`, session), 400, "INVALID_INPUT")
	expect(request("PATCH", "/profile", `{"display_name":"новое","login":"other"}`, session), 400, "INVALID_INPUT")
	expect(request("PATCH", "/profile", `{"display_name":"новое","password":"other"}`, session), 400, "INVALID_INPUT")
	update := request("PATCH", "/profile", `{"display_name":" Новое имя "}`, session)
	expect(update, 200, "")
	changed := profile(update)
	if changed.UserID != user.UserID || changed.Login != user.Login || changed.Role != user.Role ||
		!changed.RegisteredAt.Equal(user.RegisteredAt) || changed.DisplayName == nil || *changed.DisplayName != "Новое имя" {
		t.Fatal("обновление профиля нарушило контракт")
	}
	if _, err := pool.Exec(ctx, "UPDATE users SET role='admin' WHERE user_id = $1", user.UserID); err != nil {
		t.Fatal(err)
	}
	read := request("GET", "/profile", "", session)
	expect(read, 200, "")
	if profile(read).Role != "admin" || read.Header().Get("Set-Cookie") != "" {
		t.Fatal("профиль не получил свежую роль или продлил сессию")
	}

	// Ошибка записи события должна откатывать изменение имени.
	if _, err := pool.Exec(ctx, `ALTER TABLE action_log ADD CONSTRAINT reject_test_name
		CHECK (coalesce(details->'new'->>'display_name', '') <> 'Rollback')`); err != nil {
		t.Fatal(err)
	}
	expect(request("PATCH", "/profile", `{"display_name":"Rollback"}`, session), 500, "INTERNAL_ERROR")
	if current := profile(request("GET", "/profile", "", session)); current.DisplayName == nil || *current.DisplayName != "Новое имя" {
		t.Fatal("ошибка журнала не откатила изменение профиля")
	}
	admin := request("POST", "/auth/login", `{"login":"administrator","password":"fixture admin password"}`, nil)
	expect(admin, 200, "")
	if profile(admin).Role != "admin" {
		t.Fatal("начальный администратор не может войти")
	}
	logout := request("POST", "/auth/logout", "", session)
	expect(logout, 204, "")
	removed := logout.Result().Cookies()
	if len(removed) != 1 || removed[0].Name != session.Name || removed[0].Path != session.Path ||
		removed[0].MaxAge >= 0 || removed[0].Value != "" || logout.Body.Len() != 0 {
		t.Fatal("выход не удалил cookie")
	}

	var total int
	var events []string
	var oldName, newName string
	err = pool.QueryRow(ctx, `SELECT count(*), array_agg(event_type ORDER BY event_type),
		max(details->'old'->>'display_name'), max(details->'new'->>'display_name')
		FROM action_log WHERE actor_type='user' AND user_id=$1 AND file_id IS NULL AND details->>'result'='success'`,
		user.UserID).Scan(&total, &events, &oldName, &newName)
	if err != nil || total != 4 || strings.Join(events, ",") != "profile_updated,user_login,user_logout,user_registered" ||
		oldName != "Тест" || newName != "Новое имя" {
		t.Fatalf("некорректные события пользователя: %v", err)
	}
	var secretEntries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM action_log
		WHERE details::text LIKE '%🙂абв%' OR details::text LIKE '%fixture admin password%' OR details::text LIKE '%argon2id%'`).
		Scan(&secretEntries); err != nil || secretEntries != 0 {
		t.Fatal("журнал содержит пароль или хеш")
	}
}

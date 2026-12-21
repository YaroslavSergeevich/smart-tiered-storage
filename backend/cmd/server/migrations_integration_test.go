//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
)

func TestManualMigrationIntegration(t *testing.T) {
	dsn := os.Getenv("TASK017_HTTP_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task017_http_test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.ParseConfig(dsn)
	if err != nil || db.ConnConfig.Database != "task017_http_test" {
		t.Fatal("ожидалась отдельная БД task017_http_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, db)
	if err != nil {
		t.Fatal("не удалось настроить тестовое соединение")
	}
	defer pool.Close()
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'") != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	cfg := config.Config{
		AdminLogin: "task017-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 1000}, HDD: config.Storage{Capacity: 2000}, DBTimeout: 3 * time.Second,
	}
	if err := repository.Bootstrap(ctx, pool, cfg, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var admin string
	if err := pool.QueryRow(ctx, "SELECT user_id::text FROM users WHERE login = $1", cfg.AdminLogin).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	user := uuid.NewString()
	exec("INSERT INTO users (user_id, login, password_hash, role) VALUES ($1, 'task017-user', 'фикстура', 'user')", user)
	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-017")
	cookies := make(map[string]*http.Cookie, 2)
	for _, id := range []string{admin, user} {
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		cookies[id] = &http.Cookie{Name: "session", Value: value}
	}
	router := newRouter(accounts, nil, nil, nil, nil, tokens, cfg)
	send := func(req *http.Request, id string) *httptest.ResponseRecorder {
		if cookie := cookies[id]; cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		if w.Code != status || (code != "" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`)) {
			t.Fatalf("ожидались %d %s, получены %d %s", status, code, w.Code, w.Body.String())
		}
		return w
	}
	const path = "/api/v1/admin/migrations"
	request := func(id, body string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
		return expect(send(req, id), status, code)
	}
	listener, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("не удалось открыть тестовый слушатель")
	}
	defer listener.Close(context.Background())
	if _, err := listener.Exec(ctx, "LISTEN migration_requested"); err != nil {
		t.Fatal(err)
	}
	waitSignal := func(id string) {
		t.Helper()
		timeout := time.Second
		if id == "" {
			timeout = 100 * time.Millisecond
		}
		wait, done := context.WithTimeout(ctx, timeout)
		defer done()
		notice, err := listener.WaitForNotification(wait)
		if id == "" {
			if notice != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("ожидалось отсутствие уведомления, получено %v %v", notice, err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]string
		if err := json.Unmarshal([]byte(notice.Payload), &payload); err != nil || len(payload) != 2 ||
			notice.Channel != "migration_requested" || payload["reason"] != "manual" || payload["signal_id"] != id {
			t.Fatalf("неверное уведомление: %v", notice)
		}
	}
	const events = "SELECT count(*) FROM action_log WHERE event_type = 'migration_manual_requested'"
	request("", "", 401, "SESSION_REQUIRED")
	request(user, "", 403, "FORBIDDEN")
	request(admin, "{}", 400, "INVALID_INPUT")
	request(admin, " ", 400, "INVALID_INPUT")
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")).WithContext(ctx)
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}
	expect(send(req, admin), 400, "INVALID_INPUT")
	req = httptest.NewRequest(http.MethodPost, path+"?reason=threshold", nil).WithContext(ctx)
	expect(send(req, admin), 400, "INVALID_INPUT")
	waitSignal("")
	if n := count(events); n != 0 {
		t.Fatalf("отклонённые запросы создали %d событий", n)
	}

	lock, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(context.Background())
	if _, err := lock.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool, 2)
	for range 2 {
		response := responseData[map[string]string](t, request(admin, "", 202, ""))
		id := response["signal_id"]
		if uuid.Validate(id) != nil || seen[id] {
			t.Fatalf("некорректный или повторный ID сигнала: %q", id)
		}
		seen[id] = true
		waitSignal(id)
		if n := count(events+` AND actor_type = 'user' AND user_id = $1 AND file_id IS NULL
			AND details->>'signal_id' = $2 AND details->>'result' = 'success'`, admin, id); n != 1 {
			t.Fatalf("ожидалось одно событие A11 для %s, получено %d", id, n)
		}
	}
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	exec(`CREATE FUNCTION task017_refuse_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'отказ фикстуры при COMMIT'; END; $$`)
	exec(`CREATE CONSTRAINT TRIGGER task017_refuse_commit AFTER INSERT ON action_log
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION task017_refuse_commit()`)
	request(admin, "", 500, "INTERNAL_ERROR")
	waitSignal("")
	exec("DROP TRIGGER task017_refuse_commit ON action_log")
	demotion, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer demotion.Rollback(context.Background())
	if _, err := demotion.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := demotion.Exec(ctx, "UPDATE users SET role = 'user' WHERE user_id = $1", admin); err != nil {
		t.Fatal(err)
	}
	// Обычное чтение роли видит ещё admin. Повторная проверка должна дождаться транзакции понижения.
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, path, nil).WithContext(ctx)
		response <- send(req, admin)
	}()
	wait, cancelWait := context.WithTimeout(ctx, time.Second)
	defer cancelWait()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
		AND wait_event_type = 'Lock' AND query LIKE 'SELECT role FROM users%FOR SHARE'`) == 0 {
		select {
		case w := <-response:
			t.Fatalf("ответ получен до фиксации понижения: %d %s", w.Code, w.Body.String())
		case <-wait.Done():
			t.Fatal("запрос не начал ждать повторной проверки роли")
		case <-ticker.C:
		}
	}
	if err := demotion.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-response:
		expect(w, 403, "FORBIDDEN")
	case <-ctx.Done():
		t.Fatal("нет ответа после фиксации понижения")
	}
	request(admin, "", 403, "FORBIDDEN")
	waitSignal("")
	if n := count(events); n != 2 {
		t.Fatalf("ожидались только два зафиксированных запроса, получено %d", n)
	}
}

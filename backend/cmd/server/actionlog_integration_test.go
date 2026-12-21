//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
)

func TestActionLogIntegration(t *testing.T) {
	dsn := os.Getenv("TASK018_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task018_test")
	}
	db, err := pgxpool.ParseConfig(dsn)
	if err != nil || db.ConnConfig.Database != "task018_test" {
		t.Fatal("ожидалась отдельная БД task018_test")
	}
	ctx := t.Context()
	pool, err := pgxpool.NewWithConfig(ctx, db)
	if err != nil {
		t.Fatal("не удалось настроить тестовое соединение")
	}
	defer pool.Close()
	number := func(query string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if number("SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'") != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	cfg := config.Config{
		AdminLogin: "task018-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 1000}, HDD: config.Storage{Capacity: 2000},
		DBTimeout: 3 * time.Second,
	}
	if err := repository.Bootstrap(ctx, pool, cfg, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	var admin string
	if err := pool.QueryRow(ctx, "SELECT user_id::text FROM users WHERE role = 'admin'").Scan(&admin); err != nil {
		t.Fatal(err)
	}
	const owner = "10000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `INSERT INTO users (user_id, login, display_name, password_hash, role)
		VALUES ('`+owner+`', 'owner', 'Владелец отчёта', 'фикстура', 'user');
		INSERT INTO action_log (action_id, actor_type, user_id, event_type, details, occurred_at)
		SELECT md5(i::text)::uuid, 'user', '`+owner+`', 'file_deleted',
			'{"result":"success","file_name":"Архив 100%.pdf"}'::jsonb, '2026-12-21T10:00:00Z'
			FROM generate_series(1, 51) i;
		INSERT INTO action_log (action_id, actor_type, user_id, event_type, details, occurred_at)
		VALUES (gen_random_uuid(), 'user', '`+owner+`', 'file_renamed',
			'{"result":"success","file_name":"Новое.pdf","old":{"name":"Прежнее.pdf"}}', '2026-12-21T10:30:00Z');
		INSERT INTO action_log (action_id, actor_type, event_type, details, occurred_at)
		SELECT gen_random_uuid(), 'system', 'object_migrated', jsonb_build_object(
			'result', 'success', 'owner_id', '`+owner+`', 'file_names', ARRAY['Отчёт.pdf', 'Копия.pdf'],
			'source_storage', s.storage_id, 'target_storage', h.storage_id, 'affected_rows', 2
		), '2026-12-21T11:00:00Z' FROM storages s CROSS JOIN storages h WHERE s.type = 'SSD' AND h.type = 'HDD'`); err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-018")
	router := newRouter(accounts, nil, nil, nil, nil, tokens, cfg)
	get := func(id, query string, status int) model.Page[model.ActionLogEntry] {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/action-log"+query, nil).WithContext(ctx)
		if id != "" {
			token, err := tokens.Issue(id, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(&http.Cookie{Name: "session", Value: token})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s: ожидался статус %d, получен %d: %s", query, status, response.Code, response.Body.String())
		}
		var envelope struct {
			Data model.Page[model.ActionLogEntry]
		}
		if status == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
		}
		return envelope.Data
	}
	get("", "", 401)
	get(owner, "", 403)
	for _, query := range []string{"?page=0", "?page=184467440737095518", "?page=1&page=2", "?from=2026-12-21",
		"?from=2026-12-22T00:00:00Z&to=2026-12-21T00:00:00Z", "?user_id=invalid", "?actor_type=admin",
		"?result=invalid", "?storage=invalid", "?event_type=invalid", "?sort=invalid"} {
		get(admin, query, 400)
	}
	filtered := "?event_type=file_deleted&q=%25"
	first := get(admin, filtered, 200)
	second := get(admin, filtered+"&page=2", 200)
	last := get(admin, filtered+"&page=3", 200)
	if first.Total != 51 || first.PageSize != 50 || len(first.Items) != 50 || len(second.Items) != 1 ||
		last.Total != 51 || last.Items == nil || len(last.Items) != 0 {
		t.Fatal("неверная пагинация после фильтрации")
	}
	order := append(first.Items, second.Items...)
	for i := 1; i < len(order); i++ {
		if order[i-1].ActionID >= order[i].ActionID || order[i].FileID != nil {
			t.Fatal("нарушен порядок по ID при равном времени или утрачен снимок удалённого файла")
		}
	}
	window := "&from=2026-12-21T11:00:00Z&to=2026-12-21T12:00:00Z"
	combined := "?actor_type=system&event_type=object_migrated&result=success&user_id=" + owner + window
	for _, storage := range []string{"SSD", "HDD"} {
		page := get(admin, combined+"&storage="+storage+"&q="+
			"%D0%9E%D0%A2%D0%A7%D0%81%D0%A2", 200)
		if len(page.Items) != 1 {
			t.Fatalf("перенос не найден по диску %s и имени файла", storage)
		}
		entry := page.Items[0]
		if entry.UserID != nil || entry.OwnerID == nil || *entry.OwnerID != owner || entry.OwnerDisplayName == nil ||
			entry.SourceStorage == nil || *entry.SourceStorage != "SSD" || entry.TargetStorage == nil || *entry.TargetStorage != "HDD" {
			t.Fatalf("неверные сведения о переносе: %+v", entry)
		}
	}
	if get(admin, combined+"&q=OWNER", 200).Total != 1 ||
		get(admin, "?q=%D0%9F%D1%80%D0%B5%D0%B6%D0%BD%D0%B5%D0%B5", 200).Total != 1 ||
		get(admin, "?actor_type=system&to=2026-12-21T11:00:00Z", 200).Total != 0 ||
		get(admin, "?result=skipped", 200).Total != 0 {
		t.Fatal("неверный поиск по пользователю, прежнему имени файла, границе времени или результату")
	}
	if number("SELECT count(*) FROM action_log") != 53 || get(admin, "", 200).Items[0].EventType != "object_migrated" {
		t.Fatal("выдача имеет неверный порядок или чтение добавило запись в журнал")
	}
}

//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
)

func TestUsersIntegration(t *testing.T) {
	dsn := os.Getenv("TASK014_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task014_test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	db, err := pgxpool.ParseConfig(dsn)
	if err != nil || db.ConnConfig.Database != "task014_test" {
		t.Fatal("ожидалась отдельная БД task014_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, db)
	if err != nil {
		t.Fatal(err)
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
		AdminLogin: "task014-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 1000}, HDD: config.Storage{Capacity: 2000}, DBTimeout: 10 * time.Second,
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
	owner, other, empty := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO users (user_id,login,display_name,password_hash,role,registered_at) VALUES
		($1,'rank-fixture-a','Ёлка %_','фикстура','user',now()-interval '1 day'),
		($2,'rank-fixture-b','Арбуз','фикстура','user',now()),
		($3,'empty-fixture',NULL,'фикстура','user',now())`, owner, other, empty)
	exec(`INSERT INTO users (user_id,login,password_hash,role)
		SELECT gen_random_uuid(), 'task014-fixture-'||n, 'фикстура', 'user' FROM generate_series(1,17) n`)
	object := uuid.NewString()
	exec(`INSERT INTO files (file_id,creator_id,object_id,name,size_bytes,hash,storage_id,priority,is_deleted,deleted_at)
		SELECT gen_random_uuid(), $1, $2, f.name, 9007199254740993, repeat('0',64), storage_id,
			f.priority, f.is_deleted, CASE WHEN f.is_deleted THEN now() END
		FROM storages CROSS JOIN (VALUES ('X','low',false),('Копия X','high',true)) f(name,priority,is_deleted) WHERE type='HDD'`, owner, object)
	exec(`INSERT INTO files (file_id,creator_id,object_id,name,size_bytes,hash,storage_id,priority)
		SELECT gen_random_uuid(), $1, gen_random_uuid(), 'Y', 9007199254740993, repeat('0',64), storage_id, 'medium'
		FROM storages WHERE type='SSD'`, owner)
	exec(`INSERT INTO files (file_id,creator_id,object_id,name,size_bytes,hash,storage_id)
		SELECT gen_random_uuid(), $1, gen_random_uuid(), 'Чужой', 100, repeat('0',64), storage_id
		FROM storages WHERE type='SSD'`, other)
	exec("INSERT INTO orphan_objects (storage_id,object_id) SELECT storage_id,gen_random_uuid() FROM storages")

	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-014")
	cookies := make(map[string]*http.Cookie)
	for _, id := range []string{admin, owner, other, empty} {
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		cookies[id] = &http.Cookie{Name: "session", Value: value}
	}
	router := newRouter(accounts, nil, nil, nil, nil, tokens, cfg)
	request := func(method, path, body, who string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if cookie := cookies[who]; cookie != nil {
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
	get := func(path, who string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		return expect(request(http.MethodGet, path, "", who), status, code)
	}
	patch := func(who, target, body string) *httptest.ResponseRecorder {
		return request(http.MethodPatch, "/admin/users/"+target+"/role", body, who)
	}

	get("/statistics", "", 401, "SESSION_REQUIRED")
	get("/statistics?user_id="+other, owner, 400, "INVALID_INPUT")
	const size = "9007199254740993"
	stats := responseData[model.Statistics](t, get("/statistics", owner, 200, ""))
	want := model.Statistics{
		FileCount: 3, TotalBytes: "27021597764222979", UsedBytes: "18014398509481986",
		ByStorage: map[string]string{"SSD": size, "HDD": size}, ByPriority: map[string]string{"low": "0", "medium": size, "high": size},
	}
	if !reflect.DeepEqual(stats, want) {
		t.Fatalf("неверная статистика владельца, получено %+v", stats)
	}
	zero := responseData[model.Statistics](t, get("/statistics", empty, 200, ""))
	wantZero := model.Statistics{
		TotalBytes: "0", UsedBytes: "0",
		ByStorage: map[string]string{"SSD": "0", "HDD": "0"}, ByPriority: map[string]string{"low": "0", "medium": "0", "high": "0"},
	}
	if !reflect.DeepEqual(zero, wantZero) {
		t.Fatalf("неверная статистика пустого пользователя, получено %+v", zero)
	}

	get("/admin/users", "", 401, "SESSION_REQUIRED")
	get("/admin/users", owner, 403, "FORBIDDEN")
	first := responseData[model.UserPage](t, get("/admin/users", admin, 200, ""))
	second := responseData[model.UserPage](t, get("/admin/users?page=2", admin, 200, ""))
	beyond := responseData[model.UserPage](t, get("/admin/users?page=3", admin, 200, ""))
	seen := make(map[string]bool)
	for _, user := range append(first.Items, second.Items...) {
		seen[user.UserID] = true
	}
	if len(first.Items) != 20 || len(second.Items) != 1 || len(seen) != 21 ||
		first.Total != 21 || first.UsersTotal != 21 || first.PageSize != 20 || first.Number != 1 ||
		second.Total != 21 || second.Number != 2 || beyond.Total != 21 || beyond.Items == nil || len(beyond.Items) != 0 {
		t.Fatalf("неверная пагинация, страниц: %d, %d, %d; уникальных: %d", len(first.Items), len(second.Items), len(beyond.Items), len(seen))
	}
	for path, expected := range map[string]string{
		"?q=%D1%91%D0%9B%D0%9A": owner, "?q=FIXTURE-B": other, "?q=%25_": owner, "?role=admin": admin,
	} {
		page := responseData[model.UserPage](t, get("/admin/users"+path, admin, 200, ""))
		if len(page.Items) != 1 || page.Items[0].UserID != expected || page.Total != 1 || page.UsersTotal != 21 {
			t.Fatalf("неверный результат фильтра %s, получено %+v", path, page)
		}
	}
	notFound := responseData[model.UserPage](t, get("/admin/users?q=absent-term", admin, 200, ""))
	if notFound.Total != 0 || notFound.UsersTotal != 21 || notFound.Items == nil || len(notFound.Items) != 0 {
		t.Fatalf("неверный пустой ответ, получено %+v", notFound)
	}
	for sort, firstID := range map[string]string{
		"registered_desc": other, "used_asc": other, "used_desc": owner, "display_name_asc": other,
		"display_name_desc": owner, "login_asc": owner, "login_desc": other,
	} {
		page := responseData[model.UserPage](t, get("/admin/users?q=rank-fixture&sort="+sort, admin, 200, ""))
		if len(page.Items) != 2 || page.Items[0].UserID != firstID {
			t.Fatalf("неверная сортировка %s, получено %+v", sort, page.Items)
		}
	}
	for _, suffix := range []string{"?sort=role", "?role=guest", "?page=0", "?page=1&page=2", "?unknown=yes"} {
		get("/admin/users"+suffix, admin, 400, "INVALID_INPUT")
	}
	if count("SELECT count(*) FROM action_log") != 0 {
		t.Fatal("чтение списков и статистики добавило записи журнала")
	}

	expect(patch(owner, other, `{"role":"admin"}`), 403, "FORBIDDEN")
	expect(patch(admin, admin, `{"role":"user"}`), 409, "SELF_ROLE_CHANGE")
	expect(patch(admin, uuid.NewString(), `{"role":"admin"}`), 404, "NOT_FOUND")
	expect(patch(admin, owner, `{"role":"guest"}`), 400, "INVALID_INPUT")
	expect(patch(admin, owner, `{"role":"admin","password":"fixture"}`), 400, "INVALID_INPUT")
	if count("SELECT count(*) FROM users WHERE role='admin'") != 1 || count("SELECT count(*) FROM action_log") != 0 {
		t.Fatal("отклонённые операции изменили роли или журнал")
	}
	promotion := responseData[model.User](t, expect(patch(admin, owner, `{"role":"admin"}`), 200, ""))
	if promotion.UserID != owner || promotion.Role != "admin" || promotion.UsedBytes != want.UsedBytes {
		t.Fatalf("неверный ответ о повышении, получено %+v", promotion)
	}
	get("/admin/users", owner, 200, "")
	expect(patch(admin, owner, `{"role":"admin"}`), 200, "")
	if count(`SELECT count(*) FROM action_log WHERE event_type='user_role_changed' AND user_id=$1
		AND actor_type='user' AND file_id IS NULL AND details->>'target_user_id'=$2
		AND details->'old'->>'role'='user' AND details->'new'->>'role'='admin'`, admin, owner) != 1 ||
		count("SELECT count(*) FROM action_log") != 1 {
		t.Fatal("неверный журнал повышения или повторная запись")
	}

	lock, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err := lock.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
		t.Fatal(err)
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	go func() { results <- patch(admin, owner, `{"role":"user"}`) }()
	go func() { results <- patch(owner, admin, `{"role":"user"}`) }()
	deadline := time.Now().Add(4 * time.Second)
	for count(`SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND classid=0 AND objid=1 AND NOT granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("оба запроса должны пройти предварительную проверку роли и ожидать A5")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := <-results, <-results
	if b.Code == http.StatusOK {
		a, b = b, a
	}
	expect(a, 200, "")
	expect(b, 403, "FORBIDDEN")
	demoted := responseData[model.User](t, a)
	get("/admin/users", demoted.UserID, 403, "FORBIDDEN")
	if count("SELECT count(*) FROM users WHERE role='admin'") != 1 ||
		count("SELECT count(*) FROM action_log WHERE event_type='user_role_changed'") != 2 {
		t.Fatal("встречные понижения изменили обе роли или оставили лишний журнал")
	}
}

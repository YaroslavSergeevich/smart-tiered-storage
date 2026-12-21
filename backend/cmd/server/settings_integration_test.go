//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/storage"
)

func TestSettingsIntegration(t *testing.T) {
	dsn := os.Getenv("TASK015_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task015_test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	db, err := pgxpool.ParseConfig(dsn)
	if err != nil || db.ConnConfig.Database != "task015_test" {
		t.Fatal("ожидалась отдельная БД task015_test")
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
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	if count("SELECT count(*) FROM information_schema.tables WHERE table_schema='public'") != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	cfg := config.Config{
		AdminLogin: "task015-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 100}, HDD: config.Storage{Capacity: 200},
		DBTimeout: 5 * time.Second, MinIOTimeout: time.Second,
	}
	buckets := make(map[string]storage.Bucket)
	for _, tier := range []string{"SSD", "HDD"} {
		endpoint := os.Getenv("TASK015_TEST_" + tier + "_ENDPOINT")
		if endpoint == "" {
			t.Fatalf("требуется адрес изолированного MinIO для %s", tier)
		}
		bucket, err := storage.NewBucket(endpoint, os.Getenv("TASK015_TEST_MINIO_USER"),
			os.Getenv("TASK015_TEST_MINIO_PASSWORD"), "task015-"+uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		buckets[tier] = bucket
	}
	bootstrap := func(db *pgxpool.Pool) {
		t.Helper()
		if err := repository.Bootstrap(ctx, db, cfg, func() error { return buckets["SSD"].Ensure(ctx) }); err != nil {
			t.Fatal(err)
		}
	}
	bootstrap(pool)
	var admin string
	if err := pool.QueryRow(ctx, "SELECT user_id::text FROM users WHERE login=$1", cfg.AdminLogin).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	owner, object := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO users(user_id,login,password_hash,role) VALUES ($1,'task015-owner','фикстура','user')", owner)
	exec(`INSERT INTO files(file_id,creator_id,object_id,name,size_bytes,hash,storage_id,is_deleted,deleted_at)
		SELECT gen_random_uuid(),$1,$2,f.name,80,repeat('0',64),storage_id,f.deleted,
		CASE WHEN f.deleted THEN now() END
		FROM storages CROSS JOIN (VALUES ('X',false),('Копия X',true)) f(name,deleted) WHERE type='SSD'`, owner, object)
	exec("INSERT INTO orphan_objects(storage_id,object_id) SELECT storage_id,gen_random_uuid() FROM storages")

	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-015")
	cookies := make(map[string]string)
	for _, id := range []string{admin, owner} {
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		cookies[id] = value
	}
	routes := func(db *pgxpool.Pool) http.Handler {
		t.Helper()
		accounts, err := service.NewAccounts(db)
		if err != nil {
			t.Fatal(err)
		}
		files := service.NewFiles(db, buckets, cfg.DBTimeout, cfg.MinIOTimeout)
		return newRouter(accounts, nil, nil, files, nil, tokens, cfg)
	}
	router := routes(pool)
	request := func(method, path, body, who string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/admin"+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if token := cookies[who]; token != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: token})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status || (code != "" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`)) {
			t.Fatalf("%s %s: ожидались %d %s, получены %d %s", method, path, status, code, w.Code, w.Body.String())
		}
		return w
	}
	readDisks := func() map[string]model.Disk {
		t.Helper()
		page := responseData[model.Page[model.Disk]](t, request("GET", "/storages", "", admin, 200, ""))
		if page.Total != 2 || len(page.Items) != 2 {
			t.Fatalf("ожидались две строки хранилищ, получено %+v", page)
		}
		result := make(map[string]model.Disk)
		for _, disk := range page.Items {
			result[disk.Type] = disk
		}
		return result
	}
	readSettings := func() map[string]string {
		t.Helper()
		return responseData[map[string]string](t, request("GET", "/settings", "", admin, 200, ""))
	}
	disks := readDisks()
	ssd, hdd := disks["SSD"], disks["HDD"]
	if !ssd.Available || hdd.Available || !hdd.Enabled || hdd.CapacityBytes != "200" || hdd.FreeBytes != "200" ||
		ssd.UsedBytes != "80" || ssd.FreeBytes != "20" || ssd.FillPercent != 80 {
		t.Fatalf("неверная доступность или статистика: %+v", disks)
	}
	for _, endpoint := range []struct{ method, path string }{
		{"GET", "/storages"}, {"PATCH", "/storages/" + ssd.ID}, {"GET", "/settings"}, {"PUT", "/settings"},
	} {
		request(endpoint.method, endpoint.path, "{}", owner, 403, "FORBIDDEN")
		request(endpoint.method, endpoint.path, "{}", "", 401, "SESSION_REQUIRED")
	}
	listener, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("не удалось открыть тестовый слушатель")
	}
	defer listener.Close(context.Background())
	if _, err := listener.Exec(ctx, "LISTEN migration_requested"); err != nil {
		t.Fatal(err)
	}
	signal := func(expect bool) string {
		t.Helper()
		timeout := 100 * time.Millisecond
		if expect {
			timeout = time.Second
		}
		wait, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		notice, err := listener.WaitForNotification(wait)
		if !expect {
			if notice != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("ожидалось отсутствие сигнала, получено %v %v", notice, err)
			}
			return ""
		}
		if err != nil || notice == nil {
			t.Fatalf("ожидался сигнал SSD, получено %v %v", notice, err)
		}
		var payload struct {
			Reason string `json:"reason"`
			ID     string `json:"signal_id"`
		}
		if err := json.Unmarshal([]byte(notice.Payload), &payload); err != nil || payload.Reason != "threshold" || uuid.Validate(payload.ID) != nil {
			t.Fatalf("некорректный сигнал: %v", notice)
		}
		return payload.ID
	}
	patch := func(id, body string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		return request("PATCH", "/storages/"+id, body, admin, status, code)
	}
	for _, body := range []string{`{"type":"HDD"}`, `{"capacity_bytes":90}`, `{"is_enabled":null}`,
		`{"name":"A","name":"B"}`, `{}`} {
		patch(ssd.ID, body, 400, "INVALID_INPUT")
	}
	for _, body := range []string{`{"capacity_bytes":"0"}`, `{"capacity_bytes":"79"}`, `{"capacity_bytes":"9223372036854775808"}`,
		`{"fill_threshold_percent":0}`, `{"fill_threshold_percent":101}`, `{"name":"   "}`} {
		patch(ssd.ID, body, 422, "INVALID_SETTINGS")
	}
	patch(ssd.ID, `{"name":"HDD"}`, 409, "NAME_CONFLICT")
	patch(uuid.NewString(), `{"name":"Не существует"}`, 404, "NOT_FOUND")
	if !reflect.DeepEqual(disks, readDisks()) || count("SELECT count(*) FROM action_log") != 0 {
		t.Fatal("отклонённые операции изменили состояние")
	}
	patch(ssd.ID, `{"fill_threshold_percent":80}`, 200, "")
	signal(false)
	patch(ssd.ID, `{"fill_threshold_percent":79}`, 200, "")
	first := signal(true)
	patch(ssd.ID, `{"fill_threshold_percent":79,"name":"Быстрый","is_enabled":false}`, 200, "")
	patch(hdd.ID, `{"fill_threshold_percent":1}`, 200, "")
	signal(false)
	patch(ssd.ID, `{"capacity_bytes":"80"}`, 200, "")
	if first == signal(true) {
		t.Fatal("сигналы должны иметь разные идентификаторы")
	}
	patch(ssd.ID, `{"fill_threshold_percent":100}`, 200, "")
	signal(false)
	beforeHuge := readDisks()["SSD"]
	if !beforeHuge.Available || beforeHuge.Enabled || beforeHuge.FreeBytes != "0" || beforeHuge.FillPercent != 100 {
		t.Fatalf("ёмкость ровно used или независимость enabled нарушены: %+v", beforeHuge)
	}
	patch(ssd.ID, `{"capacity_bytes":"9223372036854775807"}`, 200, "")
	exec("UPDATE files SET size_bytes=9007199254740993 WHERE object_id=$1", object)
	precise := readDisks()["SSD"]
	if precise.UsedBytes != "9007199254740993" || precise.FreeBytes != "9214364837600034814" ||
		count("SELECT count(*) FROM action_log WHERE event_type='storage_updated' AND user_id=$1 AND details->>'storage_id'=$2", admin, ssd.ID) != 5 {
		t.Fatalf("потеря точности или неверный журнал: %+v", precise)
	}

	initial := readSettings()
	if len(initial) != 10 {
		t.Fatalf("ожидалось десять настроек, получено %+v", initial)
	}
	encode := func(values map[string]string) string {
		t.Helper()
		raw, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	next := maps.Clone(initial)
	next["migration_weight_recency"] = "0.10"
	next["migration_weight_priority"] = "0.20"
	next["migration_weight_size"] = "0.70"
	next["trash_retention_days"] = "31"
	for key, value := range map[string]string{
		"migration_weight_size": "0.6999999999999999", "trash_retention_days": "0",
		"orphan_object_grace_hours": "9999999999999999999", "cleanup_interval_days": "1.5",
		"migration_interval_days": "-1", "max_file_size_bytes": "9223372036854775808",
	} {
		invalid := maps.Clone(next)
		invalid[key] = value
		request("PUT", "/settings", encode(invalid), admin, 422, "INVALID_SETTINGS")
	}
	incomplete := maps.Clone(next)
	delete(incomplete, "cleanup_interval_days")
	request("PUT", "/settings", encode(incomplete), admin, 400, "INVALID_INPUT")
	incomplete["extra"] = "1"
	request("PUT", "/settings", encode(incomplete), admin, 400, "INVALID_INPUT")
	request("PUT", "/settings", strings.TrimSuffix(encode(next), "}")+`,"trash_retention_days":"31"}`, admin, 400, "INVALID_INPUT")
	if !reflect.DeepEqual(initial, readSettings()) || count("SELECT count(*) FROM action_log WHERE event_type='setting_updated'") != 0 {
		t.Fatal("отклонённый набор изменил настройки или журнал")
	}
	want := responseData[map[string]string](t, request("PUT", "/settings", encode(next), admin, 200, ""))
	request("PUT", "/settings", encode(next), admin, 200, "")
	if !reflect.DeepEqual(want, next) || count("SELECT count(*) FROM action_log WHERE event_type='setting_updated'") != 4 ||
		count(`SELECT count(*) FROM action_log WHERE event_type='setting_updated' AND user_id=$1
			AND details->>'key'='trash_retention_days' AND details->>'old'=$2 AND details->>'new'='31'`, admin, initial["trash_retention_days"]) != 1 {
		t.Fatal("неверный снимок, нормализация строк или лишние события")
	}
	restarted, err := pgxpool.NewWithConfig(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	bootstrap(restarted)
	router = routes(restarted)
	snapshot, err := settings.Load(ctx, restarted)
	if err != nil || snapshot.TrashRetention != 31*24*time.Hour ||
		!reflect.DeepEqual(next, readSettings()) || !reflect.DeepEqual(precise, readDisks()["SSD"]) {
		t.Fatal("изменения не сохранены при повторном bootstrap или не видны потребителям")
	}
}

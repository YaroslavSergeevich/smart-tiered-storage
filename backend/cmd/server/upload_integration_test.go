//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
	"smart-tiered-storage/internal/storage"
)

func TestUploadIntegration(t *testing.T) {
	dsn := os.Getenv("TASK008_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task008_test и два изолированных MinIO")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "task008_test" {
		t.Fatal("ожидалась конфигурация отдельной БД task008_test")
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

	var pausedMethod atomic.Value
	pausedMethod.Store("")
	paused := make(chan struct{}, 1)
	var puts, gets, stats atomic.Int64
	bucketName := "task008-" + uuid.NewString()
	access, secret := os.Getenv("TASK008_TEST_MINIO_USER"), os.Getenv("TASK008_TEST_MINIO_PASSWORD")
	makeBucket := func(tier string) (storage.Bucket, *minio.Client) {
		t.Helper()
		endpoint := os.Getenv("TASK008_TEST_" + tier + "_ENDPOINT")
		if endpoint == "" {
			t.Fatal("отсутствует адрес изолированного MinIO для " + tier)
		}
		target := &url.URL{Scheme: "http", Host: endpoint}
		reverse := httputil.NewSingleHostReverseProxy(target)
		isObject := func(path string) bool {
			key, inBucket := strings.CutPrefix(path, "/"+bucketName+"/")
			return inBucket && uuid.Validate(key) == nil
		}
		reverse.ModifyResponse = func(res *http.Response) error {
			if isObject(res.Request.URL.Path) && pausedMethod.CompareAndSwap(res.Request.Method, "") {
				paused <- struct{}{}
				<-res.Request.Context().Done()
			}
			return nil
		}
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isObject(r.URL.Path) {
				switch r.Method {
				case "PUT":
					puts.Add(1)
				case "GET":
					gets.Add(1)
				case "HEAD":
					stats.Add(1)
				}
			}
			reverse.ServeHTTP(w, r)
		}))
		t.Cleanup(proxy.Close)
		bucket, err := storage.NewBucket(strings.TrimPrefix(proxy.URL, "http://"), access, secret, bucketName)
		if err != nil {
			t.Fatal(err)
		}
		client, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(access, secret, ""), BucketLookup: minio.BucketLookupPath})
		if err != nil {
			t.Fatal(err)
		}
		return bucket, client
	}
	ssd, _ := makeBucket("SSD")
	hdd, hddClient := makeBucket("HDD")
	appCfg := config.Config{
		AdminLogin: "task008-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 10}, HDD: config.Storage{Capacity: 50},
		DBTimeout: time.Second, MinIOTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second,
	}
	if err := repository.Bootstrap(ctx, pool, appCfg, func() error {
		if err := ssd.Ensure(ctx); err != nil {
			return err
		}
		return hdd.Ensure(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const owner = "00000000-0000-4000-8000-000000000081"
	const other = "00000000-0000-4000-8000-000000000082"
	const folder = "00000000-0000-4000-8000-000000000083"
	exec(`INSERT INTO users (user_id, login, password_hash, role)
		VALUES ($1, 'task008-a', 'фикстура', 'user'), ($2, 'task008-b', 'фикстура', 'user')`, owner, other)
	exec(`INSERT INTO folders (folder_id, owner_id, name) VALUES ($1, $2, 'Назначение')`, folder, owner)
	exec("UPDATE settings SET value = '10' WHERE key = 'max_file_size_bytes'")

	accountService, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-008")
	cookies := make(map[string]string)
	for _, id := range []string{owner, other} {
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		cookies[id] = value
	}
	router := newRouter(accountService, service.NewFolders(pool), service.NewUploads(pool, ssd, hdd, appCfg.MinIOTimeout), nil, service.NewTrash(pool), tokens, appCfg)
	host := httptest.NewServer(router)
	defer host.Close()
	listener, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("не удалось открыть тестовый слушатель")
	}
	defer listener.Close(context.Background())
	if _, err := listener.Exec(ctx, "LISTEN migration_requested"); err != nil {
		t.Fatal(err)
	}
	noSignal := func() {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		defer stop()
		if notice, err := listener.WaitForNotification(wait); notice != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ожидалось отсутствие сигнала, получено %v %v", notice, err)
		}
	}
	signal := func() {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		notice, err := listener.WaitForNotification(wait)
		if err != nil {
			t.Fatal("нет сигнала о превышении SSD", err)
		}
		var data struct {
			Reason string `json:"reason"`
			ID     string `json:"signal_id"`
		}
		if err := json.Unmarshal([]byte(notice.Payload), &data); err != nil || data.Reason != "threshold" || uuid.Validate(data.ID) != nil {
			t.Fatalf("некорректный сигнал: %v", notice)
		}
	}

	metadata := func(name, raw string) map[string]any {
		hash := sha256.Sum256([]byte(raw))
		return map[string]any{"name": name, "size_bytes": strconv.Itoa(len(raw)), "folder_id": nil, "hash": hex.EncodeToString(hash[:])}
	}
	request := func(route, id, contentType string, body io.Reader) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/files/"+route, body)
		req.Header.Set("Content-Type", contentType)
		if id != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: cookies[id]})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	check := func(id string, fields map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(fields)
		return request("check", id, "application/json", bytes.NewReader(raw))
	}
	upload := func(id string, fields map[string]any, data string, extra bool) *httptest.ResponseRecorder {
		contentType, body := uploadTestBody(fields, data, extra)
		return request("upload", id, contentType, body)
	}
	expect := func(w *httptest.ResponseRecorder, status int, token string) {
		t.Helper()
		if w.Code != status || !strings.Contains(w.Body.String(), token) {
			t.Fatalf("ожидались %d %q, получено %d %s", status, token, w.Code, w.Body.String())
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var pair string
	const data = "0123456789"
	expect(check("", metadata("Без сессии", data)), 401, "SESSION_REQUIRED")
	expect(check(owner, metadata("../имя", data)), 400, "INVALID_INPUT")
	expect(check(owner, metadata("Большой", data+"X")), 413, "FILE_TOO_LARGE")
	expect(check(owner, metadata("Допустимый", data)), 200, `"free_bytes":"50"`)
	expect(check(owner, metadata("Параллельный", data)), 200, `"duplicate":false`)
	expect(check(other, mapWith(metadata("Чужая папка", data), "folder_id", folder)), 404, "FOLDER_NOT_FOUND")
	expect(upload(owner, mapWith(metadata("Короткий", data), "storage", "SSD"), "0", false), 400, "INVALID_INPUT")
	expect(upload(owner, metadata("Длинный", data), data+"X", false), 400, "INVALID_INPUT")
	expect(upload(owner, metadata("Лишняя часть", data), data, true), 400, "INVALID_INPUT")
	expect(upload(owner, metadata("Другой хеш", data), "abcdefghij", false), 422, "HASH_MISMATCH")
	bigType, bigBody := uploadTestBody(metadata("Переполнен лимит тела", data), data, false)
	bigBody.WriteString(strings.Repeat("a", 64<<10))
	expect(request("upload", owner, bigType, bigBody), 400, "INVALID_INPUT")

	before := puts.Load()
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"Первый", "Второй"} {
		go func() { results <- upload(owner, mapWith(metadata(name, data), "priority", "high"), data, false) }()
	}
	a, b := <-results, <-results
	expect(a, 201, `"last_used_at":null`)
	expect(b, 201, `"last_used_at":null`)
	if puts.Load()-before != 1 || strings.Contains(a.Body.String(), `"duplicate":true`) == strings.Contains(b.Body.String(), `"duplicate":true`) {
		t.Fatal("два потока должны создать один объект и две ссылки")
	}
	if err := pool.QueryRow(ctx, "SELECT object_id::text FROM files WHERE name = 'Первый'").Scan(&pair); err != nil {
		t.Fatal(err)
	}
	object, err := hddClient.GetObject(ctx, bucketName, pair, minio.GetObjectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := io.ReadAll(object)
	_ = object.Close()
	if err != nil || string(stored) != data || count("SELECT count(*) FROM files WHERE object_id = $1", pair) != 2 {
		t.Fatalf("неверные байты или ссылки: %q %v", stored, err)
	}
	before = puts.Load()
	expect(upload(owner, metadata("Гонка с неверным хешем", data), "abcdefghij", false), 422, "HASH_MISMATCH")
	if puts.Load() != before || count("SELECT count(*) FROM files WHERE creator_id = $1", owner) != 2 {
		t.Fatal("невалидный поток гонки создал ссылку или запись")
	}
	expect(check(other, metadata("Свой объект", data)), 200, `"duplicate":false`)
	expect(upload(other, metadata("Свой объект", data), data, false), 201, `"duplicate":false`)
	if count("SELECT count(DISTINCT object_id) FROM files") != 2 {
		t.Fatal("дедупликация между владельцами")
	}
	exec(`UPDATE files SET created_at = now() - interval '1 hour', is_deleted = true, deleted_at = now() WHERE name = 'Первый'`)
	exec(`UPDATE files SET priority = 'low' WHERE name = 'Второй'`)
	exec("UPDATE storages SET is_enabled = false, capacity_bytes = 20 WHERE type = 'HDD'")
	before, beforeStat := puts.Load(), stats.Load()
	expect(check(owner, metadata("Копия из корзины", data)), 201, `"priority":"high"`)
	expect(check(owner, metadata("Копия из корзины", data)), 409, "NAME_CONFLICT")
	expect(check(owner, mapWith(metadata("Неверный размер", data), "size_bytes", "9")), 400, "INVALID_INPUT")
	expect(upload(owner, metadata("Отключён", "off"), "off", false), 409, "STORAGE_DISABLED")
	if puts.Load() != before || gets.Load() != 0 || stats.Load() != beforeStat+1 {
		t.Fatalf("первое совпадение: PUT=%d, GET=%d, HEAD=%d", puts.Load()-before, gets.Load(), stats.Load()-beforeStat)
	}
	if count(`SELECT count(*) FROM action_log a JOIN files f USING (file_id)
		WHERE f.name = 'Копия из корзины' AND a.event_type IN ('file_duplicate_detected', 'file_uploaded')
			AND a.details @> '{"result":"success","duplicate":true}'`) != 2 {
		t.Fatal("не записаны оба события дубликата")
	}
	exec("UPDATE storages SET is_enabled = true, capacity_bytes = 25 WHERE type = 'HDD'")
	for name, contents := range map[string]string{"За место A": "AAAaa", "За место B": "BBBbb"} {
		go func() { results <- upload(owner, metadata(name, contents), contents, false) }()
	}
	a, b = <-results, <-results
	if a.Code != 201 {
		a, b = b, a
	}
	expect(a, 201, `"duplicate":false`)
	expect(b, 409, "NO_SPACE")
	expect(upload(owner, metadata("Ноль", ""), "", false), 201, `"size_bytes":"0"`)

	gone := mapWith(metadata("Папка исчезла", "abc"), "folder_id", folder)
	expect(check(owner, gone), 200, `"duplicate":false`)
	exec("UPDATE folders SET is_deleted = true, deleted_at = now() WHERE folder_id = $1", folder)
	expect(upload(owner, gone, "abc", false), 404, "FOLDER_NOT_FOUND")
	exec("UPDATE storages SET capacity_bytes = 26 WHERE type = 'HDD'")
	reduction, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reduction.Rollback(ctx)
	if _, err := reduction.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
		t.Fatal(err)
	}
	go func() { results <- upload(owner, metadata("После уменьшения", "q"), "q", false) }()
	lockDeadline := time.Now().Add(2 * time.Second)
	for count(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objid = 1 AND NOT granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`) == 0 {
		if time.Now().After(lockDeadline) {
			t.Fatal("загрузка не встала в ожидание блокировки A5")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := reduction.Exec(ctx, "UPDATE storages SET capacity_bytes = 25 WHERE type = 'HDD'"); err != nil {
		t.Fatal(err)
	}
	if err := reduction.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	expect(<-results, 409, "NO_SPACE")

	cancelHTTP := func(method, route, name, contentType string, body io.Reader) {
		t.Helper()
		requestCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, host.URL+"/api/v1/files/"+route, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		req.AddCookie(&http.Cookie{Name: "session", Value: cookies[owner]})
		pausedMethod.Store(method)
		finished := make(chan error, 1)
		go func() {
			res, err := host.Client().Do(req)
			if res != nil {
				_ = res.Body.Close()
			}
			finished <- err
		}()
		select {
		case <-paused:
		case <-time.After(3 * time.Second):
			t.Fatal("нет ожидаемого обращения к MinIO для отмены")
		}
		cancel()
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Fatal("клиент не отменил запрос", err)
		}
		if err := repository.Write(ctx, pool, func(pgx.Tx) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if count("SELECT count(*) FROM files WHERE name = $1", name) != 0 {
			t.Fatalf("после отмены появилась ссылка %q", name)
		}
	}
	raw, _ := json.Marshal(metadata("Отмена check", data))
	cancelHTTP("HEAD", "check", "Отмена check", "application/json", bytes.NewReader(raw))
	contentType, body := uploadTestBody(mapWith(metadata("Отмена PUT", "z"), "storage", "SSD"), "z", false)
	cancelHTTP("PUT", "upload", "Отмена PUT", contentType, body)
	noSignal()

	committed := make(chan int, 1)
	dropped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, r)
		committed <- response.Code
		<-r.Context().Done()
	}))
	defer dropped.Close()
	droppedCtx, drop := context.WithCancel(ctx)
	defer drop()
	raw, _ = json.Marshal(metadata("Потерян ответ", data))
	req, err := http.NewRequestWithContext(droppedCtx, http.MethodPost, dropped.URL+"/api/v1/files/check", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "session", Value: cookies[owner]})
	droppedResult := make(chan error, 1)
	go func() {
		res, err := dropped.Client().Do(req)
		if res != nil {
			_ = res.Body.Close()
		}
		droppedResult <- err
	}()
	select {
	case code := <-committed:
		if code != 201 {
			t.Fatalf("ссылка до потери ответа: HTTP %d", code)
		}
	case <-ctx.Done():
		t.Fatal("не получен результат до потери ответа")
	}
	drop()
	if !errors.Is(<-droppedResult, context.Canceled) || count("SELECT count(*) FROM files WHERE name = 'Потерян ответ'") != 1 {
		t.Fatal("потеря ответа после фиксации изменила число ссылок")
	}

	expect(upload(owner, mapWith(metadata("Ровно порог", "12345678"), "storage", "SSD"), "12345678", false), 201, `"storage":"SSD"`)
	noSignal()
	expect(upload(owner, mapWith(metadata("Превышение порога", "x"), "storage", "SSD"), "x", false), 201, `"storage":"SSD"`)
	signal()
	expect(check(owner, metadata("SSD дубликат", "x")), 201, `"duplicate":true`)
	expect(upload(owner, mapWith(metadata("SSD ошибка", "i"), "storage", "SSD"), "o", false), 422, "HASH_MISMATCH")
	noSignal()
	if count("SELECT count(*) FROM files WHERE name IN ('Короткий', 'Длинный', 'Лишняя часть', 'Другой хеш', 'SSD ошибка', 'Переполнен лимит тела')") != 0 {
		t.Fatal("невалидные запросы создали ссылки")
	}
}

func mapWith(fields map[string]any, key string, value any) map[string]any {
	fields[key] = value
	return fields
}

func uploadTestBody(fields map[string]any, data string, extra bool) (string, *bytes.Buffer) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	raw, _ := json.Marshal(fields)
	_ = writer.WriteField("metadata", string(raw))
	part, _ := writer.CreateFormFile("file", "fixture")
	_, _ = io.WriteString(part, data)
	if extra {
		_ = writer.WriteField("extra", "лишнее")
	}
	_ = writer.Close()
	return writer.FormDataContentType(), body
}

//go:build integration

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
	"smart-tiered-storage/internal/storage"
)

func TestFilesIntegration(t *testing.T) {
	dsn := os.Getenv("TASK009_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуются отдельная пустая БД task009_test и два изолированных MinIO")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := pgxpool.ParseConfig(dsn)
	if err != nil || db.ConnConfig.Database != "task009_test" {
		t.Fatal("ожидалась отдельная БД task009_test")
	}
	pool, err := pgxpool.NewWithConfig(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tables int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'").Scan(&tables); err != nil || tables != 0 {
		t.Fatal("тесту требуется пустая схема public")
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	owner, other := uuid.NewString(), uuid.NewString()
	parent, folder, archive, foreignFolder, deletedFolder := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	mainID, aliasID, emptyID, deletedID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	wrongID, missingID, brokenID, migratedID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	object, emptyObject, brokenObject, migratedObject := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	cancelID, cancelObject := uuid.NewString(), uuid.NewString()
	data := []byte("0123456789")
	big := bytes.Repeat(data, 1<<17)

	bucketName := "task009-" + uuid.NewString()
	access, secret := os.Getenv("TASK009_TEST_MINIO_USER"), os.Getenv("TASK009_TEST_MINIO_PASSWORD")
	buckets := make(map[string]storage.Bucket)
	clients := make(map[string]*minio.Client)
	for _, tier := range []string{"SSD", "HDD"} {
		endpoint := os.Getenv("TASK009_TEST_" + tier + "_ENDPOINT")
		if endpoint == "" {
			t.Fatalf("отсутствует адрес изолированного %s", tier)
		}
		client, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(access, secret, ""), BucketLookup: minio.BucketLookupPath})
		if err != nil {
			t.Fatal(err)
		}
		clients[tier] = client
		if tier == "HDD" {
			proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: endpoint})
			proxy.ModifyResponse = func(response *http.Response) error {
				key := strings.TrimPrefix(response.Request.URL.Path, "/"+bucketName+"/")
				if response.Request.Method != http.MethodGet || response.StatusCode != http.StatusOK {
					return nil
				}
				switch key {
				case brokenObject:
					response.Body = objectBody{Reader: io.LimitReader(response.Body, 64<<10), Closer: response.Body}
				case cancelObject:
					prefix := io.LimitReader(response.Body, 64<<10)
					pause := waitForCancellation{ctx: response.Request.Context()}
					response.Body = objectBody{Reader: io.MultiReader(prefix, pause), Closer: response.Body}
				}
				return nil
			}
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead && strings.HasSuffix(r.URL.Path, "/"+migratedObject) {
					_, err := pool.Exec(r.Context(), `UPDATE files SET storage_id=(SELECT storage_id FROM storages WHERE type='SSD') WHERE file_id=$1`, migratedID)
					if err != nil {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
				}
				proxy.ServeHTTP(w, r)
			}))
			defer host.Close()
			endpoint = strings.TrimPrefix(host.URL, "http://")
		}
		bucket, err := storage.NewBucket(endpoint, access, secret, bucketName)
		if err != nil {
			t.Fatal(err)
		}
		buckets[tier] = bucket
	}
	cfg := config.Config{
		AdminLogin: "task009-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 2 << 20}, HDD: config.Storage{Capacity: 4 << 20},
		DBTimeout: 4 * time.Second, MinIOTimeout: 4 * time.Second, WriteTimeout: 10 * time.Second,
	}
	if err := repository.Bootstrap(ctx, pool, cfg, func() error {
		for _, bucket := range buckets {
			if err := bucket.Ensure(ctx); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	put := func(tier, key string, content []byte) {
		t.Helper()
		if _, err := clients[tier].PutObject(ctx, bucketName, key, bytes.NewReader(content), int64(len(content)), minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	put("HDD", object, data)
	put("HDD", emptyObject, nil)
	put("HDD", brokenObject, big)
	put("HDD", cancelObject, big)
	put("SSD", migratedObject, data)
	exec(`INSERT INTO users (user_id,login,password_hash,role) VALUES ($1,'task009-a','fixture','user'),($2,'task009-b','fixture','user')`, owner, other)
	exec(`INSERT INTO folders (folder_id,owner_id,parent_id,name,is_deleted)
		VALUES ($1,$6,NULL,'Учёба',false),($2,$6,$1,'Отчёты',false),($3,$6,NULL,'Архив',false),
		($4,$7,NULL,'Чужая',false),($5,$6,NULL,'Корзина',true)`, parent, folder, archive, foreignFolder, deletedFolder, owner, other)
	insert := func(id, user, name, key string, parent any, size int, deleted bool) {
		t.Helper()
		exec(`INSERT INTO files (file_id,creator_id,name,object_id,folder_id,size_bytes,is_deleted,hash,storage_id,last_used_at)
			SELECT $1,$2,$3,$4,$5,$6,$7,repeat('0',64),storage_id,NULL FROM storages WHERE type='HDD'`,
			id, user, name, key, parent, size, deleted)
	}
	insert(mainID, owner, "Отчёт%_.PDF", object, folder, len(data), false)
	insert(aliasID, owner, "Отчёт%_.PDF", object, archive, len(data), false)
	insert(emptyID, owner, "Пустой", emptyObject, nil, 0, false)
	insert(deletedID, owner, "Удалённый-отчёт.pdf", object, nil, len(data), true)
	insert(uuid.NewString(), other, "Чужой-отчёт.pdf", object, nil, len(data), false)
	insert(wrongID, owner, "Неверный размер", object, nil, len(data)+1, false)
	insert(missingID, owner, "Отсутствующий объект", uuid.NewString(), nil, len(data), false)
	insert(brokenID, owner, "Обрыв потока", brokenObject, nil, len(big), false)
	insert(cancelID, owner, "Отмена клиентом", cancelObject, nil, len(big), false)
	insert(migratedID, owner, "Перенос объекта", migratedObject, nil, len(data), false)
	exec(`INSERT INTO files (file_id,creator_id,name,object_id,size_bytes,hash,storage_id,last_used_at)
		SELECT gen_random_uuid(), $1, 'страница-' || lpad(i::text,2,'0'), $2, 0, repeat('0',64), storage_id, NULL
		FROM storages CROSS JOIN generate_series(1,21) AS i WHERE type='HDD'`, owner, emptyObject)
	exec("UPDATE files SET created_at = '2024-01-01 UTC' WHERE file_id=$1", mainID)
	exec("UPDATE files SET created_at = '2025-01-01 UTC' WHERE file_id=$1", aliasID)
	var admin string
	if err := pool.QueryRow(ctx, "SELECT user_id::text FROM users WHERE role='admin'").Scan(&admin); err != nil {
		t.Fatal(err)
	}
	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-009")
	cookies := make(map[string]*http.Cookie)
	for _, id := range []string{owner, other, admin} {
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		cookies[id] = &http.Cookie{Name: "session", Value: value}
	}
	router := newRouter(accounts, service.NewFolders(pool), nil, service.NewFiles(pool, buckets, cfg.DBTimeout, cfg.MinIOTimeout), service.NewTrash(pool), tokens, cfg)
	expect := func(method, path, body, user string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie := cookies[user]; cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status || (code != "" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`)) {
			t.Fatalf("%s %s: ожидались %d %s, получены %d %s", method, path, status, code, w.Code, w.Body.String())
		}
		return w
	}
	path := "/files/" + mainID
	search := func(token, params string) model.Page[model.FileMatch] {
		t.Helper()
		w := expect("GET", "/files/search?q="+url.QueryEscape(token)+params, "", owner, 200, "")
		return responseData[model.Page[model.FileMatch]](t, w)
	}
	for _, token := range []string{"\tpdf\n", "ЧЁ", "%", "_"} {
		result := search(token, "&sort=date")
		if result.Total != 2 || len(result.Items) != 2 || result.Items[0].ID != aliasID ||
			result.Items[1].ID != mainID || result.Items[1].Path != "/Учёба/Отчёты" {
			t.Fatalf("неверный буквальный поиск %q: %+v", token, result)
		}
	}
	result := search("страница", "&page=2")
	if result.Total != 21 || len(result.Items) != 1 || result.Items[0].Name != "страница-21" || result.Items[0].Path != "/" {
		t.Fatalf("неверная вторая страница: %+v", result)
	}
	if result := search("страница", "&page=3"); len(result.Items) != 0 || result.Items == nil || result.Total != 21 {
		t.Fatalf("неверная страница за пределами списка: %+v", result)
	}
	for _, query := range []string{"", "?q=" + url.QueryEscape("два слова"), "?q=x&q=y", "?q=x&sort=wrong", "?q=x&page=0"} {
		expect("GET", "/files/search"+query, "", owner, 400, "INVALID_INPUT")
	}

	view := expect("GET", path, "", owner, 200, "")
	properties := responseData[model.File](t, view)
	if properties.LastUsedAt != nil || properties.SizeBytes != "10" {
		t.Fatalf("неверные свойства: %+v", properties)
	}
	for _, private := range []string{`"hash"`, `"object_id"`, `"path"`, `"updated_at"`} {
		if strings.Contains(view.Body.String(), private) {
			t.Fatalf("в свойствах раскрыто %s", private)
		}
	}
	expect("GET", path, "", "", 401, "SESSION_REQUIRED")
	for _, user := range []string{other, admin, owner} {
		target := path
		if user == owner {
			target = "/files/" + deletedID
		}
		expect("GET", target, "", user, 404, "FILE_NOT_FOUND")
		expect("PATCH", target, `{"name":"Новое"}`, user, 404, "FILE_NOT_FOUND")
		expect("POST", target+"/move", `{"folder_id":null}`, user, 404, "FILE_NOT_FOUND")
		expect("GET", target+"/download", "", user, 404, "FILE_NOT_FOUND")
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM action_log").Scan(&count); err != nil || count != 0 {
		t.Fatalf("чтение или отклонённая операция создали событие: %d %v", count, err)
	}
	for _, body := range []string{`{}`, `{"name":null}`, `{"priority":"urgent"}`, `{"name":"bad/name"}`, `{"storage":"SSD"}`} {
		expect("PATCH", path, body, owner, 400, "INVALID_INPUT")
	}
	expect("POST", path+"/move", `{"folder_id":"`+archive+`"}`, owner, 409, "NAME_CONFLICT")
	for _, destination := range []string{foreignFolder, deletedFolder, uuid.NewString()} {
		expect("POST", path+"/move", `{"folder_id":"`+destination+`"}`, owner, 404, "FOLDER_NOT_FOUND")
	}
	if result := search("pdf", "&sort=date"); result.Items[1].Path != "/Учёба/Отчёты" || result.Items[1].Priority != "low" {
		t.Fatalf("отказ изменил свойства: %+v", result)
	}
	expect("PATCH", path, `{"name":"  Итоговый отчёт.pdf  ","priority":"high"}`, owner, 200, "")
	expect("PATCH", path, `{"name":"Итоговый отчёт.pdf","priority":"high"}`, owner, 200, "")
	expect("POST", path+"/move", `{"folder_id":"`+archive+`"}`, owner, 200, "")
	expect("PATCH", path, `{"name":"Отчёт%_.PDF","priority":"medium"}`, owner, 409, "NAME_CONFLICT")
	expect("POST", path+"/move", `{"folder_id":null}`, owner, 200, "")
	view = expect("GET", path, "", owner, 200, "")
	updated := responseData[model.File](t, view)
	if updated.Name != "Итоговый отчёт.pdf" || updated.Priority != "high" || updated.LastUsedAt != nil ||
		updated.Storage != properties.Storage || updated.CreatedAt != properties.CreatedAt {
		t.Fatalf("неверные свойства после операций: %+v", updated)
	}
	var currentObject string
	if err := pool.QueryRow(ctx, "SELECT object_id::text FROM files WHERE file_id=$1 AND folder_id IS NULL", mainID).Scan(&currentObject); err != nil || currentObject != object {
		t.Fatalf("перемещение или правка изменили пару объекта либо папку: %q %v", currentObject, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM action_log WHERE file_id=$1 AND user_id=$2 AND actor_type='user' AND
		((event_type='file_priority_changed' AND details->'old'->>'priority'='low' AND details->'new'->>'priority'='high') OR
		 (event_type='file_renamed' AND details->'old'->>'name'='Отчёт%_.PDF' AND details->'new'->>'name'='Итоговый отчёт.pdf') OR
		 event_type='file_moved')`, mainID, owner).Scan(&count); err != nil || count != 4 {
		t.Fatalf("неверная история изменений: %d %v", count, err)
	}
	exec("UPDATE storages SET is_enabled=false WHERE type='HDD'")
	for _, id := range []string{wrongID, missingID} {
		expect("GET", "/files/"+id+"/download", "", owner, 503, "STORAGE_UNAVAILABLE")
	}
	download := expect("GET", path+"/download", "", owner, 200, "")
	mediaType, params, err := mime.ParseMediaType(download.Header().Get("Content-Disposition"))
	if err != nil || mediaType != "attachment" || params["filename"] != updated.Name ||
		download.Header().Get("Content-Length") != "10" || download.Header().Get("X-Content-Type-Options") != "nosniff" ||
		download.Header().Get("Content-Type") != "application/octet-stream" || download.Header().Get("Cache-Control") != "no-store" ||
		!bytes.Equal(download.Body.Bytes(), data) {
		t.Fatalf("неверный ответ скачивания: %v %q", download.Header(), download.Body.Bytes())
	}
	empty := expect("GET", "/files/"+emptyID+"/download", "", owner, 200, "")
	if empty.Body.Len() != 0 || empty.Header().Get("Content-Length") != "0" {
		t.Fatal("неверный ответ при скачивании пустого файла")
	}
	if migrated := expect("GET", "/files/"+migratedID+"/download", "", owner, 200, ""); !bytes.Equal(migrated.Body.Bytes(), data) {
		t.Fatal("после смены диска возвращены неверные байты")
	}
	finished := make(chan struct{}, 1)
	streamHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { finished <- struct{}{} }()
		if r.URL.Path == "/api/v1/files/"+aliasID+"/download" {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			w = cancelAfterFlush{ResponseWriter: w, cancel: cancel}
			r = r.WithContext(ctx)
		}
		router.ServeHTTP(w, r)
	})
	baseURL := os.Getenv("TASK009_TEST_NGINX_URL")
	if baseURL == "" {
		host := httptest.NewServer(streamHandler)
		defer host.Close()
		baseURL = host.URL
	} else {
		listener, err := net.Listen("tcp", ":8080")
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: streamHandler, ReadHeaderTimeout: cfg.DBTimeout, WriteTimeout: cfg.WriteTimeout}
		defer server.Close()
		go server.Serve(listener)
	}
	getStream := func(ctx context.Context, id string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", baseURL+"/api/v1/files/"+id+"/download", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookies[owner])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	waitForHandler := func() {
		t.Helper()
		select {
		case <-finished:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	locker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Rollback(ctx)
	if _, err := locker.Exec(ctx, "SELECT pg_advisory_xact_lock(1)"); err != nil {
		t.Fatal(err)
	}
	complete := getStream(ctx, aliasID)
	downloaded, err := io.ReadAll(complete.Body)
	complete.Body.Close()
	if complete.StatusCode != http.StatusOK || err != nil || !bytes.Equal(downloaded, data) {
		t.Fatalf("блокировка журнала помешала потоковой отдаче: HTTP %d, %v", complete.StatusCode, err)
	}
	if err := locker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waitForHandler()

	res := getStream(ctx, brokenID)
	partial, err := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !errors.Is(err, io.ErrUnexpectedEOF) || len(partial) == 0 ||
		len(partial) >= len(big) || !bytes.Equal(partial, big[:len(partial)]) {
		t.Fatalf("обрыв должен прервать бинарный поток: HTTP %d, %d байт, %v", res.StatusCode, len(partial), err)
	}
	waitForHandler()

	downloadCtx, cancelDownload := context.WithCancel(ctx)
	defer cancelDownload()
	res = getStream(downloadCtx, cancelID)
	prefix := make([]byte, 4096)
	_, err = io.ReadFull(res.Body, prefix)
	cancelDownload()
	res.Body.Close()
	if res.StatusCode != http.StatusOK || err != nil || !bytes.Equal(prefix, big[:len(prefix)]) {
		t.Fatalf("перед отменой ожидалось начало скачивания: HTTP %d, %v", res.StatusCode, err)
	}
	waitForHandler()
	for id, expected := range map[string]int{mainID: 1, aliasID: 1, emptyID: 1, deletedID: 0, wrongID: 0, missingID: 0, brokenID: 0, cancelID: 0, migratedID: 1} {
		var used bool
		err := pool.QueryRow(ctx, `SELECT last_used_at IS NOT NULL, (SELECT count(*) FROM action_log WHERE file_id=$1 AND event_type='file_used') FROM files WHERE file_id=$1`, id).Scan(&used, &count)
		if err != nil || count != expected || used != (expected == 1) {
			t.Fatalf("неверный учёт скачивания %s: used=%v, count=%d, err=%v", id, used, count, err)
		}
	}
}

type cancelAfterFlush struct {
	http.ResponseWriter
	cancel context.CancelFunc
}

func (w cancelAfterFlush) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	w.cancel()
	return err
}

type objectBody struct {
	io.Reader
	io.Closer
}

type waitForCancellation struct {
	ctx context.Context
}

func (r waitForCancellation) Read(_ []byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
	"smart-tiered-storage/internal/storage"
)

func TestTrashIntegration(t *testing.T) {
	dsn := os.Getenv("TASK012_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task012_test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := pgxpool.ParseConfig(dsn)
	if err != nil || db.ConnConfig.Database != "task012_test" {
		t.Fatal("ожидалась отдельная БД task012_test")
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
	cfg := config.Config{
		AdminLogin: "task012-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 1000}, HDD: config.Storage{Capacity: 2000},
		DBTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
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
	owner, other := uuid.NewString(), uuid.NewString()
	parent, branch, child, sibling := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	main, alias, old, only, foreign := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	object, oldObject, onlyObject, otherObject := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO users (user_id,login,password_hash,role)
		VALUES ($1,'task012-a','фикстура','user'),($2,'task012-b','фикстура','user')`, owner, other)
	exec(`INSERT INTO folders (folder_id,owner_id,parent_id,name)
		VALUES ($1,$5,NULL,'Родитель'),($2,$5,$1,'Ветка'),($3,$5,$2,'Лист'),($4,$5,$2,'Сосед')`, parent, branch, child, sibling, owner)
	insertFile := func(id, user, name, key string, folder any) {
		t.Helper()
		exec(`INSERT INTO files (file_id,creator_id,name,object_id,folder_id,size_bytes,hash,storage_id)
			SELECT $1,$2,$3,$4,$5,10,repeat('0',64),storage_id FROM storages WHERE type='HDD'`, id, user, name, key, folder)
	}
	insertFile(main, owner, "Файл", object, child)
	insertFile(alias, owner, "Копия", object, nil)
	insertFile(old, owner, "Старый", oldObject, child)
	insertFile(only, owner, "Файл", onlyObject, nil)
	insertFile(foreign, other, "Чужой", otherObject, nil)

	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-012")
	cookies := make(map[string]*http.Cookie)
	for _, id := range []string{owner, other} {
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		cookies[id] = &http.Cookie{Name: "session", Value: value}
	}
	router := newRouter(accounts, service.NewFolders(pool), nil, service.NewFiles(pool, nil, cfg.DBTimeout, cfg.MinIOTimeout), service.NewTrash(pool), tokens, cfg)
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
	contents := func(user string) model.Page[model.TrashItem] {
		t.Helper()
		return responseData[model.Page[model.TrashItem]](t, expect("GET", "/trash?page=1", "", user, 200, ""))
	}
	usage := func(count int64, total, used string) {
		t.Helper()
		got, err := storage.ReadUserUsage(ctx, pool, owner)
		if err != nil {
			t.Fatal(err)
		}
		if got.FileCount != count || got.TotalBytes.String() != total || got.UsedBytes.String() != used {
			t.Fatalf("ожидалось %d строк, %s общих и %s занятых байт, получено %+v", count, total, used, got)
		}
	}
	restore := func(kind, id, body string, toRoot bool) {
		t.Helper()
		w := expect("POST", "/trash/"+kind+"/"+id+"/restore", body, owner, 200, "")
		got := responseData[model.Restored](t, w)
		if got.ID != id || got.RestoredToRoot != toRoot {
			t.Fatalf("неверный результат восстановления: %+v", got)
		}
	}
	batch := func(first, second string) string {
		return `{"folder_id":null,"file_ids":["` + first + `","` + second + `"]}`
	}

	expect("GET", "/trash", "", "", 401, "SESSION_REQUIRED")
	expect("GET", "/trash?page=0", "", owner, 400, "INVALID_INPUT")
	expect("DELETE", "/files/"+old, "", owner, 204, "")
	oldDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	exec("UPDATE files SET deleted_at=$2 WHERE file_id=$1", old, oldDate)
	expect("DELETE", "/folders/"+branch, "", owner, 204, "")
	expect("DELETE", "/folders/"+branch, "", owner, 404, "FOLDER_NOT_FOUND")
	expect("GET", "/files/"+main+"/download", "", owner, 404, "FILE_NOT_FOUND")
	usage(4, "40", "30")
	deletedTree := contents(owner)
	paths := map[string]string{
		branch: "/Родитель/Ветка", child: "/Родитель/Ветка/Лист", sibling: "/Родитель/Ветка/Сосед",
		main: "/Родитель/Ветка/Лист/Файл", old: "/Родитель/Ветка/Лист/Старый",
	}
	if deletedTree.Total != 5 || len(deletedTree.Items) != 5 || deletedTree.Items[4].ID != old {
		t.Fatalf("дерево корзины или порядок строк неверны: %+v", deletedTree)
	}
	for _, item := range deletedTree.Items {
		expectedDate := deletedTree.Items[0].DeletedAt
		if item.ID == old {
			expectedDate = oldDate
		}
		if item.Path != paths[item.ID] || !item.DeletedAt.Equal(expectedDate) {
			t.Fatalf("неверный путь или срок удаления: %+v", item)
		}
	}
	if got := contents(other); got.Total != 0 {
		t.Fatalf("пользователю показана чужая корзина: %+v", got)
	}
	expect("POST", "/trash/files/"+main+"/restore", "", other, 404, "FILE_NOT_FOUND")
	exec("INSERT INTO folders (folder_id,owner_id,parent_id,name) VALUES ($1,$2,$3,'Ветка')", uuid.NewString(), owner, parent)
	folderRestore := "/trash/folders/" + branch + "/restore"
	conflict := expect("POST", folderRestore, "", owner, 409, "NAME_CONFLICT")
	var envelope struct {
		Error struct {
			Conflicts []model.RestoreConflict `json:"conflicts"`
		} `json:"error"`
	}
	if err := json.Unmarshal(conflict.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	wantConflict := model.RestoreConflict{ItemName: model.ItemName{Kind: "folder", ID: branch, Name: "Ветка"}, Path: "/Родитель"}
	if got := envelope.Error.Conflicts; len(got) != 1 || got[0] != wantConflict {
		t.Fatalf("неверные сведения о конфликте: %+v", got)
	}
	expect("POST", folderRestore, `{"renames":[{"kind":"file","id":"`+old+`","name":"Новое"}]}`, owner, 400, "INVALID_INPUT")
	expect("POST", folderRestore, `{"renames":[{"kind":"folder","id":"`+branch+`","name":"Новая ветка"},
		{"kind":"folder","id":"`+sibling+`","name":"Лист"}]}`, owner, 409, "NAME_CONFLICT")
	if got := contents(owner); got.Total != 5 {
		t.Fatalf("после отказа дерево восстановилось частично: %+v", got)
	}
	restore("folders", branch, `{"renames":[{"kind":"folder","id":"`+branch+`","name":"Новая ветка"}]}`, false)
	if got := contents(owner); got.Total != 1 || len(got.Items) != 1 || got.Items[0].ID != old || !got.Items[0].DeletedAt.Equal(oldDate) {
		t.Fatalf("отдельно удалённый файл изменился при восстановлении ветки: %+v", got)
	}
	var folderID string
	if err := pool.QueryRow(ctx, "SELECT folder_id::text FROM files WHERE file_id=$1 AND NOT is_deleted AND deleted_at IS NULL", main).Scan(&folderID); err != nil || folderID != child {
		t.Fatalf("не сохранена вложенная структура: %s, %v", folderID, err)
	}
	expect("DELETE", "/folders/"+branch, "", owner, 204, "")
	expect("POST", "/trash/files/"+main+"/restore", "", owner, 409, "NAME_CONFLICT")
	restore("files", main, `{"renames":[{"kind":"file","id":"`+main+`","name":"Файл из корзины"}]}`, true)
	var inRoot bool
	if err := pool.QueryRow(ctx, "SELECT NOT is_deleted AND deleted_at IS NULL AND folder_id IS NULL FROM files WHERE file_id=$1", main).Scan(&inRoot); err != nil || !inRoot {
		t.Fatalf("файл не восстановлен в корень: %t, %v", inRoot, err)
	}

	expect("POST", "/trash/files", batch(alias, alias), owner, 400, "INVALID_INPUT")
	expect("POST", "/trash/files", batch(alias, foreign), owner, 409, "STALE_STATE")
	if got := contents(owner); got.Total != 4 {
		t.Fatalf("при отклонении массового запроса изменилась корзина: %+v", got)
	}
	expect("POST", "/trash/files", batch(alias, only), owner, 204, "")
	expect("DELETE", "/files/"+foreign, "", other, 204, "")
	usage(4, "40", "30")
	expect("DELETE", "/trash", "", owner, 204, "")
	if got := contents(owner); got.Total != 0 || got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("корзина владельца не опустела: %+v", got)
	}
	if got := contents(other); got.Total != 1 || len(got.Items) != 1 || got.Items[0].ID != foreign {
		t.Fatalf("затронута чужая корзина: %+v", got)
	}
	usage(1, "10", "10")
	var deleted, restored, emptied int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE event_type='file_deleted'),
		count(*) FILTER (WHERE event_type='file_restored'), count(*) FILTER (WHERE event_type='trash_emptied')
		FROM action_log WHERE user_id=$1`, owner).Scan(&deleted, &restored, &emptied); err != nil || deleted != 3 || restored != 1 || emptied != 1 {
		t.Fatalf("неверный журнал операций: удалений %d, восстановлений %d, очисток %d, %v", deleted, restored, emptied, err)
	}
}

//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
)

func TestFoldersIntegration(t *testing.T) {
	dsn := os.Getenv("TASK006_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("требуется отдельная пустая БД task006_test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Database != "task006_test" {
		t.Fatal("ожидалась конфигурация отдельной БД task006_test")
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
		AdminLogin: "task006-admin", AdminPassword: "пароль фикстуры", AdminDisplayName: "Администратор",
		SSD: config.Storage{Capacity: 1000}, HDD: config.Storage{Capacity: 2000},
	}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const owner = "00000000-0000-4000-8000-000000000061"
	const foreign = "00000000-0000-4000-8000-000000000062"
	const missing = "00000000-0000-4000-8000-000000000063"
	exec(`INSERT INTO users (user_id, login, password_hash, role)
		VALUES ($1, 'task006-a', 'фикстура', 'user'), ($2, 'task006-b', 'фикстура', 'user')`, owner, foreign)
	var admin string
	if err := pool.QueryRow(ctx, "SELECT user_id::text FROM users WHERE role = 'admin'").Scan(&admin); err != nil {
		t.Fatal(err)
	}
	accounts, err := service.NewAccounts(pool)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewSession("изолированный секрет тестовой сессии TASK-006")
	router := newRouter(accounts, service.NewFolders(pool), nil, nil, service.NewTrash(pool), tokens, config.Config{DBTimeout: 5 * time.Second})
	session := func(id string) string {
		t.Helper()
		value, err := tokens.Issue(id, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	cookie, otherCookie, adminCookie := session(owner), session(foreign), session(admin)
	request := func(method, path, body, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: cookie})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	expect := func(method, path, body, cookie string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		w := request(method, path, body, cookie)
		if w.Code != status || (code != "" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`)) {
			t.Fatalf("%s %s: ожидались %d %s, получены %d %s", method, path, status, code, w.Code, w.Body.String())
		}
		return w
	}
	create := func(name string, parent *string, cookie string) model.Folder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"name": name, "parent_id": parent})
		if err != nil {
			t.Fatal(err)
		}
		return responseData[model.Folder](t, expect("POST", "/folders", string(body), cookie, 201, ""))
	}
	contents := func(query string) catalogResponse {
		t.Helper()
		return responseData[catalogResponse](t, expect("GET", "/folders/contents"+query, "", cookie, 200, ""))
	}
	tree := func(query string) model.Page[model.Folder] {
		t.Helper()
		return responseData[model.Page[model.Folder]](t, expect("GET", "/folders"+query, "", cookie, 200, ""))
	}
	move := func(id string, parent *string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"parent_id": parent})
		if err != nil {
			t.Fatal(err)
		}
		return expect("POST", "/folders/"+id+"/move", string(body), cookie, status, code)
	}

	expect("GET", "/folders/contents", "", "", 401, "SESSION_REQUIRED")
	if empty := contents(""); empty.Total != 0 || empty.Number != 1 || empty.Items == nil || empty.Breadcrumbs == nil {
		t.Fatalf("неверный пустой корень: %+v", empty)
	}
	for _, query := range []string{"?page=0", "?page=", "?page=%2B1", "?page=9223372036854775807", "?page=1&page=2",
		"?sort=sql", "?storage=ssd", "?priority=invalid", "?file_type=%00", "?owner_id=" + foreign, "?folder_id=bad"} {
		expect("GET", "/folders/contents"+query, "", cookie, 400, "INVALID_INPUT")
	}
	expect("GET", "/folders?sort=date", "", cookie, 400, "INVALID_INPUT")
	for _, body := range []string{
		`{"name":"без родителя"}`, `{"name":null,"parent_id":null}`, `{"name":"x","parent_id":false}`,
		`{"name":"x","parent_id":""}`, `{"name":"x","parent_id":null,"parent_id":null}`,
		`{"name":"x","parent_id":null,"owner_id":"чужой"}`, `{"name":" ","parent_id":null}`,
		`{"name":".","parent_id":null}`, `{"name":"..","parent_id":null}`,
		`{"name":"A/B","parent_id":null}`, `{"name":"A\\B","parent_id":null}`, `{"name":"A\u0001B","parent_id":null}`,
		`{"name":"\uD800","parent_id":null}`, `{"name":"` + strings.Repeat("ё", 256) + `","parent_id":null}`,
	} {
		expect("POST", "/folders", body, cookie, 400, "INVALID_INPUT")
	}

	study := create("  Учёба  ", nil, cookie)
	reports := create("Отчёты", &study.ID, cookie)
	archive := create("Архив", nil, cookie)
	yellow := create("Ёлка", nil, cookie)
	fir := create("Елка", nil, cookie)
	exec(`UPDATE folders SET created_at = CASE folder_id WHEN $1 THEN '2026-12-01'::timestamptz ELSE '2026-12-02'::timestamptz END
		WHERE owner_id = $2 AND parent_id IS NULL`, fir.ID, owner)
	ownDuplicate := create("Учёба", &archive.ID, cookie)
	other := create("Чужая папка", nil, otherCookie)
	deleted := create("Удалена", nil, cookie)
	exec("UPDATE folders SET is_deleted=true, deleted_at=now() WHERE folder_id=$1", deleted.ID)
	exec(`INSERT INTO files (file_id, creator_id, folder_id, object_id, name, size_bytes, hash, storage_id, last_used_at)
		SELECT gen_random_uuid(), $1, $2, gen_random_uuid(), 'Вложенный.pdf', 1, repeat('0',64), storage_id, NULL
		FROM storages WHERE type='SSD'`, owner, reports.ID)
	expect("POST", "/folders", `{"name":"Учёба","parent_id":null}`, cookie, 409, "NAME_CONFLICT")
	for _, id := range []string{other.ID, deleted.ID, missing} {
		expect("GET", "/folders/contents?folder_id="+id, "", cookie, 404, "FOLDER_NOT_FOUND")
		expect("GET", "/folders?parent_id="+id, "", cookie, 404, "FOLDER_NOT_FOUND")
		expect("PATCH", "/folders/"+id, `{"name":"Новое имя"}`, cookie, 404, "FOLDER_NOT_FOUND")
		expect("POST", "/folders/"+id+"/move", `{"parent_id":null}`, cookie, 404, "FOLDER_NOT_FOUND")
		expect("POST", "/folders", fmt.Sprintf(`{"name":"Новая","parent_id":%q}`, id), cookie, 404, "FOLDER_NOT_FOUND")
		move(study.ID, &id, 404, "FOLDER_NOT_FOUND")
	}
	expect("GET", "/folders/contents?folder_id="+study.ID, "", adminCookie, 404, "FOLDER_NOT_FOUND")
	expect("POST", "/folders/"+study.ID+"/move", "{}", cookie, 400, "INVALID_INPUT")
	expect("PATCH", "/folders/bad-id", `{"name":"Имя"}`, cookie, 400, "INVALID_INPUT")
	move(study.ID, &study.ID, 409, "INVALID_MOVE")
	move(study.ID, &reports.ID, 409, "INVALID_MOVE")
	move(study.ID, &archive.ID, 409, "NAME_CONFLICT")
	expect("PATCH", "/folders/"+study.ID, `{"name":"Архив"}`, cookie, 409, "NAME_CONFLICT")
	expect("PATCH", "/folders/"+ownDuplicate.ID, `{"name":"Ветвь"}`, cookie, 200, "")
	renamed := responseData[model.Folder](t, expect("PATCH", "/folders/"+reports.ID, `{"name":"Расчёты"}`, cookie, 200, ""))
	if renamed.ID != reports.ID || renamed.Name != "Расчёты" || !renamed.CreatedAt.Equal(reports.CreatedAt) ||
		renamed.ParentID == nil || *renamed.ParentID != study.ID {
		t.Fatalf("переименование нарушило свойства: %+v", renamed)
	}
	moved := responseData[model.Folder](t, move(study.ID, &archive.ID, 200, ""))
	if moved.ParentID == nil || *moved.ParentID != archive.ID {
		t.Fatalf("неверный родитель: %+v", moved)
	}
	expectedPath := []model.Breadcrumb{{ID: archive.ID, Name: archive.Name}, {ID: study.ID, Name: study.Name}, {ID: renamed.ID, Name: renamed.Name}}
	if nested := contents("?folder_id=" + reports.ID); !slices.Equal(nested.Breadcrumbs, expectedPath) ||
		len(nested.Items) != 1 || nested.Items[0].Name != "Вложенный.pdf" || nested.Items[0].FileType == nil ||
		string(nested.Items[0].FileType) != "null" {
		t.Fatalf("неверный путь или содержимое после переноса: %+v", nested)
	}
	toRoot := responseData[model.Folder](t, move(study.ID, nil, 200, ""))
	if toRoot.ParentID != nil || toRoot.ID != study.ID {
		t.Fatalf("неверный возврат в корень: %+v", toRoot)
	}
	move(study.ID, nil, 200, "")
	expect("PATCH", "/folders/"+study.ID, `{"name":"Учёба"}`, cookie, 200, "")

	exec(`INSERT INTO files (file_id, creator_id, folder_id, object_id, name, size_bytes, file_type, hash, priority, storage_id, created_at, is_deleted, last_used_at)
		SELECT gen_random_uuid(), $1, NULL, gen_random_uuid(), CASE WHEN i=1 THEN 'Учёба' ELSE format('Файл-%s', lpad(i::text, 2, '0')) END,
			9007199254740993, CASE WHEN i=18 THEN NULL WHEN i % 2=0 THEN 'application/pdf' ELSE 'text/plain' END, repeat('0',64),
			CASE WHEN i % 3=0 THEN 'high' ELSE 'low' END, s.storage_id, '2026-12-03 00:00:00+00'::timestamptz, i=19, NULL
		FROM generate_series(1,19) AS i JOIN storages s ON s.type = CASE WHEN i % 2=0 THEN 'SSD' ELSE 'HDD' END`, owner)
	exec(`INSERT INTO files (file_id, creator_id, object_id, name, size_bytes, hash, storage_id)
		SELECT gen_random_uuid(), $1, gen_random_uuid(), 'Чужой файл', 1, repeat('0',64), storage_id FROM storages WHERE type='SSD'`, foreign)

	var beforeLog, afterLog int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM action_log").Scan(&beforeLog); err != nil {
		t.Fatal(err)
	}
	first, second, beyond := contents(""), contents("?page=2"), contents("?page=3")
	if first.Total != 22 || len(first.Items) != 20 || first.PageSize != 20 || second.Total != 22 ||
		len(second.Items) != 2 || beyond.Total != 22 || beyond.Items == nil || len(beyond.Items) != 0 ||
		beyond.Number != 3 || len(first.Breadcrumbs) != 0 {
		t.Fatalf("неверная общая пагинация: %d/%d, %d/%d, %d/%d", first.Total, len(first.Items), second.Total, len(second.Items), beyond.Total, len(beyond.Items))
	}
	for i, name := range []string{"Архив", "Елка", "Ёлка", "Учёба"} {
		if item := first.Items[i]; item.Kind != "folder" || item.Name != name || item.HasFileFields() {
			t.Fatalf("неверная строка папки %d: %+v", i, item)
		}
	}
	seen := make(map[string]bool)
	for _, item := range append(first.Items[4:], second.Items...) {
		if item.Kind != "file" || item.ID == "" || seen[item.ID] || item.SizeBytes != "9007199254740993" ||
			item.CreatedAt.IsZero() || item.Storage == "" || item.Priority == "" {
			t.Fatalf("неверная или повторная строка файла: %+v", item)
		}
		seen[item.ID] = true
	}
	date := contents("?sort=date")
	if date.Items[3].Name != "Елка" || date.Items[4].ID > date.Items[5].ID || first.Items[4].Name != "Учёба" {
		t.Fatalf("неверная сортировка по дате или совпадающим именам: %+v", date.Items[:6])
	}
	for query, expected := range map[string]int64{
		"?file_type=application%2Fpdf": 12, "?storage=HDD": 13, "?priority=high": 10,
		"?file_type=application%2Fpdf&storage=SSD&priority=high": 6, "?file_type=APPLICATION%2FPDF": 4,
	} {
		if filtered := contents(query); filtered.Total != expected || filtered.Items[3].Kind != "folder" {
			t.Fatalf("неверный фильтр %s: %+v", query, filtered)
		}
	}
	if root := tree(""); root.Total != 4 || len(root.Items) != 4 || root.Items[2].ID != yellow.ID {
		t.Fatalf("неверное дерево корня: %+v", root)
	}
	if subtree := tree("?parent_id=" + study.ID); subtree.Total != 1 || subtree.Items[0].ID != reports.ID {
		t.Fatalf("неверное поддерево: %+v", subtree)
	}
	exec(`INSERT INTO folders (folder_id, owner_id, parent_id, name)
		SELECT gen_random_uuid(), $1, $2, 'Папка-' || lpad(i::text, 2, '0') FROM generate_series(1,21) AS i`, owner, reports.ID)
	treeFirst, treeSecond := tree("?parent_id="+reports.ID), tree("?parent_id="+reports.ID+"&page=2")
	if treeFirst.Total != 21 || len(treeFirst.Items) != 20 || treeFirst.Items[19].Name != "Папка-20" ||
		treeSecond.Total != 21 || len(treeSecond.Items) != 1 || treeSecond.Items[0].Name != "Папка-21" {
		t.Fatalf("неверные страницы дерева: %d/%d, %d/%d", treeFirst.Total, len(treeFirst.Items), treeSecond.Total, len(treeSecond.Items))
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM action_log").Scan(&afterLog); err != nil || beforeLog != afterLog {
		t.Fatalf("чтение повлияло на журнал: %d -> %d, %v", beforeLog, afterLog, err)
	}
	var touched int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM files WHERE creator_id=$1 AND last_used_at IS NOT NULL", owner).
		Scan(&touched); err != nil || touched != 0 {
		t.Fatalf("чтение изменило last_used_at: %d, %v", touched, err)
	}

	type exchange struct{ node, parent string }
	a := create("Первая ветвь", nil, cookie)
	b := create("Вторая ветвь", nil, cookie)
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for _, pair := range []exchange{{a.ID, b.ID}, {b.ID, a.ID}} {
		go func() {
			<-start
			w := request("POST", "/folders/"+pair.node+"/move", fmt.Sprintf(`{"parent_id":%q}`, pair.parent), cookie)
			statuses <- w.Code
		}()
	}
	close(start)
	got := []int{<-statuses, <-statuses}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatalf("встречные переносы: %v", got)
	}
	var moves, renames int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE event_type='folder_moved'),
		count(*) FILTER (WHERE event_type='folder_renamed')
		FROM action_log WHERE user_id=$1 AND actor_type='user' AND file_id IS NULL AND details->>'result'='success'`, owner).
		Scan(&moves, &renames); err != nil || moves != 3 || renames != 2 {
		t.Fatalf("лишние или отсутствующие события: переносы %d, переименования %d, %v", moves, renames, err)
	}
	var snapshots int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM action_log WHERE event_type='folder_renamed'
		AND details->>'folder_id'=$1 AND details->>'folder_name'='Расчёты'
		AND details->'old'->>'name'='Отчёты' AND details->'new'->>'name'='Расчёты'`, reports.ID).
		Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("неверные снимки журнала: %d, %v", snapshots, err)
	}
	exec(`ALTER TABLE action_log ADD CHECK (coalesce(details->>'folder_name', '') <> 'Сбой журнала')`)
	expect("PATCH", "/folders/"+reports.ID, `{"name":"Сбой журнала"}`, cookie, 500, "INTERNAL_ERROR")
	if children := tree("?parent_id=" + study.ID); len(children.Items) != 1 || children.Items[0].Name != "Расчёты" {
		t.Fatalf("изменение пережило откат журнала: %+v", children)
	}
}

type catalogResponse struct {
	model.Page[catalogTestItem]
	Breadcrumbs []model.Breadcrumb
}

type catalogTestItem struct {
	Kind      string
	ID        string `json:"file_id"`
	Name      string
	SizeBytes string          `json:"size_bytes"`
	CreatedAt time.Time       `json:"created_at"`
	FileType  json.RawMessage `json:"file_type"`
	Storage   string
	Priority  string
}

func (c catalogTestItem) HasFileFields() bool {
	return c.ID != "" || c.SizeBytes != "" || !c.CreatedAt.IsZero() || c.FileType != nil || c.Storage != "" || c.Priority != ""
}

func responseData[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var envelope struct{ Data T }
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

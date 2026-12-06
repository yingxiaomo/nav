package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/YingXiaoMo/nav/internal/db"
	"github.com/YingXiaoMo/nav/internal/db/queries"
	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/session"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory DB: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("failed to migrate DB: %v", err)
	}
	return database
}

func setupHandler(t *testing.T) *Handler {
	t.Helper()
	database := setupTestDB(t)
	return &Handler{
		DB: database,
		Secrets: session.NewSecretProvider(func(ctx context.Context) (string, error) {
			return queries.GetSetting(ctx, database, "session_secret")
		}),
	}
}

func getDataETag(t *testing.T, h *Handler) string {
	t.Helper()
	// Only the session-gated representation can supply a PUT precondition.
	const testSecret = "navigation-test-secret"
	reader := Handler{DB: h.DB, Secrets: session.NewSecretProvider(func(context.Context) (string, error) {
		return testSecret, nil
	})}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/data", nil)
	req.AddCookie(&http.Cookie{Name: session.CookieName, Value: session.Sign("u1", testSecret)})
	rec := httptest.NewRecorder()
	reader.GetData()(rec, req)
	tag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || tag == "" {
		t.Fatalf("GET /data: status=%d ETag=%q body=%s", rec.Code, tag, rec.Body)
	}
	return tag
}

func putCurrentData(t *testing.T, h *Handler, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/data", body)
	req.Header.Set("If-Match", getDataETag(t, h))
	rec := httptest.NewRecorder()
	h.PutData()(rec, req)
	return rec
}

func TestGetData_EmptyDatabase(t *testing.T) {
	h := setupHandler(t)

	req := httptest.NewRequest("GET", "/api/v1/data", nil)
	rec := httptest.NewRecorder()

	h.GetData()(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}

	var resp dataExport
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Settings.Title != "Clean Nav" {
		t.Errorf("expected default title 'Clean Nav', got %q", resp.Settings.Title)
	}
	if len(resp.Categories) != 0 {
		t.Errorf("expected 0 categories, got %d", len(resp.Categories))
	}
}

func TestGetData_WithCategories(t *testing.T) {
	h := setupHandler(t)
	now := model.Now()

	_, err := h.DB.Exec(
		`INSERT INTO categories (id, title, icon, "order", created_at) VALUES (?, ?, ?, ?, ?)`,
		"cat-1", "测试分类", "Folder", 0, now,
	)
	if err != nil {
		t.Fatalf("failed to insert category: %v", err)
	}
	_, err = h.DB.Exec(
		`INSERT INTO bookmarks (id, category_id, title, url, icon, "order", created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"bm-1", "cat-1", "Example", "https://example.com", "", 0, now,
	)
	if err != nil {
		t.Fatalf("failed to insert bookmark: %v", err)
	}

	req := httptest.NewRequest("GET", "/api/v1/data", nil)
	rec := httptest.NewRecorder()
	h.GetData()(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}

	var resp dataExport
	json.NewDecoder(rec.Body).Decode(&resp)
	if len(resp.Categories) != 1 {
		t.Fatalf("expected 1 category, got %d", len(resp.Categories))
	}
	if resp.Categories[0].Title != "测试分类" {
		t.Errorf("expected '测试分类', got %q", resp.Categories[0].Title)
	}
	if len(resp.Categories[0].Links) != 1 {
		t.Fatalf("expected 1 link, got %d", len(resp.Categories[0].Links))
	}
	if resp.Categories[0].Links[0].URL != "https://example.com" {
		t.Errorf("expected 'https://example.com', got %q", resp.Categories[0].Links[0].URL)
	}
}

func TestPutData_FullRoundTrip(t *testing.T) {
	h := setupHandler(t)

	input := dataImport{
		Settings: json.RawMessage(`{"title":"My Nav","wallpaper":"bg.jpg"}`),
		Categories: []categoryImport{
			{
				ID:    "cat-a",
				Title: "Dev Tools",
				Icon:  "Code",
				Order: 0,
				Links: []model.LinkItem{
					{ID: "bm-a", Title: "GitHub", URL: "https://github.com", Order: 0},
				},
			},
		},
	}

	body, _ := json.Marshal(input)
	rec := putCurrentData(t, h, bytes.NewReader(body))

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	getReq := httptest.NewRequest("GET", "/api/v1/data", nil)
	getRec := httptest.NewRecorder()
	h.GetData()(getRec, getReq)

	var result dataExport
	json.NewDecoder(getRec.Body).Decode(&result)

	if result.Settings.Title != "My Nav" {
		t.Errorf("expected 'My Nav', got %q", result.Settings.Title)
	}
	if len(result.Categories) != 1 {
		t.Fatalf("expected 1 category, got %d", len(result.Categories))
	}
	if result.Categories[0].Title != "Dev Tools" {
		t.Errorf("expected 'Dev Tools', got %q", result.Categories[0].Title)
	}
	if len(result.Categories[0].Links) != 1 {
		t.Fatalf("expected 1 link, got %d", len(result.Categories[0].Links))
	}
}

func TestPutData_PreservesAuthSettings(t *testing.T) {
	h := setupHandler(t)

	_, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, "admin_password_hash", "$2a$10$test")
	if err != nil {
		t.Fatalf("failed to set admin_password_hash: %v", err)
	}

	input := dataImport{
		Settings: json.RawMessage(`{"title":"New Title"}`),
	}
	body, _ := json.Marshal(input)
	rec := putCurrentData(t, h, bytes.NewReader(body))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var hash string
	h.DB.QueryRow("SELECT value FROM settings WHERE key='admin_password_hash'").Scan(&hash)
	if hash != "$2a$10$test" {
		t.Errorf("expected preserved admin_password_hash, got %q", hash)
	}
}

// TestPutData_NestedFolderRoundTrip 验证嵌套文件夹经 PUT→GET 往返后
// 结构完整（文件夹类型 + 子链接 + 同级普通链接均保留），
// 覆盖历史上文件夹层级被拍平/降级的 bug 类。
func TestPutData_NestedFolderRoundTrip(t *testing.T) {
	h := setupHandler(t)

	input := dataImport{
		Categories: []categoryImport{{
			ID: "cat-a", Title: "Dev", Order: 0,
			Links: []model.LinkItem{
				{ID: "f1", Title: "前端", Type: "folder", Order: 0, Children: []model.LinkItem{
					{ID: "l1", Title: "React", URL: "https://react.dev", Order: 0},
					{ID: "l2", Title: "Vue", URL: "https://vuejs.org", Order: 1},
				}},
				{ID: "l3", Title: "GitHub", URL: "https://github.com", Order: 1},
			},
		}},
	}

	body, _ := json.Marshal(input)
	rec := putCurrentData(t, h, bytes.NewReader(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	getRec := httptest.NewRecorder()
	h.GetData()(getRec, httptest.NewRequest("GET", "/api/v1/data", nil))
	var result dataExport
	json.NewDecoder(getRec.Body).Decode(&result)

	if len(result.Categories) != 1 {
		t.Fatalf("expected 1 category, got %d", len(result.Categories))
	}
	links := result.Categories[0].Links
	if len(links) != 2 {
		t.Fatalf("expected 2 top-level links, got %d", len(links))
	}

	var folder, plain *model.LinkItem
	for i := range links {
		switch links[i].ID {
		case "f1":
			folder = &links[i]
		case "l3":
			plain = &links[i]
		}
	}
	if folder == nil {
		t.Fatal("folder f1 missing after round-trip")
	}
	if folder.Type != "folder" {
		t.Errorf("f1 应为 folder，实际 type=%q（层级被降级）", folder.Type)
	}
	if len(folder.Children) != 2 {
		t.Fatalf("folder 应有 2 个子链接，实际 %d（子项被拍平）", len(folder.Children))
	}
	if folder.Children[0].ID != "l1" || folder.Children[1].ID != "l2" {
		t.Errorf("子链接顺序/内容错误：%+v", folder.Children)
	}
	if plain == nil || plain.URL != "https://github.com" {
		t.Error("同级普通链接 l3 丢失或错误")
	}
}

func TestPutData_IncrementalAndExplicitDeletes(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		payload                             string
		categories, bookmarks, todos, notes int
	}{
		{"omitted", `{"settings":{"title":"new"}}`, 2, 3, 2, 2},
		{"null", `{"categories":null,"todos":null,"notes":null}`, 2, 3, 2, 2},
		{"partial", `{"categories":[{"id":"a","title":"updated","links":[]}],"todos":[{"id":"ta","text":"updated"}],"notes":[{"id":"na","title":"updated"}]}`, 2, 2, 2, 2},
		{"empty arrays upsert nothing", `{"categories":[],"todos":[],"notes":[]}`, 2, 3, 2, 2},
		{"links omitted keeps bookmarks", `{"categories":[{"id":"b","title":"B2"}]}`, 2, 3, 2, 2},
		{"links null keeps bookmarks", `{"categories":[{"id":"b","title":"B2","links":null}]}`, 2, 3, 2, 2},
		{"explicit deletes only", `{"deletedCategoryIds":["b","b","missing"],"deletedTodoIds":["tb"],"deletedNoteIds":["nb"]}`, 1, 1, 1, 1},
		{"deletes and updates", `{"deletedCategoryIds":["b"],"deletedTodoIds":["tb"],"deletedNoteIds":["nb"],"categories":[{"id":"a","title":"updated","links":[]}],"todos":[{"id":"ta","text":"updated"}],"notes":[{"id":"na","title":"updated"}]}`, 1, 0, 1, 1},
		{"empty deleted ids", `{"deletedCategoryIds":[],"deletedTodoIds":[],"deletedNoteIds":[]}`, 2, 3, 2, 2},
		{"delete all explicitly", `{"deletedCategoryIds":["a","b"],"deletedTodoIds":["ta","tb"],"deletedNoteIds":["na","nb"]}`, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setupHandler(t)
			seed := `{"categories":[{"id":"a","title":"A","links":[{"id":"la","title":"A","url":"https://a.test"}]},{"id":"b","title":"B","links":[{"id":"folder","title":"B","type":"folder","children":[{"id":"lb","title":"B","url":"https://b.test"}]}]}],"todos":[{"id":"ta","text":"A"},{"id":"tb","text":"B"}],"notes":[{"id":"na","title":"A"},{"id":"nb","title":"B"}]}`
			for _, payload := range []string{seed, tc.payload} {
				rec := putCurrentData(t, h, bytes.NewBufferString(payload))
				if rec.Code != http.StatusOK {
					t.Fatalf("PUT: %d: %s", rec.Code, rec.Body.String())
				}
			}
			for table, want := range map[string]int{"categories": tc.categories, "bookmarks": tc.bookmarks, "todos": tc.todos, "notes": tc.notes} {
				var count int
				if err := h.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != want {
					t.Errorf("%s count = %d, want %d", table, count, want)
				}
			}
			if tc.todos > 0 {
				var text, title string
				if err := h.DB.QueryRow(`SELECT text FROM todos WHERE id='ta'`).Scan(&text); err != nil {
					t.Fatal(err)
				}
				if err := h.DB.QueryRow(`SELECT title FROM notes WHERE id='na'`).Scan(&title); err != nil {
					t.Fatal(err)
				}
				want := "A"
				if tc.name == "partial" || tc.name == "deletes and updates" {
					want = "updated"
				}
				if text != want || title != want {
					t.Fatalf("surviving todo/note = %q/%q, want %q", text, title, want)
				}
			}
		})
	}
}

func TestPutData_CrossCategoryMoveBothOrders(t *testing.T) {
	for _, destinationFirst := range []bool{true, false} {
		name := "source first"
		if destinationFirst {
			name = "destination first"
		}
		t.Run(name, func(t *testing.T) {
			h := setupHandler(t)
			moved := model.LinkItem{ID: "folder", Title: "Folder", Type: "folder", Children: []model.LinkItem{
				{ID: "nested", Title: "Nested", Type: "folder", Children: []model.LinkItem{{ID: "leaf", Title: "Leaf", URL: "https://leaf.test"}}},
			}}
			stayed := model.LinkItem{ID: "stayed", Title: "Stayed", URL: "https://stay.test"}
			untouched := categoryImport{ID: "c", Title: "Untouched", Links: []model.LinkItem{{ID: "untouched", Title: "Untouched", URL: "https://untouched.test"}}}
			seed := dataImport{Categories: []categoryImport{{ID: "a", Title: "Source", Links: []model.LinkItem{moved}}, {ID: "b", Title: "Target", Links: []model.LinkItem{stayed}}, untouched}}
			source := categoryImport{ID: "a", Title: "Source", Links: []model.LinkItem{}}
			target := categoryImport{ID: "b", Title: "Target", Links: []model.LinkItem{moved, stayed}}
			categories := []categoryImport{source, target}
			if destinationFirst {
				categories = []categoryImport{target, source}
			}
			for _, input := range []dataImport{seed, {Categories: categories}} {
				raw, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				rec := putCurrentData(t, h, bytes.NewReader(raw))
				if rec.Code != http.StatusOK {
					t.Fatalf("PUT: %d: %s", rec.Code, rec.Body.String())
				}
			}
			bookmarks, err := queries.GetAllBookmarks(context.Background(), h.DB, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(bookmarks) != 5 {
				t.Fatalf("got %d bookmarks, want 5", len(bookmarks))
			}
			for _, bm := range bookmarks {
				wantCategory, wantParent := "b", ""
				switch bm.ID {
				case "nested":
					wantParent = "folder"
				case "leaf":
					wantParent = "nested"
				case "untouched":
					wantCategory = "c"
				}
				if bm.CategoryID != wantCategory || bm.ParentID != wantParent {
					t.Errorf("%s category/parent = %s/%s, want %s/%s", bm.ID, bm.CategoryID, bm.ParentID, wantCategory, wantParent)
				}
			}
		})
	}
}

func TestPutData_ExplicitDeletesRollbackOnFailure(t *testing.T) {
	h := setupHandler(t)
	for _, query := range []string{
		`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('keep','Keep','',0,1),('delete','Delete','',1,1)`,
		`INSERT INTO bookmarks (id,category_id,title,url,icon,"order",created_at) VALUES ('original','keep','Original','https://original.test','',0,1),('child','delete','Child','https://child.test','',0,1)`,
		`INSERT INTO todos (id,text,completed,created_at) VALUES ('todo','Keep',0,1)`,
		`INSERT INTO notes (id,title,content,updated_at) VALUES ('note','Keep','Content',1)`,
		`CREATE TRIGGER reject_settings BEFORE INSERT ON settings BEGIN SELECT RAISE(ABORT, 'test failure'); END`,
	} {
		if _, err := h.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	payload := `{"deletedCategoryIds":["delete"],"deletedTodoIds":["todo"],"deletedNoteIds":["note"],"categories":[{"id":"keep","title":"Changed","links":[]}],"settings":{"title":"fail"}}`
	rec := putCurrentData(t, h, bytes.NewBufferString(payload))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
	}
	for table, want := range map[string]int{"categories": 2, "bookmarks": 2, "todos": 1, "notes": 1} {
		var count int
		if err := h.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Errorf("rollback: %s count = %d, want %d", table, count, want)
		}
	}
	var title string
	if err := h.DB.QueryRow(`SELECT title FROM categories WHERE id='keep'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "Keep" {
		t.Fatalf("category update was not rolled back: %s", title)
	}
}

func TestPutData_PinnedLinksPresence(t *testing.T) {
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"omitted preserves", `{"settings":{"title":"new"}}`, `[{"id":"old","title":"Old","url":"https://old.test"}]`},
		{"null preserves", `{"pinnedLinks":null}`, `[{"id":"old","title":"Old","url":"https://old.test"}]`},
		{"empty clears", `{"pinnedLinks":[]}`, `[]`},
		{"values replace", `{"pinnedLinks":[{"id":"new","title":"New","url":"https://new.test"}]}`, `[{"id":"new","title":"New","url":"https://new.test"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setupHandler(t)
			if _, err := h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('pinnedLinks', '[{"id":"old","title":"Old","url":"https://old.test"}]')`); err != nil {
				t.Fatal(err)
			}
			rec := putCurrentData(t, h, bytes.NewBufferString(tc.payload))
			if rec.Code != http.StatusOK {
				t.Fatalf("PUT: %d: %s", rec.Code, rec.Body.String())
			}
			var got string
			if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='pinnedLinks'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("pinnedLinks = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPutData_InvalidPinnedLinks(t *testing.T) {
	h := setupHandler(t)
	if _, err := h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('pinnedLinks', '[]')`); err != nil {
		t.Fatal(err)
	}
	rec := putCurrentData(t, h, bytes.NewBufferString(`{"pinnedLinks":{"bad":true}}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var got string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='pinnedLinks'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != `[]` {
		t.Fatalf("invalid request changed pinnedLinks to %s", got)
	}
}

func TestPutData_InvalidJSON(t *testing.T) {
	h := setupHandler(t)

	rec := putCurrentData(t, h, bytes.NewBufferString("{invalid"))

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestPutData_RequiresExactCurrentETag(t *testing.T) {
	h := setupHandler(t)
	seed := putCurrentData(t, h, bytes.NewBufferString(`{"categories":[{"id":"a","title":"A","links":[{"id":"b","title":"B","url":"https://b.test"}]}]}`))
	if seed.Code != http.StatusOK || seed.Body.String() != "{\"success\":true}\n" {
		t.Fatalf("seed PUT: %d: %s", seed.Code, seed.Body)
	}
	oldTag := seed.Header().Get("ETag")
	if oldTag == "" || oldTag != getDataETag(t, h) {
		t.Fatalf("PUT ETag %q does not match the next GET", oldTag)
	}

	// The bookmark CRUD updates content without bumping created_at.
	if _, err := queries.UpdateBookmark(context.Background(), h.DB, "b", model.BookmarkInput{
		CategoryID: "a", Title: "Renamed", URL: "https://b.test",
	}); err != nil {
		t.Fatal(err)
	}
	currentTag := getDataETag(t, h)
	if oldTag == currentTag || currentTag[0] != '"' || currentTag[len(currentTag)-1] != '"' {
		t.Fatalf("expected a new strong ETag after CRUD: previous=%q current=%q", oldTag, currentTag)
	}
	anon := httptest.NewRecorder()
	h.GetData()(anon, httptest.NewRequest(http.MethodGet, "/api/v1/data", nil))

	for _, tc := range []struct {
		name string
		tags []string
		want int
	}{
		{"missing", nil, http.StatusPreconditionRequired},
		{"stale", []string{oldTag}, http.StatusPreconditionFailed},
		{"anonymous", []string{anon.Header().Get("ETag")}, http.StatusPreconditionFailed},
		{"weak", []string{"W/" + currentTag}, http.StatusPreconditionFailed},
		{"wildcard", []string{"*"}, http.StatusPreconditionFailed},
		{"list", []string{currentTag + ", " + oldTag}, http.StatusPreconditionFailed},
		{"duplicate lines", []string{currentTag, currentTag}, http.StatusPreconditionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/v1/data", bytes.NewBufferString(`{"deletedCategoryIds":["a"],"settings":{"title":"stale"}}`))
			for _, tag := range tc.tags {
				req.Header.Add("If-Match", tag)
			}
			rec := httptest.NewRecorder()
			h.PutData()(rec, req)
			if rec.Code != tc.want || rec.Header().Get("ETag") != "" || getDataETag(t, h) != currentTag {
				t.Fatalf("PUT status=%d ETag=%q body=%s; want %d and unchanged snapshot", rec.Code, rec.Header().Get("ETag"), rec.Body, tc.want)
			}
		})
	}
}

func TestPutData_ConcurrentSavesUseSameBaseline(t *testing.T) {
	h := setupHandler(t)
	baseline := getDataETag(t, h)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, payload := range []string{`{"settings":{"title":"first"}}`, `{"settings":{"title":"second"}}`} {
		go func() {
			<-start
			req := httptest.NewRequest(http.MethodPut, "/api/v1/data", bytes.NewBufferString(payload))
			req.Header.Set("If-Match", baseline)
			rec := httptest.NewRecorder()
			h.PutData()(rec, req)
			results <- rec
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.Code != http.StatusOK {
		a, b = b, a
	}
	if a.Code != http.StatusOK || b.Code != http.StatusPreconditionFailed || a.Header().Get("ETag") != getDataETag(t, h) {
		t.Fatalf("want one committed write and one 412; got %d (%s) and %d (%s)", a.Code, a.Body, b.Code, b.Body)
	}
}

// 回归锁定：笔记/待办属敏感个人数据，仅登录后随 /api/v1/data 下发；
// 匿名首页只应拿到书签导航内容。
func TestGetData_HidesNotesTodosForAnonymous(t *testing.T) {
	h := setupHandler(t)
	now := model.Now()

	if _, err := h.DB.Exec(`INSERT INTO notes (id, title, content, updated_at) VALUES ('n1', '私密笔记', '内容', ?)`, now); err != nil {
		t.Fatalf("seed note: %v", err)
	}
	if _, err := h.DB.Exec(`INSERT INTO todos (id, text, completed, created_at) VALUES ('t1', '私密任务', 0, ?)`, now); err != nil {
		t.Fatalf("seed todo: %v", err)
	}
	if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES ('session_secret', 'test-secret')`); err != nil {
		t.Fatalf("seed session_secret: %v", err)
	}

	// 匿名请求：notes/todos 必须不下发
	rec := httptest.NewRecorder()
	h.GetData()(rec, httptest.NewRequest("GET", "/api/v1/data", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var anon dataExport
	if err := json.NewDecoder(rec.Body).Decode(&anon); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(anon.Notes) != 0 || len(anon.Todos) != 0 {
		t.Errorf("匿名响应不得携带笔记/待办, got notes=%d todos=%d", len(anon.Notes), len(anon.Todos))
	}

	// 登录请求：完整下发
	req := httptest.NewRequest("GET", "/api/v1/data", nil)
	req.AddCookie(&http.Cookie{Name: session.CookieName, Value: session.Sign("u1", "test-secret")})
	recAuth := httptest.NewRecorder()
	h.GetData()(recAuth, req)
	var authed dataExport
	if err := json.NewDecoder(recAuth.Body).Decode(&authed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(authed.Notes) != 1 || len(authed.Todos) != 1 {
		t.Errorf("登录后应完整下发, got notes=%d todos=%d", len(authed.Notes), len(authed.Todos))
	}
	anonTag, authedTag := rec.Header().Get("ETag"), recAuth.Header().Get("ETag")
	if anonTag == "" || authedTag == "" || anonTag == authedTag ||
		rec.Header().Get("Cache-Control") != "no-store" || recAuth.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected distinct, non-cacheable anonymous and authenticated snapshots: %q vs %q", anonTag, authedTag)
	}
	// Private-only edits must not change the anonymous ETag.
	if _, err := h.DB.Exec(`UPDATE notes SET content='changed' WHERE id='n1'`); err != nil {
		t.Fatal(err)
	}
	after := httptest.NewRecorder()
	h.GetData()(after, httptest.NewRequest("GET", "/api/v1/data", nil))
	if after.Header().Get("ETag") != anonTag || getDataETag(t, h) == authedTag {
		t.Fatal("private edit should only change the authenticated snapshot ETag")
	}
}

// 书签当前所在分类不在 payload 里（如其它客户端移走）或 payload 内 id 重复时，曾因主键冲突整次 500 回滚；
// 删除被移动的文件夹也不能经 parent_id 级联删掉其它分类里、payload 未提及的子项。
func TestPutData_BookmarkIDConflicts(t *testing.T) {
	h := setupHandler(t)
	for _, query := range []string{
		`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('a','A','',0,1),('b','B','',1,1),('c','C','',2,1)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('f','c',NULL,'F','','',0,1,1),('u','c',NULL,'U','https://u.test','',1,1,0),('l','b',NULL,'L','https://l.test','',0,1,0)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('k1','c','f','K1','https://k1.test','',0,1,0),('k2','c','f','K2','https://k2.test','',1,1,0)`,
	} {
		if _, err := h.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	// 旧标签页不知道分类 c：仍把 f（只含 k1）放在 a 里，且 l 同时出现在 a 和 b。
	payload := `{"categories":[{"id":"a","title":"A","links":[{"id":"f","title":"F","type":"folder","children":[{"id":"k1","title":"K1","url":"https://k1.test"}]},{"id":"l","title":"L","url":"https://l.test"}]},{"id":"b","title":"B","links":[{"id":"l","title":"L","url":"https://l.test"}]}]}`
	rec := putCurrentData(t, h, bytes.NewBufferString(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d: %s", rec.Code, rec.Body.String())
	}
	bookmarks, err := queries.GetAllBookmarks(context.Background(), h.DB, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, bm := range bookmarks {
		id := bm.ID
		if bm.CategoryID == "b" && id != "l" {
			id = "copy" // 重复出现的 l 换新 id 保存
		}
		got[id] = bm.CategoryID + "/" + bm.ParentID
	}
	want := map[string]string{"f": "a/", "k1": "a/f", "l": "a/", "copy": "b/", "k2": "c/", "u": "c/"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("category/parent = %v, want %v", got, want)
	}
}

// created_at 即导出的 updatedAt：upsert 不更新它时，保存后重新拉取总比本地旧，"请点击保存"反复出现。
func TestPutData_CategoryUpdatedAtPersisted(t *testing.T) {
	h := setupHandler(t)
	for _, payload := range []string{
		`{"categories":[{"id":"c","title":"Old","updatedAt":100}]}`,
		`{"categories":[{"id":"c","title":"New","updatedAt":200}]}`,
	} {
		rec := putCurrentData(t, h, bytes.NewBufferString(payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT: %d: %s", rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	h.GetData()(rec, httptest.NewRequest("GET", "/api/v1/data", nil))
	var out dataExport
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Categories) != 1 || out.Categories[0].Title != "New" || out.Categories[0].UpdatedAt != 200 {
		t.Fatalf("categories = %+v, want New@200", out.Categories)
	}
}

// 登录后 todos/notes 为空也输出 []，匿名时两个键都省略。
func TestGetData_TodosNotesKeys(t *testing.T) {
	h := setupHandler(t)
	if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES ('session_secret', 'test-secret')`); err != nil {
		t.Fatal(err)
	}
	for _, loggedIn := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/api/v1/data", nil)
		if loggedIn {
			req.AddCookie(&http.Cookie{Name: session.CookieName, Value: session.Sign("u1", "test-secret")})
		}
		rec := httptest.NewRecorder()
		h.GetData()(rec, req)
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"todos", "notes"} {
			got, present := raw[key]
			if (loggedIn && string(got) != "[]") || (!loggedIn && present) {
				t.Errorf("loggedIn=%v: %s = %s (present=%v)", loggedIn, key, got, present)
			}
		}
	}
}

// 旧 Node 后端写入的 icon=NULL 曾让 GET /data 与备份导出 500；启动迁移需把它们改成空串。
func TestMigrate_LegacyNullIconReadable(t *testing.T) {
	h := setupHandler(t)
	for _, query := range []string{
		`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('c','C',NULL,0,1)`,
		`INSERT INTO bookmarks (id,category_id,title,url,icon,"order",created_at) VALUES ('b','c','B','https://b.test',NULL,0,1)`,
	} {
		if _, err := h.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(h.DB); err != nil {
		t.Fatal(err)
	}
	for name, handler := range map[string]http.HandlerFunc{"GET /data": h.GetData(), "GET /admin/backup": h.ExportBackup()} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d: %s", name, rec.Code, rec.Body.String())
		}
	}
}

// 旧版改文件夹分类只改了文件夹本身：子树留在原分类，GetData 看不到，下次整体保存还会被删掉。
func TestMigrate_AlignsSubtreeCategories(t *testing.T) {
	h := setupHandler(t)
	for _, query := range []string{
		`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('a','A','',0,1),('b','B','',1,1)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('f','a',NULL,'F','','',0,1,1),('stay','b',NULL,'Stay','https://stay.test','',1,1,0)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('sub','b','f','Sub','','',0,1,1)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('leaf','b','sub','Leaf','https://leaf.test','',0,1,0)`,
	} {
		if _, err := h.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(h.DB); err != nil {
		t.Fatal(err)
	}
	bookmarks, err := queries.GetAllBookmarks(context.Background(), h.DB, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, bm := range bookmarks {
		got[bm.ID] = bm.CategoryID
	}
	if want := map[string]string{"f": "a", "sub": "a", "leaf": "a", "stay": "b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("categories = %v, want %v", got, want)
	}
}

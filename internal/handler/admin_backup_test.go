package handler

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/YingXiaoMo/nav/internal/db"
	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/secret"
	"github.com/YingXiaoMo/nav/internal/service"
	"modernc.org/sqlite"
)

func TestBackup_RoundTripIncludesAllData(t *testing.T) {
	t.Setenv(secret.EnvKey, "backup-test-key")
	h := setupHandler(t)
	h.DockerMeta = service.NewDockerMetadataStore(filepath.Join(t.TempDir(), "docker.json"))
	title := "Backup"
	input := adminBackupImport{
		Version: 1, Settings: map[string]*string{"title": &title},
		Categories: []backupCategory{{ID: "cat", Title: "Category", Icon: "Folder", Order: 2, CreatedAt: 11}},
		Bookmarks: []backupBookmark{
			{ID: "child", CategoryID: "cat", ParentID: "folder", Title: "Child", URL: "https://child.test", Icon: "Link", Description: "Description", Order: 0, CreatedAt: 12},
			{ID: "folder", CategoryID: "cat", IsFolder: 1, Title: "Folder", Order: 1, CreatedAt: 13},
		},
		Todos:          []model.Todo{{ID: "todo", Text: "Done", Completed: true, CreatedAt: 14}},
		Notes:          []model.Note{{ID: "note", Title: "Note", Content: "Content", UpdatedAt: 15}},
		MonitorTargets: []backupMonitorTarget{{ID: "mt", Name: "Monitor", URL: "https://monitor.test", Icon: "Server", MAC: "aa:bb:cc:dd:ee:ff", Timeout: 1000, CreatedAt: 16, SSHUser: "user", SSHPass: secret.Encrypt("private"), CheckType: "ssh"}},
		DockerMetadata: map[string]model.DockerMetadata{"app": {Name: "app", Label: "App", Icon: "Box", URL: "https://app.test", Order: 3}},
	}
	if _, err := h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('session_secret','local-secret')`); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ImportBackup()(rec, httptest.NewRequest("POST", "/api/v1/admin/backup", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.ExportBackup()(rec, httptest.NewRequest("GET", "/api/v1/admin/backup", nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d: %s", rec.Code, rec.Body.String())
	}
	var output adminBackupImport
	if err := json.Unmarshal(rec.Body.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(output, input) {
		t.Fatalf("backup round trip changed data:\ngot  %+v\nwant %+v", output, input)
	}
	if _, exposed := output.Settings["session_secret"]; exposed {
		t.Fatal("session secret leaked")
	}
}

func TestExportBackup_FailsInsteadOfReturningPartialBackup(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"query error", `DROP TABLE monitor_targets`},
		{"scan error", `INSERT INTO monitor_targets (id,name,url,timeout,created_at) VALUES ('bad','Bad','https://bad.test','not a number',1)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setupHandler(t)
			if _, err := h.DB.Exec(tc.query); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			h.ExportBackup()(rec, httptest.NewRequest("GET", "/api/v1/admin/backup", nil))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("got %d, want 500: %s", rec.Code, rec.Body.String())
			}
			if _, err := h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('after-error','works')`); err != nil {
				t.Fatalf("export did not release transaction: %v", err)
			}
		})
	}
}

func TestExportBackup_ConsistentSnapshotDuringWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var writer *sql.DB
	writes := 0
	gate := "backup_snapshot_gate_" + model.NewID()
	// A view hook commits a writer between the first and later table reads.
	if err := sqlite.RegisterScalarFunction(gate, 0, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
		if writes != 0 {
			return int64(1), nil
		}
		writes++
		tx, err := writer.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE settings SET value='new' WHERE key='title'`); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE todos SET text='new' WHERE id='todo'`); err != nil {
			return nil, err
		}
		return int64(1), tx.Commit()
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.db")
	database, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := db.Migrate(database); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO settings (key,value) VALUES ('title','old')`,
		`INSERT INTO todos (id,text,completed,created_at) VALUES ('todo','old',0,1)`,
		`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('cat','Category','',0,1)`,
		`ALTER TABLE categories RENAME TO snapshot_categories`,
		`CREATE VIEW categories AS SELECT * FROM snapshot_categories WHERE "` + gate + `"() = 1`,
	} {
		if _, err := database.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	writer, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	h := &Handler{DB: database}
	rec := httptest.NewRecorder()
	h.ExportBackup()(rec, httptest.NewRequest("GET", "/api/v1/admin/backup", nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	var backup adminBackupExport
	if err := json.Unmarshal(rec.Body.Bytes(), &backup); err != nil {
		t.Fatal(err)
	}
	if writes != 1 {
		t.Fatalf("writer hook ran %d times", writes)
	}
	if backup.Settings["title"] != "old" || len(backup.Todos) != 1 || backup.Todos[0].Text != "old" {
		t.Fatalf("backup mixed snapshots: %+v", backup)
	}
	var live string
	if err := database.QueryRow(`SELECT text FROM todos WHERE id='todo'`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != "new" {
		t.Fatal("concurrent writer did not commit")
	}
}

type backupNotifyTransport func(*http.Request) (*http.Response, error)

func (f backupNotifyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestImportBackup_ReloadsNotifierAfterCommit(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer down.Close()

	for _, tc := range []struct {
		name       string
		oldEnabled bool
		provided   bool
		enabled    bool
		rollback   bool
		wantPosts  []string
	}{
		{name: "enabled", provided: true, enabled: true, wantPosts: []string{"/new"}},
		{name: "disabled", oldEnabled: true, provided: true},
		{name: "omitted preserves sender and cooldown", oldEnabled: true, wantPosts: []string{"/old"}},
		{name: "commit rollback preserves sender", oldEnabled: true, provided: true, rollback: true, wantPosts: []string{"/old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts []string
			transport := http.DefaultTransport
			http.DefaultTransport = backupNotifyTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.Host != "notify.test" {
					return nil, fmt.Errorf("unexpected notification request: %s %s", r.Method, r.URL)
				}
				posts = append(posts, r.URL.Path)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			})
			t.Cleanup(func() { http.DefaultTransport = transport })

			h := setupHandler(t)
			h.HealthChecker = service.NewHealthChecker(h.DB)
			defer h.HealthChecker.Stop()
			cfg := func(enabled bool, path string) string {
				raw, err := json.Marshal(map[string]any{"enabled": enabled, "apprise_url": "https://notify.test" + path})
				if err != nil {
					t.Fatal(err)
				}
				return string(raw)
			}
			old := cfg(tc.oldEnabled, "/old")
			if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES ('monitor_notify', ?)`, old); err != nil {
				t.Fatal(err)
			}
			h.reloadNotifier(old)
			targets := []backupMonitorTarget{
				{ID: "warm", Name: "Warm", URL: down.URL, Timeout: 1000, CreatedAt: 1},
				{ID: "fresh", Name: "Fresh", URL: down.URL, Timeout: 1000, CreatedAt: 1},
			}
			for _, target := range targets {
				if _, err := h.DB.Exec(`INSERT INTO monitor_targets (id, name, url, timeout, created_at) VALUES (?, ?, ?, ?, ?)`, target.ID, target.Name, target.URL, target.Timeout, target.CreatedAt); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.provided {
				h.HealthChecker.CheckNow("warm")
				if !reflect.DeepEqual(posts, []string{"/old"}) {
					t.Fatalf("initial notification: %v", posts)
				}
				posts = nil
			}
			input := adminBackupImport{
				Version: 1, Settings: map[string]*string{}, Categories: []backupCategory{},
				Bookmarks: []backupBookmark{}, Todos: []model.Todo{}, Notes: []model.Note{}, MonitorTargets: targets,
			}
			next := cfg(tc.enabled, "/new")
			if tc.provided {
				input.Settings["monitor_notify"] = &next
			}
			wantStatus, wantConfig := http.StatusOK, old
			if tc.rollback {
				// Fail at Commit, after every restore statement has succeeded.
				if _, err := h.DB.Exec(`CREATE TABLE backup_commit_guard (category_id TEXT REFERENCES categories(id) DEFERRABLE INITIALLY DEFERRED);
					CREATE TRIGGER backup_commit_failure AFTER INSERT ON todos BEGIN INSERT INTO backup_commit_guard VALUES ('missing'); END`); err != nil {
					t.Fatal(err)
				}
				input.Todos = []model.Todo{{ID: "fail", Text: "fail", CreatedAt: 1}}
				wantStatus = http.StatusInternalServerError
			} else if tc.provided {
				wantConfig = next
			}
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			h.ImportBackup()(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup", bytes.NewReader(raw)))
			if rec.Code != wantStatus {
				t.Fatalf("import: %d, want %d: %s", rec.Code, wantStatus, rec.Body.String())
			}
			var stored string
			if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='monitor_notify'`).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			if stored != wantConfig {
				t.Fatalf("stored configuration = %s, want %s", stored, wantConfig)
			}
			if !tc.provided {
				h.HealthChecker.CheckNow("warm")
			}
			h.HealthChecker.CheckNow("fresh")
			if !reflect.DeepEqual(posts, tc.wantPosts) {
				t.Fatalf("notification requests = %v, want %v", posts, tc.wantPosts)
			}
		})
	}
}

func TestImportBackup_PreservesSessionSecret(t *testing.T) {
	h := setupHandler(t)

	seed := `INSERT INTO settings (key, value) VALUES ('session_secret', 'orig-secret'), ('custom_setting', 'keep'), ('title', 'Old Title')`
	if _, err := h.DB.Exec(seed); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	payload := `{"version":1,"settings":{"session_secret":"evil-override","title":"Imported Title"},"categories":[],"bookmarks":[],"todos":[],"notes":[],"monitorTargets":[]}`
	req := httptest.NewRequest("POST", "/api/v1/admin/backup", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ImportBackup()(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var secret string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='session_secret'`).Scan(&secret); err != nil {
		t.Fatalf("session_secret 查询失败（疑似被删）: %v", err)
	}
	if secret != "orig-secret" {
		t.Errorf("session_secret 被覆盖为 %q —— 导入必须以导入前的现值保留保护键", secret)
	}

	var title string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='title'`).Scan(&title); err != nil {
		t.Fatalf("title 查询失败: %v", err)
	}
	if title != "Imported Title" {
		t.Errorf("备份提供的普通键应正常导入, got %q", title)
	}

	var customSetting string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='custom_setting'`).Scan(&customSetting); err != nil {
		t.Fatalf("custom setting 查询失败: %v", err)
	}
	if customSetting != `keep` {
		t.Errorf("未随备份提供的现有键应保留, got %q", customSetting)
	}
}

// 旧版备份可能带着分类不一致的子树，导入时就要对齐，不能等下次重启迁移。
func TestImportBackup_AlignsSubtreeCategories(t *testing.T) {
	h := setupHandler(t)
	raw, err := json.Marshal(adminBackupExport{
		Version:    1,
		Settings:   map[string]string{},
		Categories: []backupCategory{{ID: "a", Title: "A", CreatedAt: 1}, {ID: "b", Title: "B", Order: 1, CreatedAt: 1}},
		Bookmarks: []backupBookmark{
			{ID: "leaf", CategoryID: "b", ParentID: "f", Title: "Leaf", URL: "https://leaf.test", CreatedAt: 1},
			{ID: "f", CategoryID: "a", IsFolder: 1, Title: "F", CreatedAt: 1},
		},
		Todos: []model.Todo{}, Notes: []model.Note{}, MonitorTargets: []backupMonitorTarget{},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ImportBackup()(rec, httptest.NewRequest("POST", "/api/v1/admin/backup", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d: %s", rec.Code, rec.Body.String())
	}
	var category string
	if err := h.DB.QueryRow(`SELECT category_id FROM bookmarks WHERE id='leaf'`).Scan(&category); err != nil {
		t.Fatal(err)
	}
	if category != "a" {
		t.Fatalf("leaf category = %s, want a", category)
	}
}

func TestImportBackup_InvalidFileLeavesDataUntouched(t *testing.T) {
	h := setupHandler(t)
	const path = "/api/v1/admin/backup"
	const seed = `{"version":1,"settings":{"title":"original"},"categories":[{"id":"original-cat"}],"bookmarks":[{"id":"original-link","categoryId":"original-cat"}],"todos":[{"id":"original-todo"}],"notes":[{"id":"original-note"}],"monitorTargets":[{"id":"original-monitor"}]}`
	rec := httptest.NewRecorder()
	h.ImportBackup()(rec, httptest.NewRequest("POST", path, strings.NewReader(seed)))
	if rec.Code != http.StatusOK {
		t.Fatalf("seed import: %d: %s", rec.Code, rec.Body.String())
	}

	snapshot := func() adminBackupExport {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ExportBackup()(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("export: %d: %s", rec.Code, rec.Body.String())
		}
		var data adminBackupExport
		if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		data.ExportedAt = 0
		return data
	}
	before := snapshot()
	assertRejected := func(t *testing.T, payload, message string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ImportBackup()(rec, httptest.NewRequest("POST", path, strings.NewReader(payload)))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), message) {
			t.Fatalf("invalid import: %d: %s", rec.Code, rec.Body.String())
		}
		if got := snapshot(); !reflect.DeepEqual(got, before) {
			t.Fatalf("invalid restore modified data: %+v", got)
		}
	}
	const valid = `"version":1,"settings":{"title":"replacement"},"categories":[{"id":"cat"}],"bookmarks":[],"todos":[],"notes":[],"monitorTargets":[]`
	for _, name := range []string{"settings", "categories", "bookmarks", "todos", "notes", "monitorTargets"} {
		t.Run("missing or null "+name, func(t *testing.T) {
			for _, value := range []string{"", "null"} {
				t.Run("value="+value, func(t *testing.T) {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal([]byte("{"+valid+"}"), &fields); err != nil {
						t.Fatal(err)
					}
					if value == "" {
						delete(fields, name)
					} else {
						fields[name] = json.RawMessage(value)
					}
					raw, err := json.Marshal(fields)
					if err != nil {
						t.Fatal(err)
					}
					assertRejected(t, string(raw), name)
				})
			}
		})
	}

	for _, tc := range []struct{ name, old, replacement, message string }{
		{"unsupported version", `"version":1`, `"version":2`, "版本"},
		{"settings array", `{"title":"replacement"}`, `[]`, "JSON"},
		{"null settings value", `"replacement"`, `null`, "字符串"},
		{"collection object", `"notes":[]`, `"notes":{}`, "JSON"},
		{"missing category", `"bookmarks":[]`, `"bookmarks":[{"id":"b","categoryId":"missing"}]`, "分类不存在"},
		{"missing parent", `"bookmarks":[]`, `"bookmarks":[{"id":"b","categoryId":"cat","parentId":"missing"}]`, "父书签不存在"},
		{"self cycle", `"bookmarks":[]`, `"bookmarks":[{"id":"b","categoryId":"cat","parentId":"b"}]`, "循环"},
		{"two node cycle", `"bookmarks":[]`, `"bookmarks":[{"id":"a","categoryId":"cat","parentId":"b"},{"id":"b","categoryId":"cat","parentId":"a"}]`, "循环"},
		{"trailing JSON", `"monitorTargets":[]`, `"monitorTargets":[]} {`, "JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := "{" + strings.Replace(valid, tc.old, tc.replacement, 1) + "}"
			assertRejected(t, payload, tc.message)
		})
	}
}

func TestBackup_SizeLimitRoundTrip(t *testing.T) {
	const path = "/api/v1/admin/backup"
	source := setupHandler(t)
	if _, err := source.DB.Exec(`INSERT INTO notes (id, content, updated_at) VALUES ('note', '<&中"', 1)`); err != nil {
		t.Fatal(err)
	}
	export := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		source.ExportBackup()(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	base := export()
	if base.Code != http.StatusOK {
		t.Fatalf("base export: %d: %s", base.Code, base.Body.String())
	}
	padding := strings.Repeat("x", maxAdminBackupBytes-base.Body.Len())
	if _, err := source.DB.Exec(`UPDATE notes SET content=content||? WHERE id='note'`, padding); err != nil {
		t.Fatal(err)
	}
	exact := export()
	if exact.Code != http.StatusOK || exact.Body.Len() != maxAdminBackupBytes {
		t.Fatalf("boundary export: status=%d size=%d", exact.Code, exact.Body.Len())
	}

	target := setupHandler(t)
	rec := httptest.NewRecorder()
	target.ImportBackup()(rec, httptest.NewRequest("POST", path, bytes.NewReader(exact.Body.Bytes())))
	if rec.Code != http.StatusOK {
		t.Fatalf("boundary restore: %d: %s", rec.Code, rec.Body.String())
	}
	var content string
	if err := target.DB.QueryRow(`SELECT content FROM notes WHERE id='note'`).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if content != `<&中"`+padding {
		t.Fatalf("boundary restore changed the note (length=%d)", len(content))
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", path, io.MultiReader(bytes.NewReader(exact.Body.Bytes()), strings.NewReader(" ")))
	target.ImportBackup()(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "10 MiB") {
		t.Fatalf("oversized import: %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := source.DB.Exec(`UPDATE notes SET content=content||'x' WHERE id='note'`); err != nil {
		t.Fatal(err)
	}
	over := export()
	if over.Code != http.StatusRequestEntityTooLarge || !strings.Contains(over.Body.String(), "10 MiB") {
		t.Fatalf("oversized export: status=%d size=%d", over.Code, over.Body.Len())
	}
}

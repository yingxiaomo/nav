package handler

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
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
	input := adminBackupImport{
		Version: 1, Settings: map[string]string{"title": "Backup"},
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

// 回归锁定：备份导入不得丢失 session_secret。
// 历史 bug：导入先 DELETE 全部 settings，body.Settings 跳过保护键后，
// "保留现有设置"循环又因备份文件（Go 导出含 session_secret）里存在该键
// 而跳过恢复 → 导入完成即全员会话失效。
func TestImportBackup_PreservesSessionSecret(t *testing.T) {
	h := setupHandler(t)

	seed := `INSERT INTO settings (key, value) VALUES ('session_secret', 'orig-secret'), ('bot_config', '{"token":"keep"}')`
	if _, err := h.DB.Exec(seed); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	body := map[string]any{
		"version":  1,
		"settings": map[string]string{"session_secret": "evil-override", "title": "Imported Title"},
	}
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/admin/backup", bytes.NewReader(payload))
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

	var botCfg string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='bot_config'`).Scan(&botCfg); err != nil {
		t.Fatalf("bot_config 查询失败: %v", err)
	}
	if botCfg != `{"token":"keep"}` {
		t.Errorf("未随备份提供的现有键应保留, got %q", botCfg)
	}
}

// 旧版备份可能带着分类不一致的子树，导入时就要对齐，不能等下次重启迁移。
func TestImportBackup_AlignsSubtreeCategories(t *testing.T) {
	h := setupHandler(t)
	raw, err := json.Marshal(adminBackupImport{
		Version:    1,
		Categories: []backupCategory{{ID: "a", Title: "A", CreatedAt: 1}, {ID: "b", Title: "B", Order: 1, CreatedAt: 1}},
		Bookmarks: []backupBookmark{
			{ID: "leaf", CategoryID: "b", ParentID: "f", Title: "Leaf", URL: "https://leaf.test", CreatedAt: 1},
			{ID: "f", CategoryID: "a", IsFolder: 1, Title: "F", CreatedAt: 1},
		},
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

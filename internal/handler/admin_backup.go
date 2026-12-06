package handler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/YingXiaoMo/nav/internal/db"
	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/remote"
	"github.com/YingXiaoMo/nav/internal/secret"
)

const (
	maxAdminBackupBytes = 10 << 20 // 10 MiB
	adminBackupTooLarge = "全量备份超过 10 MiB"
)

// ===== Backup v1 types =====

type backupCategory struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Icon      string `json:"icon,omitempty"`
	Order     int    `json:"order"`
	CreatedAt int64  `json:"createdAt"`
}

type backupBookmark struct {
	ID          string `json:"id"`
	CategoryID  string `json:"categoryId"`
	ParentID    string `json:"parentId,omitempty"`
	IsFolder    int    `json:"isFolder,omitempty"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Icon        string `json:"icon,omitempty"`
	Description string `json:"description,omitempty"`
	Order       int    `json:"order"`
	CreatedAt   int64  `json:"createdAt"`
}

type backupMonitorTarget struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Icon      string `json:"icon,omitempty"`
	MAC       string `json:"mac,omitempty"`
	Timeout   int    `json:"timeout"`
	CreatedAt int64  `json:"createdAt"`
	SSHUser   string `json:"sshUser,omitempty"`
	SSHPass   string `json:"sshPass,omitempty"`
	CheckType string `json:"checkType,omitempty"`
}

type adminBackupExport struct {
	Version        int                             `json:"version"`
	ExportedAt     int64                           `json:"exportedAt"`
	Settings       map[string]string               `json:"settings"`
	Categories     []backupCategory                `json:"categories"`
	Bookmarks      []backupBookmark                `json:"bookmarks"`
	Todos          []model.Todo                    `json:"todos"`
	Notes          []model.Note                    `json:"notes"`
	MonitorTargets []backupMonitorTarget           `json:"monitorTargets"`
	DockerMetadata map[string]model.DockerMetadata `json:"dockerMetadata,omitempty"`
}

type adminBackupImport struct {
	Version        int                             `json:"version"`
	Settings       map[string]*string              `json:"settings"`
	Categories     []backupCategory                `json:"categories"`
	Bookmarks      []backupBookmark                `json:"bookmarks"`
	Todos          []model.Todo                    `json:"todos"`
	Notes          []model.Note                    `json:"notes"`
	MonitorTargets []backupMonitorTarget           `json:"monitorTargets"`
	DockerMetadata map[string]model.DockerMetadata `json:"dockerMetadata,omitempty"`
}

// ===== Handlers =====

// ExportBackup handles GET /api/v1/admin/backup.
func (h *Handler) ExportBackup() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tx, err := h.DB.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			slog.Error("备份导出: 开启事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		defer tx.Rollback()

		backup := adminBackupExport{
			Version: 1, ExportedAt: model.Now(), Settings: make(map[string]string),
			Categories: []backupCategory{}, Bookmarks: []backupBookmark{},
			Todos: []model.Todo{}, Notes: []model.Note{}, MonitorTargets: []backupMonitorTarget{},
		}
		// 所有表使用同一快照；查询/扫描失败时不可返回看似完整的部分备份。
		readRows := func(query string, scan func(*sql.Rows) error) error {
			rows, err := tx.QueryContext(r.Context(), query)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				if err := scan(rows); err != nil {
					return err
				}
			}
			return rows.Err()
		}

		if err := readRows(`SELECT key, value FROM settings`, func(rows *sql.Rows) error {
			var key, value string
			if err := rows.Scan(&key, &value); err != nil {
				return err
			}
			backup.Settings[key] = value
			return nil
		}); err != nil {
			slog.Error("备份导出: 获取设置失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		if err := readRows(`SELECT id, title, icon, "order", created_at FROM categories ORDER BY "order"`, func(rows *sql.Rows) error {
			var cat backupCategory
			if err := rows.Scan(&cat.ID, &cat.Title, &cat.Icon, &cat.Order, &cat.CreatedAt); err != nil {
				return err
			}
			backup.Categories = append(backup.Categories, cat)
			return nil
		}); err != nil {
			slog.Error("备份导出: 获取分类失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		if err := readRows(`SELECT id, category_id, COALESCE(parent_id,''), title, url, icon, COALESCE(description,''), "order", created_at, is_folder FROM bookmarks ORDER BY "order"`, func(rows *sql.Rows) error {
			var bm backupBookmark
			if err := rows.Scan(&bm.ID, &bm.CategoryID, &bm.ParentID, &bm.Title, &bm.URL, &bm.Icon, &bm.Description, &bm.Order, &bm.CreatedAt, &bm.IsFolder); err != nil {
				return err
			}
			backup.Bookmarks = append(backup.Bookmarks, bm)
			return nil
		}); err != nil {
			slog.Error("备份导出: 获取书签失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		if err := readRows(`SELECT id, text, completed, created_at FROM todos ORDER BY created_at`, func(rows *sql.Rows) error {
			var todo model.Todo
			if err := rows.Scan(&todo.ID, &todo.Text, &todo.Completed, &todo.CreatedAt); err != nil {
				return err
			}
			backup.Todos = append(backup.Todos, todo)
			return nil
		}); err != nil {
			slog.Error("备份导出: 获取待办失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		if err := readRows(`SELECT id, title, content, updated_at FROM notes ORDER BY updated_at DESC`, func(rows *sql.Rows) error {
			var note model.Note
			if err := rows.Scan(&note.ID, &note.Title, &note.Content, &note.UpdatedAt); err != nil {
				return err
			}
			backup.Notes = append(backup.Notes, note)
			return nil
		}); err != nil {
			slog.Error("备份导出: 获取笔记失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		if err := readRows(`SELECT id, name, url, COALESCE(icon,''), COALESCE(mac,''), timeout, created_at, COALESCE(ssh_user,''), COALESCE(ssh_pass,''), COALESCE(check_type,'') FROM monitor_targets ORDER BY created_at`, func(rows *sql.Rows) error {
			var mt backupMonitorTarget
			if err := rows.Scan(&mt.ID, &mt.Name, &mt.URL, &mt.Icon, &mt.MAC, &mt.Timeout, &mt.CreatedAt, &mt.SSHUser, &mt.SSHPass, &mt.CheckType); err != nil {
				return err
			}
			backup.MonitorTargets = append(backup.MonitorTargets, mt)
			return nil
		}); err != nil {
			slog.Error("备份导出: 获取监控目标失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}

		for key := range protectedSettings {
			delete(backup.Settings, key)
		}
		if h.DockerMeta != nil {
			backup.DockerMetadata = h.DockerMeta.GetAll()
		}
		if err := tx.Commit(); err != nil {
			slog.Error("备份导出: 提交事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		payload, err := json.Marshal(backup)
		if err != nil {
			slog.Error("备份导出: 编码失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "备份导出失败")
			return
		}
		if len(payload) > maxAdminBackupBytes {
			model.RespondError(w, http.StatusRequestEntityTooLarge, adminBackupTooLarge)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if _, err := w.Write(payload); err != nil {
			slog.Error("备份导出: 写入响应失败", "error", err)
		}
	}
}

func (body adminBackupImport) validationMessage() string {
	if body.Version != 1 {
		return "不兼容的备份版本"
	}
	if body.Settings == nil {
		return "全量备份缺少有效的 settings 对象"
	}
	for _, value := range body.Settings {
		if value == nil {
			return "全量备份的 settings 值必须为字符串"
		}
	}
	if body.Categories == nil || body.Bookmarks == nil || body.Todos == nil || body.Notes == nil || body.MonitorTargets == nil {
		return "全量备份必须包含 categories、bookmarks、todos、notes 和 monitorTargets 数组"
	}

	categories := make(map[string]bool, len(body.Categories))
	for _, cat := range body.Categories {
		if cat.ID == "" || categories[cat.ID] {
			return "全量备份包含空白或重复的分类 ID"
		}
		categories[cat.ID] = true
	}
	parents := make(map[string]string, len(body.Bookmarks))
	for _, bm := range body.Bookmarks {
		if _, exists := parents[bm.ID]; bm.ID == "" || exists {
			return "全量备份包含空白或重复的书签 ID"
		}
		if !categories[bm.CategoryID] {
			return "全量备份中书签所属分类不存在"
		}
		parents[bm.ID] = bm.ParentID
	}

	// 回到同一次遍历的节点才是环；之前遍历过的路径已经验证。
	visited := make(map[string]string, len(parents))
	for start := range parents {
		for id := start; id != ""; id = parents[id] {
			if from, ok := visited[id]; ok {
				if from == start {
					return "全量备份中书签的父子关系存在循环"
				}
				break
			}
			if _, ok := parents[id]; !ok {
				return "全量备份中父书签不存在"
			}
			visited[id] = start
		}
	}
	return ""
}

// ImportBackup handles POST /api/v1/admin/backup.
func (h *Handler) ImportBackup() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAdminBackupBytes))
		if err != nil {
			var sizeErr *http.MaxBytesError
			if errors.As(err, &sizeErr) {
				model.RespondError(w, http.StatusRequestEntityTooLarge, adminBackupTooLarge)
			} else {
				model.RespondError(w, http.StatusBadRequest, "无法读取全量备份")
			}
			return
		}
		var body adminBackupImport
		if err := json.Unmarshal(payload, &body); err != nil {
			model.RespondError(w, http.StatusBadRequest, "文件不是有效的全量备份 JSON")
			return
		}
		if message := body.validationMessage(); message != "" {
			model.RespondError(w, http.StatusBadRequest, message)
			return
		}

		tx, err := h.DB.BeginTx(r.Context(), nil)
		if err != nil {
			slog.Error("备份导入: 开启事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "恢复失败")
			return
		}
		defer tx.Rollback()

		// 书签 parent_id 自引用外键：导入顺序按 "order" 排列而非拓扑序，
		// 子项可能先于父项插入，故在本事务内推迟外键检查到提交时。
		if _, err := tx.ExecContext(r.Context(), "PRAGMA defer_foreign_keys=ON"); err != nil {
			slog.Error("备份导入: 设置延迟外键失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "恢复失败")
			return
		}

		tables := []string{"bookmarks", "categories", "todos", "notes", "monitor_targets"}
		for _, t := range tables {
			if _, err := tx.ExecContext(r.Context(), "DELETE FROM "+t); err != nil {
				slog.Error("备份导入: 清空表失败", "error", err, "table", t)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}

		for key, setting := range body.Settings {
			// 保留保护键与备份未提供的设置；设备配置密码按入库要求静态加密。
			if protectedSettings[key] {
				slog.Warn("备份导入: 跳过受保护设置键", "key", key)
				continue
			}
			value := *setting
			if key == "device_config" {
				value = remote.EncryptDeviceConfigJSON(value)
			}
			if _, err := tx.ExecContext(r.Context(),
				"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value); err != nil {
				slog.Error("备份导入: 恢复设置失败", "error", err, "key", key)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}

		for _, cat := range body.Categories {
			if _, err := tx.ExecContext(r.Context(),
				`INSERT INTO categories (id, title, icon, "order", created_at) VALUES (?, ?, ?, ?, ?)`,
				cat.ID, cat.Title, cat.Icon, cat.Order, cat.CreatedAt); err != nil {
				slog.Error("备份导入: 恢复分类失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}

		for _, bm := range body.Bookmarks {
			var parentID any
			if bm.ParentID != "" {
				parentID = bm.ParentID
			}
			if _, err := tx.ExecContext(r.Context(),
				`INSERT INTO bookmarks (id, category_id, parent_id, title, url, icon, description, "order", created_at, is_folder) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				bm.ID, bm.CategoryID, parentID, bm.Title, bm.URL, bm.Icon, bm.Description, bm.Order, bm.CreatedAt, bm.IsFolder); err != nil {
				slog.Error("备份导入: 恢复书签失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}
		// 旧版备份里可能有子项与父项分类不一致的书签：不对齐则 GetData 看不到，下次整体保存还会删掉。
		if err := db.AlignBookmarkCategories(r.Context(), tx); err != nil {
			slog.Error("备份导入: 对齐书签分类失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "恢复失败")
			return
		}

		for _, todo := range body.Todos {
			completed := 0
			if todo.Completed {
				completed = 1
			}
			if _, err := tx.ExecContext(r.Context(),
				"INSERT INTO todos (id, text, completed, created_at) VALUES (?, ?, ?, ?)",
				todo.ID, todo.Text, completed, todo.CreatedAt); err != nil {
				slog.Error("备份导入: 恢复待办失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}

		for _, note := range body.Notes {
			if _, err := tx.ExecContext(r.Context(),
				"INSERT INTO notes (id, title, content, updated_at) VALUES (?, ?, ?, ?)",
				note.ID, note.Title, note.Content, note.UpdatedAt); err != nil {
				slog.Error("备份导入: 恢复笔记失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}

		for _, mt := range body.MonitorTargets {
			if _, err := tx.ExecContext(r.Context(),
				"INSERT INTO monitor_targets (id, name, url, icon, mac, timeout, created_at, ssh_user, ssh_pass, check_type) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				mt.ID, mt.Name, mt.URL, mt.Icon, mt.MAC, mt.Timeout, mt.CreatedAt, mt.SSHUser, secret.Encrypt(mt.SSHPass), mt.CheckType); err != nil {
				slog.Error("备份导入: 恢复监控目标失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "恢复失败")
				return
			}
		}

		if err := tx.Commit(); err != nil {
			slog.Error("备份导入: 提交事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "恢复失败")
			return
		}

		if value, ok := body.Settings["monitor_notify"]; ok {
			h.reloadNotifier(*value)
		}

		// 跨机恢复检查：备份中的加密凭据必须能用本机 NAV_SECRET_KEY 解密。
		// 无论目标机"未配密钥"还是"配了不同密钥"，解不开都会导致导入
		// 显示成功而 SSH 密码随后静默不可用——必须提前告知。
		decryptBroken := false
		if dc := body.Settings["device_config"]; dc != nil && strings.Contains(*dc, "enc:v1:") {
			var devCfg remote.Config
			if json.Unmarshal([]byte(*dc), &devCfg) == nil {
				for _, d := range devCfg.Devices {
					if secret.IsEncrypted(d.Password) {
						if _, err := secret.Decrypt(d.Password); err != nil {
							decryptBroken = true
							break
						}
					}
				}
			}
		}
		if !decryptBroken {
			for _, mt := range body.MonitorTargets {
				if secret.IsEncrypted(mt.SSHPass) {
					if _, err := secret.Decrypt(mt.SSHPass); err != nil {
						decryptBroken = true
						break
					}
				}
			}
		}
		warning := ""
		if decryptBroken {
			warning = "备份中的加密凭据无法用本机 NAV_SECRET_KEY 解密（可能来自其他机器），相关 SSH 密码将不可用"
			slog.Warn("备份导入: 加密凭据无法用本机密钥解密")
		}

		// Docker 元数据不走 DB 事务：放到 Commit 成功之后写盘，
		// 避免 DB 回滚而元数据已被覆盖；错误至少要暴露给用户
		if body.DockerMetadata != nil {
			for name, meta := range body.DockerMetadata {
				meta.Name = name
				if err := h.DockerMeta.Set(name, meta); err != nil {
					slog.Error("备份导入: 恢复 Docker 元数据失败", "error", err)
					model.RespondJSON(w, http.StatusOK, map[string]any{"success": true, "warning": "Docker 元数据恢复失败"})
					return
				}
			}
		}

		resp := map[string]any{"success": true}
		if warning != "" {
			resp["warning"] = warning
		}
		model.RespondJSON(w, http.StatusOK, resp)
	}
}

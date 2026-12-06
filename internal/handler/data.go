package handler

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/YingXiaoMo/nav/internal/db/queries"
	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/remote"
)

// ===== 导出类型（精确匹配 TypeScript 导出格式）=====

type categoryExport struct {
	ID        string           `json:"id"`
	Title     string           `json:"title"`
	Icon      string           `json:"icon,omitempty"`
	Order     int              `json:"order"`
	UpdatedAt int64            `json:"updatedAt"`
	Links     []model.LinkItem `json:"links"`
}

// todos/notes 用 omitzero：匿名时置 nil 省略键，登录后即使为空也输出 []。
type dataExport struct {
	Settings    model.SiteSettings `json:"settings"`
	Categories  []categoryExport   `json:"categories"`
	Todos       []model.Todo       `json:"todos,omitzero"`
	Notes       []model.Note       `json:"notes,omitzero"`
	PinnedLinks []model.LinkItem   `json:"pinnedLinks,omitempty"`
}

// ===== 导入类型（匹配 TypeScript 导入格式）=====

type categoryImport struct {
	ID        string           `json:"id"`
	Title     string           `json:"title"`
	Icon      string           `json:"icon,omitempty"`
	Order     int              `json:"order,omitempty"`
	UpdatedAt int64            `json:"updatedAt,omitempty"`
	Links     []model.LinkItem `json:"links"`
}

type dataImport struct {
	Settings           json.RawMessage  `json:"settings"`
	Categories         []categoryImport `json:"categories"`
	Todos              []model.Todo     `json:"todos,omitempty"`
	Notes              []model.Note     `json:"notes,omitempty"`
	PinnedLinks        json.RawMessage  `json:"pinnedLinks"`
	DeletedCategoryIDs []string         `json:"deletedCategoryIds,omitempty"`
	DeletedTodoIDs     []string         `json:"deletedTodoIds,omitempty"`
	DeletedNoteIDs     []string         `json:"deletedNoteIds,omitempty"`
}

// ===== 辅助函数 =====

func bookmarkToLinkItem(b model.Bookmark) model.LinkItem {
	li := model.LinkItem{
		ID: b.ID, Title: b.Title, URL: b.URL, Icon: b.Icon,
		Description: b.Description, UpdatedAt: b.CreatedAt, Order: b.Order,
	}
	if b.IsFolder == 1 {
		li.Type = "folder"
		li.Children = []model.LinkItem{}
	}
	if b.URL == "" && li.Type == "" {
		li.URL = ""
	}
	return li
}

// bookmarksToTree 将扁平书签列表按 parent_id 重建成树形结构
// 根节点（parent_id=""）之间保持原始 order 排序
func bookmarksToTree(bms []model.Bookmark) []model.LinkItem {
	byParent := map[string][]model.Bookmark{}
	var roots []model.Bookmark

	for _, bm := range bms {
		if bm.ParentID == "" {
			roots = append(roots, bm)
		} else {
			byParent[bm.ParentID] = append(byParent[bm.ParentID], bm)
		}
	}

	var build func(bm model.Bookmark) model.LinkItem
	build = func(bm model.Bookmark) model.LinkItem {
		li := bookmarkToLinkItem(bm)
		if children, ok := byParent[bm.ID]; ok {
			li.Type = "folder"
			li.Children = make([]model.LinkItem, 0, len(children))
			for _, child := range children {
				li.Children = append(li.Children, build(child))
			}
		}
		return li
	}

	items := make([]model.LinkItem, 0, len(roots))
	for _, root := range roots {
		items = append(items, build(root))
	}
	return items
}

// appendLinkIDs 收集各层书签 id，供保存前统一删除。
func appendLinkIDs(ids []string, links []model.LinkItem) []string {
	for _, link := range links {
		if link.ID != "" {
			ids = append(ids, link.ID)
		}
		ids = appendLinkIDs(ids, link.Children)
	}
	return ids
}

// saveLinksTree 递归保存书签/文件夹树（直接使用 *sql.Tx 执行）。
// seen 跨整个 payload 记录已用 id：重复 id 换新 id 保存，两处都保留，不因主键冲突整体回滚。
func saveLinksTree(ctx context.Context, tx *sql.Tx, categoryID, parentID string, links []model.LinkItem, now int64, seen map[string]bool) error {
	for i, link := range links {
		linkID := link.ID
		if linkID == "" || seen[linkID] {
			linkID = model.NewID()
		}
		seen[linkID] = true
		createdAt := link.UpdatedAt
		if createdAt == 0 {
			createdAt = now
		}
		order := link.Order
		if order == 0 {
			order = i
		}

		isFolder := 0
		var effectiveParent any
		if parentID != "" {
			effectiveParent = parentID
		}
		if link.Type == "folder" {
			isFolder = 1
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO bookmarks (id, category_id, parent_id, title, url, icon, description, "order", created_at, is_folder) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			linkID, categoryID, effectiveParent, link.Title, link.URL, link.Icon, link.Description, order, createdAt, isFolder); err != nil {
			return err
		}

		if len(link.Children) > 0 {
			if err := saveLinksTree(ctx, tx, categoryID, linkID, link.Children, now, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

func settingsMapToSiteSettings(m map[string]string) model.SiteSettings {
	return model.SiteSettings{
		Title:         strVal(m, "title", "Clean Nav"),
		Wallpaper:     strVal(m, "wallpaper", ""),
		WallpaperType: strVal(m, "wallpaperType", "local"),
		WallpaperList: strsVal(m, "wallpaperList"),
		BlurLevel:     strVal(m, "blurLevel", "medium"),
		ShowFeatures:  boolPtrVal(m, "showFeatures"),
		ShowMonitor:   boolPtrVal(m, "showMonitor"),
		HomeLayout:    strVal(m, "homeLayout", ""),
		Theme:         strVal(m, "theme", ""),
	}
}

func strVal(m map[string]string, key, def string) string {
	v, ok := m[key]
	if !ok || v == "" {
		return def
	}
	if len(v) >= 2 && v[0] == '"' {
		var s string
		if json.Unmarshal([]byte(v), &s) == nil {
			return s
		}
	}
	return v
}

func strsVal(m map[string]string, key string) []string {
	v, ok := m[key]
	if !ok || v == "" {
		return []string{}
	}
	var r []string
	if json.Unmarshal([]byte(v), &r) == nil {
		return r
	}
	return []string{}
}

func boolPtrVal(m map[string]string, key string) *bool {
	v, ok := m[key]
	if !ok || v == "" {
		return nil
	}
	var r bool
	if json.Unmarshal([]byte(v), &r) == nil {
		return &r
	}
	return nil
}

func extractPinnedLinks(m map[string]string) []model.LinkItem {
	val, ok := m["pinnedLinks"]
	if !ok || val == "" {
		return nil
	}
	var links []model.LinkItem
	if json.Unmarshal([]byte(val), &links) == nil {
		return links
	}
	return nil
}

// readDataSnapshot hashes the exact JSON representation, with IDs breaking ordering ties.
func readDataSnapshot(ctx context.Context, tx *sql.Tx, includePrivate bool) ([]byte, string, error) {
	settings, err := queries.GetAllSettings(ctx, tx)
	if err != nil {
		return nil, "", fmt.Errorf("获取设置失败: %w", err)
	}
	cats, err := queries.GetAllCategories(ctx, tx)
	if err != nil {
		return nil, "", fmt.Errorf("获取分类列表失败: %w", err)
	}
	slices.SortFunc(cats, func(a, b model.Category) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.ID, b.ID))
	})
	data := dataExport{
		Settings:    settingsMapToSiteSettings(settings),
		Categories:  make([]categoryExport, 0, len(cats)),
		PinnedLinks: extractPinnedLinks(settings),
	}
	for _, cat := range cats {
		bms, err := queries.GetBookmarksByCategory(ctx, tx, cat.ID)
		if err != nil {
			return nil, "", fmt.Errorf("获取分类 %q 的书签失败: %w", cat.ID, err)
		}
		slices.SortFunc(bms, func(a, b model.Bookmark) int {
			return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.ID, b.ID))
		})
		data.Categories = append(data.Categories, categoryExport{
			ID: cat.ID, Title: cat.Title, Icon: cat.Icon,
			Order: cat.Order, UpdatedAt: cat.CreatedAt, Links: bookmarksToTree(bms),
		})
	}
	if includePrivate {
		data.Todos, err = queries.GetAllTodos(ctx, tx)
		if err != nil {
			return nil, "", fmt.Errorf("获取待办列表失败: %w", err)
		}
		slices.SortFunc(data.Todos, func(a, b model.Todo) int {
			return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
		})
		data.Notes, err = queries.GetAllNotes(ctx, tx)
		if err != nil {
			return nil, "", fmt.Errorf("获取笔记列表失败: %w", err)
		}
		slices.SortFunc(data.Notes, func(a, b model.Note) int {
			return cmp.Or(cmp.Compare(b.UpdatedAt, a.UpdatedAt), cmp.Compare(a.ID, b.ID))
		})
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, "", err
	}
	payload = append(payload, '\n')
	return payload, fmt.Sprintf(`"%x"`, sha256.Sum256(payload)), nil
}

// ===== 处理器 =====

// GetData 处理 GET /api/v1/data — 导出完整数据并重建文件夹树。
func (h *Handler) GetData() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// 会话校验可能读取同一数据库，必须在事务之外完成。
		ctx := r.Context()
		_, hasSession := checkSession(r, h.Secrets)
		tx, err := h.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			slog.Error("开启读取事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		defer tx.Rollback()

		payload, etag, err := readDataSnapshot(ctx, tx, hasSession)
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			slog.Error("读取导航快照失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		_, _ = w.Write(payload)
	}
}

// PutData 处理 PUT /api/v1/data — 增量保存，只 upsert 导入体提供的数据。
func (h *Handler) PutData() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ifMatch := r.Header.Values("If-Match")
		if len(ifMatch) == 0 {
			model.RespondError(w, http.StatusPreconditionRequired, "保存前需要获取导航数据版本")
			return
		}

		var body dataImport
		if !model.DecodeJSON(r, &body) {
			model.RespondError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}

		ctx := r.Context()
		tx, err := h.DB.BeginTx(ctx, nil)
		if err != nil {
			slog.Error("开启事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		defer tx.Rollback()

		// 写入路由必须登录，只有完整快照的单个强 ETag 可以保存。
		_, currentETag, err := readDataSnapshot(ctx, tx, true)
		if err != nil {
			slog.Error("读取导航快照失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		if len(ifMatch) != 1 || ifMatch[0] != currentETag {
			model.RespondError(w, http.StatusPreconditionFailed, "导航数据已变更，请刷新后重试")
			return
		}

		now := model.Now()

		// 显式删除与增量 upsert 共用事务；未列出的记录继续保留。
		for _, deletion := range []struct {
			table string
			ids   []string
		}{
			{"categories", body.DeletedCategoryIDs},
			{"todos", body.DeletedTodoIDs},
			{"notes", body.DeletedNoteIDs},
		} {
			for _, id := range deletion.ids {
				if _, err := tx.ExecContext(r.Context(), "DELETE FROM "+deletion.table+" WHERE id = ?", id); err != nil {
					slog.Error("删除数据失败", "error", err, "table", deletion.table)
					model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
					return
				}
			}
		}

		// 分类 + 书签（增量）：空数组与缺省一样不删除任何分类，删除只走 deletedCategoryIds。
		// links 为 nil 时只 upsert 分类行；非 nil（含 []）时整体替换该分类的书签。
		// 必须非 nil：nil 会编码成 null，json_each 产出 NULL 行，下面的 NOT 判断随之变成 NULL。
		replacedCats, linkIDs := []string{}, []string{}
		for _, cat := range body.Categories {
			if cat.Links != nil {
				replacedCats = append(replacedCats, cat.ID)
				linkIDs = appendLinkIDs(linkIDs, cat.Links)
			}
		}
		// 插入前删除待重建集合：被替换分类的书签，加上 payload 各层出现的 id（可能还在 payload
		// 之外的分类里，如其它客户端刚移走的书签）。集合外的子项先挂到根上，
		// 免得 parent_id 级联删掉其它分类里、payload 未提及的书签。
		catsJSON, _ := json.Marshal(replacedCats)
		idsJSON, _ := json.Marshal(linkIDs)
		const inRebuild = `(category_id IN (SELECT value FROM json_each(?1)) OR id IN (SELECT value FROM json_each(?2)))`
		for _, query := range []string{
			`UPDATE bookmarks SET parent_id = NULL WHERE NOT ` + inRebuild + ` AND parent_id IN (SELECT id FROM bookmarks WHERE ` + inRebuild + `)`,
			`DELETE FROM bookmarks WHERE ` + inRebuild,
		} {
			if _, err := tx.ExecContext(r.Context(), query, string(catsJSON), string(idsJSON)); err != nil {
				slog.Error("清理待重建书签失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
		}
		seen := map[string]bool{}
		for _, cat := range body.Categories {
			catID := cat.ID
			if catID == "" {
				catID = model.NewID()
			}
			createdAt := cat.UpdatedAt
			if createdAt == 0 {
				createdAt = now
			}

			// created_at 即导出的 updatedAt，不随之更新的话前端每次拉取都判定本地较新。
			if _, err := tx.ExecContext(r.Context(),
				`INSERT INTO categories (id, title, icon, "order", created_at) VALUES (?, ?, ?, ?, ?)
				 ON CONFLICT(id) DO UPDATE SET title = ?, icon = ?, "order" = ?, created_at = ?`,
				catID, cat.Title, cat.Icon, cat.Order, createdAt,
				cat.Title, cat.Icon, cat.Order, createdAt); err != nil {
				slog.Error("插入分类失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}

			if err := saveLinksTree(r.Context(), tx, catID, "", cat.Links, now, seen); err != nil {
				slog.Error("保存书签树失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
		}

		// 待办/笔记（增量）：只 upsert body 提供的条目，空数组不清表，删除只走 deleted*Ids
		for _, todo := range body.Todos {
			todoID := todo.ID
			if todoID == "" {
				todoID = model.NewID()
			}
			createdAt := todo.CreatedAt
			if createdAt == 0 {
				createdAt = now
			}
			completed := 0
			if todo.Completed {
				completed = 1
			}

			if _, err := tx.ExecContext(r.Context(),
				`INSERT INTO todos (id, text, completed, created_at) VALUES (?, ?, ?, ?)
				 ON CONFLICT(id) DO UPDATE SET text = ?, completed = ?`,
				todoID, todo.Text, completed, createdAt, todo.Text, completed); err != nil {
				slog.Error("插入待办失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
		}

		for _, note := range body.Notes {
			noteID := note.ID
			if noteID == "" {
				noteID = model.NewID()
			}
			updatedAt := note.UpdatedAt
			if updatedAt == 0 {
				updatedAt = now
			}

			if _, err := tx.ExecContext(r.Context(),
				`INSERT INTO notes (id, title, content, updated_at) VALUES (?, ?, ?, ?)
				 ON CONFLICT(id) DO UPDATE SET title = ?, content = ?, updated_at = ?`,
				noteID, note.Title, note.Content, updatedAt, note.Title, note.Content, updatedAt); err != nil {
				slog.Error("插入笔记失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
		}

		// 设置（增量）：只 upsert 导入体提供的键，不删除已有设置
		if len(body.Settings) > 0 {
			var settingsMap map[string]any
			if err := json.Unmarshal(body.Settings, &settingsMap); err == nil {
				for key, value := range settingsMap {
					if value == nil {
						continue
					}
					// 与 UpdateSettings 相同的保护：云同步/导入链路不得覆盖会话密钥，
					// 设备配置的 SSH 密码必须经静态加密落库
					if protectedSettings[key] {
						slog.Warn("跳过受保护设置键（数据导入）", "key", key)
						continue
					}
					var valStr string
					switch v := value.(type) {
					case string:
						valStr = v
					default:
						valBytes, _ := json.Marshal(v)
						valStr = string(valBytes)
					}
					if key == "device_config" {
						valStr = remote.EncryptDeviceConfigJSON(valStr)
					}

					if _, err := tx.ExecContext(r.Context(),
						"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = ?",
						key, valStr, valStr); err != nil {
						slog.Error("插入设置失败", "error", err, "key", key)
						model.RespondError(w, http.StatusInternalServerError, "写入设置失败")
						return
					}
				}
			}
		}

		if len(body.PinnedLinks) > 0 && string(body.PinnedLinks) != "null" {
			var pinnedLinks []model.LinkItem
			if err := json.Unmarshal(body.PinnedLinks, &pinnedLinks); err != nil {
				model.RespondError(w, http.StatusBadRequest, "固定链接格式错误")
				return
			}
			valBytes, err := json.Marshal(pinnedLinks)
			if err != nil {
				model.RespondError(w, http.StatusBadRequest, "固定链接格式错误")
				return
			}
			if _, err := tx.ExecContext(r.Context(),
				"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = ?",
				"pinnedLinks", string(valBytes), string(valBytes)); err != nil {
				slog.Error("插入 pinnedLinks 失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "写入固定链接失败")
				return
			}
		}

		_, newETag, err := readDataSnapshot(ctx, tx, true)
		if err != nil {
			slog.Error("读取保存后的导航快照失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		if err := tx.Commit(); err != nil {
			slog.Error("提交事务失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}

		w.Header().Set("ETag", newETag)
		model.RespondJSON(w, http.StatusOK, map[string]any{"success": true})
	}
}

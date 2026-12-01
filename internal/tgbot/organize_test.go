package tgbot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/YingXiaoMo/nav/internal/db"
)

// /organize 必须走共享的书签更新约束：含子项的文件夹不拆散，嵌套书签移到新分类根部。
func TestHandleOrganizeKeepsFolderTreesVisible(t *testing.T) {
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('source','Source','',0,1)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('folder','source',NULL,'Folder','https://folder.test','',0,1,1)`,
		`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('leaf','source','folder','Leaf','https://leaf.test','',0,1,0)`,
	} {
		if _, err := database.Exec(query); err != nil {
			t.Fatal(err)
		}
	}

	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		// 按 URL 从提示词里找序号，不依赖 SELECT 的行序；套上代码块围栏，模拟模型的常见输出
		var items []string
		for _, line := range strings.Split(req.Messages[len(req.Messages)-1].Content, "\n") {
			if num, rest, ok := strings.Cut(line, ". "); ok && (strings.HasSuffix(rest, "https://folder.test") || strings.HasSuffix(rest, "https://leaf.test")) {
				items = append(items, num)
			}
		}
		content := "```json\n[{\"category\":\"Tools\",\"items\":[" + strings.Join(items, ",") + "]}]\n```"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": content}}},
		})
	}))
	defer llm.Close()

	h := &CmdHandler{DB: database, LLM: LLMConfig{APIKey: "test", BaseURL: llm.URL}}
	if got := h.handleOrganize(); !strings.Contains(got, "Tools (1个)") {
		t.Fatalf("organize result = %q, want one moved bookmark", got)
	}

	var toolsID string
	if err := database.QueryRow(`SELECT id FROM categories WHERE title='Tools'`).Scan(&toolsID); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][2]string{
		"folder": {"source", ""},
		"leaf":   {toolsID, ""},
	} {
		var category, parent string
		if err := database.QueryRow(`SELECT category_id,COALESCE(parent_id,'') FROM bookmarks WHERE id=?`, id).Scan(&category, &parent); err != nil {
			t.Fatal(err)
		}
		if category != want[0] || parent != want[1] {
			t.Errorf("%s category/parent = %s/%s, want %s/%s", id, category, parent, want[0], want[1])
		}
	}
}

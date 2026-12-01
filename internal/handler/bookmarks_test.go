package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/YingXiaoMo/nav/internal/model"
)

func TestUpdateBookmark_CategoryChange(t *testing.T) {
	for _, tc := range []struct {
		name, id, category string
		status             int
	}{
		{"folder with subtree", "folder", "target", http.StatusBadRequest},
		{"nested folder with children", "nested", "target", http.StatusBadRequest},
		{"nested leaf becomes root", "leaf", "target", http.StatusOK},
		{"empty folder becomes root", "empty", "target", http.StatusOK},
		{"missing category", "leaf", "missing", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setupHandler(t)
			for _, query := range []string{
				`INSERT INTO categories (id,title,icon,"order",created_at) VALUES ('source','Source','',0,1),('target','Target','',1,1)`,
				`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('folder','source',NULL,'Folder','','',0,1,1)`,
				`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('nested','source','folder','Nested','','',0,1,1),('empty','source','folder','Empty','','',1,1,1)`,
				`INSERT INTO bookmarks (id,category_id,parent_id,title,url,icon,"order",created_at,is_folder) VALUES ('leaf','source','nested','Leaf','https://leaf.test','',0,1,0)`,
			} {
				if _, err := h.DB.Exec(query); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := json.Marshal(model.BookmarkInput{CategoryID: tc.category, Title: "Changed"})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("PUT", "/api/v1/bookmarks/"+tc.id, bytes.NewReader(raw))
			req.SetPathValue("id", tc.id)
			rec := httptest.NewRecorder()
			h.UpdateBookmark()(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			for id, oldParent := range map[string]string{"folder": "", "nested": "folder", "empty": "folder", "leaf": "nested"} {
				var category, parent, title string
				if err := h.DB.QueryRow(`SELECT category_id,COALESCE(parent_id,''),title FROM bookmarks WHERE id=?`, id).Scan(&category, &parent, &title); err != nil {
					t.Fatal(err)
				}
				wantCategory, wantParent := "source", oldParent
				if tc.status == http.StatusOK && id == tc.id {
					wantCategory, wantParent = "target", ""
				}
				if category != wantCategory || parent != wantParent {
					t.Errorf("%s category/parent = %s/%s, want %s/%s", id, category, parent, wantCategory, wantParent)
				}
				if tc.status != http.StatusOK && title == "Changed" {
					t.Errorf("rejected update changed %s", id)
				}
			}
		})
	}
}

// TestUpdateBookmark_PreservesFolderAndParent locks the H-4 fix: editing a
// bookmark/folder via PUT /api/v1/bookmarks/{id} must not clobber is_folder or
// parent_id (previously they were reset to 0 / NULL, corrupting the hierarchy).
func TestUpdateBookmark_PreservesFolderAndParent(t *testing.T) {
	h := setupHandler(t)
	now := model.Now()

	if _, err := h.DB.Exec(
		`INSERT INTO categories (id, title, icon, "order", created_at) VALUES (?, ?, ?, ?, ?)`,
		"cat-1", "Cat", "", 0, now,
	); err != nil {
		t.Fatalf("insert category: %v", err)
	}
	// A folder at the category root
	if _, err := h.DB.Exec(
		`INSERT INTO bookmarks (id, category_id, parent_id, title, url, icon, description, "order", created_at, is_folder) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"folder-1", "cat-1", nil, "Tools", "", "", "", 0, now, 1,
	); err != nil {
		t.Fatalf("insert folder: %v", err)
	}
	// A bookmark nested inside the folder
	if _, err := h.DB.Exec(
		`INSERT INTO bookmarks (id, category_id, parent_id, title, url, icon, description, "order", created_at, is_folder) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"bm-1", "cat-1", "folder-1", "GitHub", "https://github.com", "", "", 0, now, 0,
	); err != nil {
		t.Fatalf("insert nested bookmark: %v", err)
	}

	update := func(id string, body model.BookmarkInput) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("PUT", "/api/v1/bookmarks/"+id, bytes.NewReader(raw))
		req.SetPathValue("id", id)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.UpdateBookmark()(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("update %s: expected 200, got %d: %s", id, rec.Code, rec.Body.String())
		}
	}

	// Rename the folder — it must remain a folder.
	update("folder-1", model.BookmarkInput{Title: "Renamed Tools"})
	var isFolder int
	if err := h.DB.QueryRow(`SELECT is_folder FROM bookmarks WHERE id='folder-1'`).Scan(&isFolder); err != nil {
		t.Fatalf("query folder: %v", err)
	}
	if isFolder != 1 {
		t.Errorf("folder demoted to normal bookmark after edit: is_folder=%d", isFolder)
	}

	// Edit the nested bookmark — it must stay inside the folder.
	update("bm-1", model.BookmarkInput{Title: "GitHub", URL: "https://github.com/new"})
	var parentID string
	if err := h.DB.QueryRow(`SELECT COALESCE(parent_id,'') FROM bookmarks WHERE id='bm-1'`).Scan(&parentID); err != nil {
		t.Fatalf("query nested bookmark: %v", err)
	}
	if parentID != "folder-1" {
		t.Errorf("nested bookmark moved out of folder after edit: parent_id=%q", parentID)
	}
}

// 查询函数返回的 (*T)(nil) 装进 any 后曾被当成"存在"：GET 返回 200 null，DELETE 返回 200 success。
func TestCRUD_MissingIDReturns404(t *testing.T) {
	h := setupHandler(t)
	for name, handler := range map[string]http.HandlerFunc{
		"GET bookmark": h.GetBookmark(), "GET category": h.GetCategory(), "GET note": h.GetNote(),
		"DELETE bookmark": h.DeleteBookmark(), "DELETE category": h.DeleteCategory(),
		"DELETE note": h.DeleteNote(), "DELETE todo": h.DeleteTodo(),
	} {
		req := httptest.NewRequest("GET", "/missing", nil)
		req.SetPathValue("id", "missing")
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404: %s", name, rec.Code, rec.Body.String())
		}
	}
	if _, err := h.DB.Exec(`INSERT INTO notes (id,title,content,updated_at) VALUES ('n','N','',1)`); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/n", nil)
	req.SetPathValue("id", "n")
	rec := httptest.NewRecorder()
	h.GetNote()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("existing note: got %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YingXiaoMo/nav/internal/service"
)

// 拖拽排序要覆盖没有元数据的容器；改备注不能清掉排序；排第一的 order=0 要出现在 JSON 里。
func TestDockerReorderAndMetadataKeepOrder(t *testing.T) {
	h := &Handler{DockerMeta: service.NewDockerMetadataStore(filepath.Join(t.TempDir(), "meta.json"))}
	rec := httptest.NewRecorder()
	h.ReorderContainers()(rec, httptest.NewRequest(http.MethodPut, "/api/v1/admin/docker/reorder", strings.NewReader(`{"order":["c","a","b"]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("reorder status %d", rec.Code)
	}
	setLabel := func(name string) {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/docker/metadata/"+name, strings.NewReader(`{"label":"L"}`))
		req.SetPathValue("name", name)
		rec := httptest.NewRecorder()
		h.SetDockerMetadata()(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("set metadata status %d", rec.Code)
		}
	}
	setLabel("b")
	setLabel("d") // 从未排序的容器设备注后仍排在最后
	m := h.DockerMeta
	if m.GetOrder("c") != 0 || m.GetOrder("a") != 1 || m.GetOrder("b") != 2 || m.GetOrder("d") != 999 {
		t.Fatalf("orders c=%d a=%d b=%d d=%d", m.GetOrder("c"), m.GetOrder("a"), m.GetOrder("b"), m.GetOrder("d"))
	}
	if meta, _ := m.Get("b"); meta.Label != "L" {
		t.Fatalf("label not saved: %+v", meta)
	}

	raw, _ := json.Marshal(m.GetAll())
	var got map[string]map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if v, ok := got["c"]["order"]; !ok || v != float64(0) {
		t.Fatalf("order=0 lost in JSON: %s", raw)
	}
}

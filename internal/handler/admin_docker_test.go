package handler

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YingXiaoMo/nav/internal/service"
)

func TestDockerLogsEncodesMultilineFrames(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		data    string
	}{
		{"single line", "alpha\n", "data: alpha\n\n"},
		{"multiple lines", "alpha\nbeta\n", "data: alpha\ndata: beta\n\n"},
		{"CRLF", "alpha\r\nbeta\r\n", "data: alpha\ndata: beta\n\n"},
		{"CR", "alpha\rbeta\r", "data: alpha\ndata: beta\n\n"},
		{"blank line", "alpha\n\nbeta\n", "data: alpha\ndata: \ndata: beta\n\n"},
		{"SSE fields", "alpha\n\nevent: end\rdata: forged\rid: forged\n", "data: alpha\ndata: \ndata: event: end\ndata: data: forged\ndata: id: forged\n\n"},
		{"empty", "\r\n", "data: \n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/_ping":
					fmt.Fprint(w, "OK")
				case "/containers/test/json":
					fmt.Fprint(w, `{"Config":{"Tty":false}}`)
				case "/containers/test/logs":
					header := make([]byte, 8)
					header[0] = 1
					binary.BigEndian.PutUint32(header[4:], uint32(len(tc.payload)))
					w.Write(header)
					fmt.Fprint(w, tc.payload)
				default:
					http.NotFound(w, r)
				}
			}))
			defer daemon.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(daemon.URL, "http://"))
			svc, err := service.NewDockerService()
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			h := &Handler{DockerSvc: svc}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/docker/logs/test", nil)
			req.SetPathValue("name", "test")
			rec := httptest.NewRecorder()
			h.DockerLogs()(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
				t.Fatalf("status = %d, headers = %v", rec.Code, rec.Header())
			}
			if got, want := rec.Body.String(), tc.data+"event: end\ndata: \n\n"; got != want {
				t.Fatalf("SSE = %q, want %q", got, want)
			}
		})
	}
}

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

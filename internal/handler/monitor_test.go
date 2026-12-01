package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/secret"
	"github.com/YingXiaoMo/nav/internal/service"
)

func putCheck(h *Handler, id, body string) int {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/monitor/checks/"+id, strings.NewReader(body))
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	h.UpdateCheck()(rec, req)
	return rec.Code
}

// 编辑弹窗不发 timeout/checkType、密码留空：保存后这些字段须保留旧值，漏设密钥时也不能抹掉密文。
func TestUpdateCheckKeepsOmittedFields(t *testing.T) {
	t.Setenv(secret.EnvKey, "monitor-key")
	h := setupHandler(t)
	h.HealthChecker = service.NewHealthChecker(h.DB)
	defer h.HealthChecker.Stop()
	id, cipher := model.NewID(), secret.Encrypt("pw")
	if _, err := h.DB.Exec("INSERT INTO monitor_targets (id, name, url, timeout, created_at, ssh_user, ssh_pass, check_type) VALUES (?, 'router', 'http://127.0.0.1:1', 3000, ?, 'root', ?, 'ping')", id, model.Now(), cipher); err != nil {
		t.Fatal(err)
	}
	stored := func() (checkType string, timeout int, pass string) {
		if err := h.DB.QueryRow("SELECT check_type, timeout, ssh_pass FROM monitor_targets WHERE id=?", id).Scan(&checkType, &timeout, &pass); err != nil {
			t.Fatal(err)
		}
		return
	}

	t.Setenv(secret.EnvKey, "") // 重新部署漏设密钥：列表里密码解密失败显示为空，前端不回传
	if code := putCheck(h, id, `{"name":"router2","url":"http://127.0.0.1:1","sshUser":"root"}`); code != http.StatusOK {
		t.Fatalf("update status %d", code)
	}
	if ct, to, pass := stored(); ct != "ping" || to != 3000 || pass != cipher {
		t.Fatalf("omitted fields overwritten: check_type=%q timeout=%d pass changed=%v", ct, to, pass != cipher)
	}

	t.Setenv(secret.EnvKey, "monitor-key")
	if code := putCheck(h, id, `{"name":"router2","url":"http://127.0.0.1:1","timeout":1500,"checkType":"","sshPass":"new"}`); code != http.StatusOK {
		t.Fatalf("update status %d", code)
	}
	if ct, to, _ := stored(); ct != "" || to != 1500 || h.HealthChecker.GetTargets()[0].SSHPass != "new" {
		t.Fatalf("explicit fields not applied: check_type=%q timeout=%d", ct, to)
	}
}

// 保存 monitor_notify 后告警发送器立即按新配置生效（单键启用、批量停用两个入口）。
func TestSaveNotifyConfigReloadsNotifier(t *testing.T) {
	var posts atomic.Int32
	apprise := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { posts.Add(1) }))
	defer apprise.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer down.Close()

	h := setupHandler(t)
	h.HealthChecker = service.NewHealthChecker(h.DB)
	defer h.HealthChecker.Stop()
	ids := []string{model.NewID(), model.NewID()}
	for _, id := range ids {
		if _, err := h.DB.Exec("INSERT INTO monitor_targets (id, name, url, timeout, created_at) VALUES (?, 'down', ?, 2000, ?)", id, down.URL, model.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cfg := func(enabled bool) string {
		raw, _ := json.Marshal(map[string]any{"enabled": enabled, "apprise_url": apprise.URL})
		return string(raw)
	}

	body, _ := json.Marshal(map[string]string{"value": cfg(true)})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/monitor_notify", strings.NewReader(string(body)))
	req.SetPathValue("key", "monitor_notify")
	rec := httptest.NewRecorder()
	h.UpdateSetting()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateSetting status %d", rec.Code)
	}
	h.HealthChecker.CheckNow(ids[0])
	if n := posts.Load(); n != 1 {
		t.Fatalf("enabled notifier sent %d alerts, want 1", n)
	}

	body, _ = json.Marshal(map[string]string{"monitor_notify": cfg(false)})
	rec = httptest.NewRecorder()
	h.UpdateSettings()(rec, httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateSettings status %d", rec.Code)
	}
	h.HealthChecker.CheckNow(ids[1]) // 未告警过的目标：旧发送器若还在会立即告警
	if n := posts.Load(); n != 1 {
		t.Fatalf("disabled notifier still sent: %d alerts", n)
	}
}

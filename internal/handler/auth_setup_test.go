package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/YingXiaoMo/nav/internal/db/queries"
	"github.com/YingXiaoMo/nav/internal/session"
)

// authPost 以 JSON 请求体调用认证处理器（RemoteAddr 为 httptest 默认值）
func authPost(fn http.HandlerFunc, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	fn(rec, req)
	return rec
}

// 回归锁定：初始化只在进程启动后 setupWindow 内开放，过期后 403 且不建用户
// （历史问题：部署后任何能访问端口的人都可抢先注册管理员）。
func TestSetup_RejectsAfterWindow(t *testing.T) {
	h := setupHandler(t)
	old := setupDeadline
	setupDeadline = time.Now().Add(-time.Second)
	t.Cleanup(func() { setupDeadline = old })

	rec := authPost(h.Setup(), map[string]string{"username": "admin", "password": "secret123"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "初始化窗口已过期") {
		t.Fatalf("窗口过期后应 403 并提示重启, got %d: %s", rec.Code, rec.Body.String())
	}
	if n, err := queries.GetUserCount(t.Context(), h.DB); err != nil || n != 0 {
		t.Fatalf("窗口过期后不得创建用户: count=%d err=%v", n, err)
	}
}

// 回归锁定：用户名/密码长度上限。密码超过 72 字节时 bcrypt 报错，历史上返回 500。
func TestSetup_CredentialLengthLimits(t *testing.T) {
	cases := []struct {
		name, user, pass string
		want             int
	}{
		{"恰好上限", strings.Repeat("u", maxUsernameBytes), strings.Repeat("密", 24), http.StatusCreated}, // 72 字节
		{"用户名超长", strings.Repeat("u", maxUsernameBytes+1), "secret123", http.StatusBadRequest},
		{"密码超长", "admin", strings.Repeat("密", 25), http.StatusBadRequest}, // 75 字节
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := setupHandler(t)
			if rec := authPost(h.Setup(), map[string]string{"username": c.user, "password": c.pass}); rec.Code != c.want {
				t.Fatalf("want %d, got %d: %s", c.want, rec.Code, rec.Body.String())
			}
		})
	}
}

// 回归锁定：超长用户名在登记限流名额之前被拒绝——不进入限流表，也不消耗
// IP 名额（历史问题：近 10MB 的用户名作为限流键常驻内存约 1 小时）。
func TestLogin_RejectsOverlongUsernameBeforeRateLimit(t *testing.T) {
	resetRateLimitState(t)
	h := setupHandler(t)
	long := strings.Repeat("a", maxUsernameBytes+1)
	for i := 0; i <= maxIPAttempts; i++ {
		if rec := authPost(h.Login(), map[string]string{"username": long, "password": "x"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("超长用户名应 400, got %d", rec.Code)
		}
	}
	loginAttemptsMu.Lock()
	n := len(loginAttempts) + len(ipAttempts)
	loginAttemptsMu.Unlock()
	if n != 0 {
		t.Fatalf("超长用户名不得写入限流表, got %d 个条目", n)
	}
	// 正常长度的尝试照常走到认证（IP 未被前面的请求封锁）
	if rec := authPost(h.Login(), map[string]string{"username": "admin", "password": "x"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("正常用户名应走到认证并 401, got %d", rec.Code)
	}
}

// 回归锁定：新密码超过 72 字节返回 400（历史上 500），原密码保持可用。
func TestChangePassword_RejectsOverlongPassword(t *testing.T) {
	resetRateLimitState(t)
	h := setupHandler(t)
	rec := authPost(h.Setup(), map[string]string{"username": "admin", "password": "secret123"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	rec = authPost(h.ChangePassword(),
		map[string]string{"currentPassword": "secret123", "newPassword": strings.Repeat("密", 25)},
		rec.Result().Cookies()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超长新密码应 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := authPost(h.Login(), map[string]string{"username": "admin", "password": "secret123"}); rec.Code != http.StatusOK {
		t.Fatalf("原密码应仍可登录, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestSetup_AutoLogin 验证首次初始化管理员后自动登录：响应应带 session cookie，
// 无需前端再单独调用一次 /auth/login。
func TestSetup_AutoLogin(t *testing.T) {
	h := setupHandler(t)

	req := httptest.NewRequest("POST", "/api/v1/auth/setup",
		strings.NewReader(`{"username":"admin","password":"secret123"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.Setup()(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var found bool
	for _, c := range rec.Result().Cookies() {
		if c.Name == session.CookieName && c.Value != "" {
			found = true
		}
	}
	if !found {
		t.Error("setup 后应自动签发 session cookie，未找到")
	}
}

// TestPutData_PreservesUnsentSettings 锁定"保存增量"语义：前端整包保存时只
// upsert 提交的设置键，绝不能覆盖/清除后台单独配置、且未随包提交的键
// （bot_config / device_config / session_secret 等）。历史上曾是全量覆盖导致丢配置。
func TestPutData_PreservesUnsentSettings(t *testing.T) {
	h := setupHandler(t)

	// 预置一个仅后台会配置、前端保存体不会携带的设置
	if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`,
		"bot_config", `{"token":"keep-me"}`); err != nil {
		t.Fatalf("seed bot_config: %v", err)
	}

	// 前端保存：只带 settings.title
	req := httptest.NewRequest("PUT", "/api/v1/data",
		strings.NewReader(`{"settings":{"title":"新标题"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.PutData()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var v string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='bot_config'`).Scan(&v); err != nil {
		t.Fatalf("bot_config 查询失败（疑似被删）: %v", err)
	}
	if v != `{"token":"keep-me"}` {
		t.Errorf("bot_config 被覆盖：%q —— 保存应为增量，不动未提交的设置", v)
	}
}

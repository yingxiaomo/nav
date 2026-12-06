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

const testBootstrapSecret = "bootstrap-test-only"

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
	t.Setenv("NAV_BOOTSTRAP_SECRET", testBootstrapSecret)
	old := setupDeadline
	setupDeadline = time.Now().Add(-time.Second)
	t.Cleanup(func() { setupDeadline = old })

	rec := authPost(h.Setup(), map[string]string{"username": "admin", "password": "secret123", "bootstrapSecret": testBootstrapSecret})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "初始化窗口已过期") {
		t.Fatalf("窗口过期后应 403 并提示重启, got %d: %s", rec.Code, rec.Body.String())
	}
	if n, err := queries.GetUserCount(t.Context(), h.DB); err != nil || n != 0 {
		t.Fatalf("窗口过期后不得创建用户: count=%d err=%v", n, err)
	}
}

// 回归锁定：用户名/密码长度上限。密码超过 72 字节时 bcrypt 报错，历史上返回 500。
func TestSetup_CredentialLengthLimits(t *testing.T) {
	t.Setenv("NAV_BOOTSTRAP_SECRET", testBootstrapSecret)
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
			if rec := authPost(h.Setup(), map[string]string{"username": c.user, "password": c.pass, "bootstrapSecret": testBootstrapSecret}); rec.Code != c.want {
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
	t.Setenv("NAV_BOOTSTRAP_SECRET", testBootstrapSecret)
	h := setupHandler(t)
	rec := authPost(h.Setup(), map[string]string{"username": "admin", "password": "secret123", "bootstrapSecret": testBootstrapSecret})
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
	resetRateLimitState(t)
	t.Setenv("NAV_BOOTSTRAP_SECRET", testBootstrapSecret)
	h := setupHandler(t)
	body := map[string]string{"username": "admin", "password": "secret123", "bootstrapSecret": testBootstrapSecret}
	rec := authPost(h.Setup(), body)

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

	t.Setenv("NAV_BOOTSTRAP_SECRET", "")
	delete(body, "bootstrapSecret")
	if rec := authPost(h.Setup(), body); rec.Code != http.StatusBadRequest {
		t.Fatalf("configured instance must reject repeat setup: %d %s", rec.Code, rec.Body)
	}
	if rec := authPost(h.Login(), body); rec.Code != http.StatusOK {
		t.Fatalf("login must not require the bootstrap key: %d %s", rec.Code, rec.Body)
	}
}

func TestSetup_RequiresDeploymentSecret(t *testing.T) {
	for _, tc := range []struct {
		name, configured, supplied string
	}{
		{name: "unconfigured", supplied: testBootstrapSecret},
		{name: "blank configuration", configured: " ", supplied: " "},
		{name: "missing input", configured: testBootstrapSecret},
		{name: "incorrect input", configured: testBootstrapSecret, supplied: "incorrect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NAV_BOOTSTRAP_SECRET", tc.configured)
			h := setupHandler(t)
			body := map[string]string{"username": "admin", "password": "secret123"}
			if tc.supplied != "" {
				body["bootstrapSecret"] = tc.supplied
			}
			rec := authPost(h.Setup(), body)
			if rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 {
				t.Fatalf("setup without a valid key: %d %s", rec.Code, rec.Body)
			}
			if n, err := queries.GetUserCount(t.Context(), h.DB); err != nil || n != 0 {
				t.Fatalf("unexpected user count: %d, %v", n, err)
			}
		})
	}
}

func TestLogin_InitializesMissingLegacySigningKey(t *testing.T) {
	resetRateLimitState(t)
	t.Setenv("NAV_BOOTSTRAP_SECRET", testBootstrapSecret)
	h := setupHandler(t)
	body := map[string]string{"username": "admin", "password": "secret123", "bootstrapSecret": testBootstrapSecret}
	if rec := authPost(h.Setup(), body); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	if _, err := h.DB.Exec(`DELETE FROM settings WHERE key = 'session_secret'`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NAV_BOOTSTRAP_SECRET", "")
	delete(body, "bootstrapSecret")
	rec := authPost(h.Login(), body)
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusOK || len(cookies) != 1 {
		t.Fatalf("legacy account should still be able to log in: %d %s", rec.Code, rec.Body)
	}
	if secret := h.Secrets.Get(t.Context()); secret == "" || session.Verify(cookies[0].Value, secret) == "" {
		t.Fatal("legacy login cookie must use the stored signing key")
	}
}

func TestChangePassword_RotatesSessionsAtomically(t *testing.T) {
	resetRateLimitState(t)
	t.Setenv("NAV_BOOTSTRAP_SECRET", testBootstrapSecret)
	h := setupHandler(t)
	login := map[string]string{"username": "admin", "password": "secret123"}
	setup := authPost(h.Setup(), map[string]string{
		"username": login["username"], "password": login["password"], "bootstrapSecret": testBootstrapSecret,
	})
	if setup.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", setup.Code, setup.Body)
	}
	cookies := setup.Result().Cookies()
	oldUser, oldSecret, err := queries.GetUserByUsername(t.Context(), h.DB, login["username"])
	if err != nil || oldUser == nil || oldSecret == "" {
		t.Fatalf("initial credential snapshot: %v", err)
	}
	if _, err := h.DB.Exec(`CREATE TRIGGER fail_rotation BEFORE INSERT ON settings
		WHEN NEW.key = 'session_secret' BEGIN SELECT RAISE(ABORT, 'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	change := map[string]string{"currentPassword": login["password"], "newPassword": "new-password"}
	if rec := authPost(h.ChangePassword(), change, cookies...); rec.Code != http.StatusInternalServerError {
		t.Fatalf("rotation failure: %d %s", rec.Code, rec.Body)
	}
	if rec := authPost(h.Login(), login); rec.Code != http.StatusOK {
		t.Fatalf("old password should work after rollback: %d %s", rec.Code, rec.Body)
	}
	if got := h.Secrets.Get(t.Context()); got != oldSecret {
		t.Fatal("failed change must preserve sessions")
	}
	if _, err := h.DB.Exec(`DROP TRIGGER fail_rotation`); err != nil {
		t.Fatal(err)
	}

	results := make(chan int, 2)
	for range 2 {
		go func() { results <- authPost(h.ChangePassword(), change, cookies...).Code }()
	}
	a, b := <-results, <-results
	if (a == http.StatusOK) == (b == http.StatusOK) {
		t.Fatalf("exactly one password change should succeed: %d, %d", a, b)
	}
	newUser, newSecret, err := queries.GetUserByUsername(t.Context(), h.DB, login["username"])
	if err != nil || newUser == nil || newSecret == "" || newSecret == oldSecret || newUser.PasswordHash == oldUser.PasswordHash {
		t.Fatalf("successful change should publish a new credential pair: %v", err)
	}
	if got := h.Secrets.Get(t.Context()); got != newSecret || session.Verify(cookies[0].Value, got) != "" {
		t.Fatal("successful change must immediately invalidate old sessions")
	}
	if rec := authPost(h.Login(), login); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password should be rejected: %d %s", rec.Code, rec.Body)
	}
	login["password"] = change["newPassword"]
	rec := authPost(h.Login(), login)
	currentCookies := rec.Result().Cookies()
	if rec.Code != http.StatusOK || len(currentCookies) != 1 || session.Verify(currentCookies[0].Value, newSecret) != newUser.ID {
		t.Fatalf("new password should issue a current cookie: %d %s", rec.Code, rec.Body)
	}
}

// TestPutData_PreservesUnsentSettings 锁定"保存增量"语义：前端整包保存时只
// upsert 提交的设置键，绝不能覆盖/清除后台单独配置、且未随包提交的键
// （后台自定义配置、device_config、session_secret 等）。历史上曾是全量覆盖导致丢配置。
func TestPutData_PreservesUnsentSettings(t *testing.T) {
	h := setupHandler(t)

	// 预置一个仅后台会配置、前端保存体不会携带的设置
	if _, err := h.DB.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`,
		"custom_setting", `keep-me`); err != nil {
		t.Fatalf("seed custom setting: %v", err)
	}

	// 前端保存：只带 settings.title
	req := httptest.NewRequest("PUT", "/api/v1/data",
		strings.NewReader(`{"settings":{"title":"新标题"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", getDataETag(t, h))
	rec := httptest.NewRecorder()
	h.PutData()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var v string
	if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='custom_setting'`).Scan(&v); err != nil {
		t.Fatalf("custom setting 查询失败（疑似被删）: %v", err)
	}
if v != `keep-me` {
			t.Errorf("custom setting 被覆盖：%q —— 保存应为增量，不动未提交的设置", v)
	}
}

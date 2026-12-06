package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/YingXiaoMo/nav/internal/db/queries"
	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/session"
)

// ===== Session helpers =====

func generateSessionSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func setSessionCookie(w http.ResponseWriter, value string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     session.CookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400 * 7,
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     session.CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

func ipFromRemote(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// StartLoginAttemptsCleanup 定期清理过期/陈旧的限流记录
func StartLoginAttemptsCleanup(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				loginAttemptsMu.Lock()
				now := time.Now().UnixMilli()
				for _, m := range []map[string]*attemptCounter{loginAttempts, ipAttempts} {
					for k, e := range m {
						// 已封锁但到期，或长期未活跃的失败计数，一律清除
						expired := e.until > 0 && e.until < now
						stale := e.lastAttempt > 0 && now-e.lastAttempt > attemptEntryTTL.Milliseconds()
						if expired || stale {
							delete(m, k)
						}
					}
				}
				loginAttemptsMu.Unlock()
			case <-ctx.Done():
				return
			}
		}
	}()
}

func isSecureRequest(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-Proto") == "https" {
		return true
	}
	return r.TLS != nil
}

func checkSession(r *http.Request, secrets *session.SecretProvider) (string, bool) {
	if secrets == nil {
		return "", false
	}
	cookie, err := r.Cookie(session.CookieName)
	if err != nil {
		return "", false
	}
	sessionSecret := secrets.Get(r.Context())
	if sessionSecret == "" {
		return "", false
	}
	uid := session.Verify(cookie.Value, sessionSecret)
	return uid, uid != ""
}

// ===== Rate limiting for login =====

// 两级尝试计数器：
//   - 用户名级（IP|username）：5 次/15 分钟，防定向爆破单账号
//   - IP 级（仅 IP）：30 次/1 小时，防攻击者轮换随机用户名绕过
//     用户名级键（每个新用户名都是新键），同时限制 bcrypt 的 CPU 消耗
//
// 原子性：必须用 beginLoginAttempt 单次临界区完成"校验+登记名额"。
// 分离的 check/record 两段式存在并发窗口——大量并发请求会在全部检查
// 通过后、失败记录前同时打到 bcrypt（历史漏洞：80 并发全部穿透）。
// 尝试名额制（成功登录归还名额）让计数天然在检查时同步完成。
type attemptCounter struct {
	count       int
	until       int64
	lastAttempt int64
}

var (
	loginAttemptsMu sync.Mutex
	loginAttempts   = map[string]*attemptCounter{} // key: IP|username
	ipAttempts      = map[string]*attemptCounter{} // key: IP
)

const (
	maxAttempts     = 5
	blockDuration   = 15 * time.Minute
	maxIPAttempts   = 30
	ipBlockDuration = time.Hour
	// 未触发封锁的条目最多保留 1 小时，防 map 无界增长（历史 bug：清理
	// 只删"已封禁到期"的条目，纯失败计数条目永不删除）
	attemptEntryTTL = time.Hour
)

func blocked(m map[string]*attemptCounter, key string, now int64) bool {
	e, ok := m[key]
	return ok && e.until > now
}

func bump(m map[string]*attemptCounter, key string, max int, block time.Duration, now int64) {
	e, ok := m[key]
	if !ok {
		e = &attemptCounter{}
		m[key] = e
	}
	e.count++
	e.lastAttempt = now
	if e.count >= max {
		e.until = now + block.Milliseconds()
		e.count = 0
	}
}

// beginLoginAttempt 原子地校验限额并登记一次尝试名额。
// 返回 false 表示命中限流（应返回 429）。
func beginLoginAttempt(key, ip string) bool {
	loginAttemptsMu.Lock()
	defer loginAttemptsMu.Unlock()
	now := time.Now().UnixMilli()
	if blocked(loginAttempts, key, now) || blocked(ipAttempts, ip, now) {
		return false
	}
	bump(loginAttempts, key, maxAttempts, blockDuration, now)
	bump(ipAttempts, ip, maxIPAttempts, ipBlockDuration, now)
	return true
}

// finishLoginAttempt 尝试结束后调用。
// 成功登录：
//   - 用户名级条目完全清除——密码都对了，未到期的封锁也无意义
//     （第 5 次输对密码不应留下 15 分钟封锁）；
//   - IP 级归还一个名额。注意 ipAttempts 以 ip 为键而非 key——
//     历史 bug：两个 map 都用 key 查找，IP 名额从未归还，NAT 后
//     正常用户登录约 30 次即被误封一小时。
func finishLoginAttempt(key, ip string, success bool) {
	if !success {
		return
	}
	loginAttemptsMu.Lock()
	defer loginAttemptsMu.Unlock()
	delete(loginAttempts, key)
	if e, ok := ipAttempts[ip]; ok {
		if e.count > 0 {
			e.count--
		}
		if e.count == 0 && e.until == 0 {
			delete(ipAttempts, ip)
		}
	}
}

// dummyHash 用于"用户不存在"分支的耗时对齐：用户存在时走 bcrypt（约 100ms），
// 不存在时直接返回的话，响应时间差可被用来枚举有效用户名。
var dummyHash = func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("timing-alignment-dummy"), bcrypt.DefaultCost)
	return h
}()

const (
	// 用户名会成为限流键并写入日志：不设上限时匿名请求可塞入接近 10MB 的
	// 用户名，每个 IP 被封前约占 300MB 内存直到 TTL 清理
	maxUsernameBytes = 128
	// bcrypt 只接受 72 字节以内的密码，超出时 GenerateFromPassword 返回错误
	maxPasswordBytes = 72
	// 首次初始化除密钥外，仍需在进程启动后的开放窗口内完成。
	setupWindow = 15 * time.Minute
)

// setupDeadline 在包初始化（即进程启动）时确定
var setupDeadline = time.Now().Add(setupWindow)

// ===== Handlers =====

// Login handles POST /api/v1/auth/login
func (h *Handler) Login() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db := h.DB

		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !model.DecodeJSON(r, &body) {
			model.RespondError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		if body.Username == "" || body.Password == "" {
			model.RespondError(w, http.StatusBadRequest, "请输入用户名和密码")
			return
		}
		// 必须在登记限流名额之前拦截，超长用户名不进入限流表与日志
		if len(body.Username) > maxUsernameBytes {
			model.RespondError(w, http.StatusBadRequest, "用户名过长")
			return
		}

		ip := ipFromRemote(r.RemoteAddr)

		// 限流键为 IP+用户名：反代/NAT 后所有访客共享出口 IP，
		// 纯 IP 键会让攻击者用 5 次错误密码锁死全部用户（登录 DoS）
		limitKey := ip + "|" + body.Username

		// 原子校验+登记尝试名额（见 beginLoginAttempt 的并发说明）
		if !beginLoginAttempt(limitKey, ip) {
			slog.Warn("登录限流", "ip", ip)
			model.RespondError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请 15 分钟后再试")
			return
		}

		recordLoginAttempt := func(success bool) { finishLoginAttempt(limitKey, ip, success) }

		// The hash and signing key must come from the same database snapshot.
		user, secret, err := queries.GetUserByUsername(r.Context(), db, body.Username)
		if err != nil {
			slog.Error("查询用户失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		if user == nil {
			// 跑一次 dummy bcrypt，让响应耗时与"用户存在但密码错误"一致
			_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(body.Password))
			recordLoginAttempt(false)
			slog.Warn("登录失败 - 用户不存在", "ip", ip, "username", body.Username)
			model.RespondError(w, http.StatusUnauthorized, "用户名或密码错误")
			return
		}

		if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(body.Password)); err != nil {
			recordLoginAttempt(false)
			slog.Warn("登录失败 - 密码错误", "ip", ip, "username", body.Username)
			model.RespondError(w, http.StatusUnauthorized, "用户名或密码错误")
			return
		}

		if secret == "" {
			err := h.Secrets.Rotate(func() error {
				var err error
				secret, err = queries.InitializeUserSessionSecret(r.Context(), db, user.ID, user.PasswordHash, generateSessionSecret())
				return err
			})
			if errors.Is(err, sql.ErrNoRows) {
				model.RespondError(w, http.StatusUnauthorized, "用户名或密码错误")
				return
			}
			if err != nil {
				slog.Error("保存会话密钥失败", "error", err)
				model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
		}

		recordLoginAttempt(true)
		cookieValue := session.Sign(user.ID, secret)
		setSessionCookie(w, cookieValue, isSecureRequest(r))

		slog.Info("登录成功", "ip", ip, "username", body.Username)
		model.RespondJSON(w, http.StatusOK, map[string]any{"success": true})
	}
}

// Logout handles POST /api/v1/auth/logout
func (h *Handler) Logout() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h.Secrets.Rotate(func() error {
			return queries.SetSetting(r.Context(), h.DB, "session_secret", generateSessionSecret())
		}); err != nil {
			slog.Error("轮换会话密钥失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		clearSessionCookie(w)
		model.RespondJSON(w, http.StatusOK, map[string]any{"success": true})
	}
}

// updateCredentials commits a credential change and its signing key together.
func (h *Handler) updateCredentials(ctx context.Context, secret string, change func(*sql.Tx) error) error {
	return h.Secrets.Rotate(func() error {
		tx, err := h.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := change(tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('session_secret', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, secret); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// Setup handles POST /api/v1/auth/setup — initial admin account creation
func (h *Handler) Setup() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		count, err := queries.GetUserCount(ctx, h.DB)
		if err != nil {
			slog.Error("查询用户数失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		if count > 0 {
			model.RespondError(w, http.StatusBadRequest, "管理员账号已配置，不能重复初始化")
			return
		}
		if time.Now().After(setupDeadline) {
			model.RespondError(w, http.StatusForbidden, "初始化窗口已过期，请重启服务后在 15 分钟内完成初始化")
			return
		}

		bootstrapSecret := os.Getenv("NAV_BOOTSTRAP_SECRET")
		if strings.TrimSpace(bootstrapSecret) == "" {
			model.RespondError(w, http.StatusForbidden, "请先在服务端设置 NAV_BOOTSTRAP_SECRET")
			return
		}

		var body struct {
			Username        string `json:"username"`
			Password        string `json:"password"`
			BootstrapSecret string `json:"bootstrapSecret"`
		}
		if !model.DecodeJSON(r, &body) {
			model.RespondError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		expected, supplied := sha256.Sum256([]byte(bootstrapSecret)), sha256.Sum256([]byte(body.BootstrapSecret))
		if subtle.ConstantTimeCompare(expected[:], supplied[:]) != 1 {
			model.RespondError(w, http.StatusForbidden, "初始化密钥错误")
			return
		}
		if body.Username == "" {
			model.RespondError(w, http.StatusBadRequest, "请输入用户名")
			return
		}
		if len(body.Username) < 2 {
			model.RespondError(w, http.StatusBadRequest, "用户名至少 2 个字符")
			return
		}
		if len(body.Username) > maxUsernameBytes {
			model.RespondError(w, http.StatusBadRequest, "用户名最多 128 字节（中文约 42 个字）")
			return
		}
		if len(body.Password) < 6 {
			model.RespondError(w, http.StatusBadRequest, "密码至少 6 位")
			return
		}
		if len(body.Password) > maxPasswordBytes {
			model.RespondError(w, http.StatusBadRequest, "密码最多 72 字节（中文约 24 个字）")
			return
		}

		hashed, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
		if err != nil {
			slog.Error("密码哈希失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		userID, secret := model.NewID(), generateSessionSecret()
		err = h.updateCredentials(ctx, secret, func(tx *sql.Tx) error {
			return queries.CreateUser(ctx, tx, userID, body.Username, string(hashed), model.Now())
		})
		if errors.Is(err, sql.ErrNoRows) {
			model.RespondError(w, http.StatusBadRequest, "管理员账号已配置，不能重复初始化")
			return
		}
		if err != nil {
			slog.Error("初始化管理员失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "创建管理员账号失败")
			return
		}

		setSessionCookie(w, session.Sign(userID, secret), isSecureRequest(r))

		slog.Info("管理员初始化完成并自动登录", "username", body.Username)
		model.RespondJSON(w, http.StatusCreated, map[string]any{"success": true})
	}
}

// AuthStatus handles GET /api/v1/auth/status
func (h *Handler) AuthStatus() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		count, _ := queries.GetUserCount(r.Context(), h.DB)
		_, loggedIn := checkSession(r, h.Secrets)

		model.RespondJSON(w, http.StatusOK, map[string]any{
			"setupRequired": count == 0,
			"loggedIn":      loggedIn,
		})
	}
}

// ChangePassword handles POST /api/v1/auth/change-password
func (h *Handler) ChangePassword() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db := h.DB

		// 限流 key 必须剥离端口，否则每次连接的随机源端口会被视为不同 IP，限流失效
		ip := ipFromRemote(r.RemoteAddr)
		pwKey := ip + "|__change-password"
		if !beginLoginAttempt(pwKey, ip) {
			slog.Warn("修改密码限流", "ip", ip)
			model.RespondError(w, http.StatusTooManyRequests, "操作过于频繁，请 15 分钟后再试")
			return
		}

		cookie, err := r.Cookie(session.CookieName)
		if err != nil || h.Secrets == nil {
			model.RespondError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		ctx := r.Context()
		oldSecret := h.Secrets.Get(ctx)
		if oldSecret == "" {
			model.RespondError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		uid := session.Verify(cookie.Value, oldSecret)
		if uid == "" {
			model.RespondError(w, http.StatusUnauthorized, "请先登录")
			return
		}

		var body struct {
			CurrentPassword string `json:"currentPassword"`
			NewPassword     string `json:"newPassword"`
		}
		if !model.DecodeJSON(r, &body) {
			model.RespondError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		if body.CurrentPassword == "" {
			model.RespondError(w, http.StatusBadRequest, "请输入当前密码")
			return
		}
		if len(body.NewPassword) < 6 {
			model.RespondError(w, http.StatusBadRequest, "新密码至少 6 位")
			return
		}
		if len(body.NewPassword) > maxPasswordBytes {
			model.RespondError(w, http.StatusBadRequest, "新密码最多 72 字节（中文约 24 个字）")
			return
		}

		// 直接用 uid 查用户
		var pwHash string
		err = db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, uid).Scan(&pwHash)
		if err != nil {
			slog.Error("查询用户密码失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}

		if err := bcrypt.CompareHashAndPassword([]byte(pwHash), []byte(body.CurrentPassword)); err != nil {
			finishLoginAttempt(pwKey, ip, false)
			slog.Warn("修改密码 - 当前密码错误", "ip", ip)
			model.RespondError(w, http.StatusForbidden, "当前密码错误")
			return
		}

		finishLoginAttempt(pwKey, ip, true)

		newHash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), bcrypt.DefaultCost)
		if err != nil {
			slog.Error("密码哈希失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		err = h.updateCredentials(ctx, generateSessionSecret(), func(tx *sql.Tx) error {
			return queries.UpdateUserPassword(ctx, tx, uid, pwHash, oldSecret, string(newHash))
		})
		if errors.Is(err, sql.ErrNoRows) {
			model.RespondError(w, http.StatusUnauthorized, "会话已失效，请重新登录")
			return
		}
		if err != nil {
			slog.Error("修改密码失败", "error", err)
			model.RespondError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}

		slog.Info("密码修改成功", "uid", uid)
		model.RespondJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "密码已修改，请重新登录",
		})
	}
}

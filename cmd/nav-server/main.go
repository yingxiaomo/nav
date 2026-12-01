package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/YingXiaoMo/nav/internal/db"
	"github.com/YingXiaoMo/nav/internal/db/queries"
	"github.com/YingXiaoMo/nav/internal/handler"
	"github.com/YingXiaoMo/nav/internal/middleware"
	"github.com/YingXiaoMo/nav/internal/notify"
	"github.com/YingXiaoMo/nav/internal/remote"
	"github.com/YingXiaoMo/nav/internal/service"
	"github.com/YingXiaoMo/nav/internal/session"
	"github.com/YingXiaoMo/nav/internal/tgbot"
)

// Config 包装所有运行时配置
type Config struct {
	Port      int
	DBPath    string
	UploadDir string
	DataDir   string
	StaticDir string // 静态文件目录（全合一模式），空字符串表示不启用
}

// loadConfig 从环境变量读取配置
func loadConfig() Config {
	port := 8642
	if p := os.Getenv("PORT"); p != "" {
		if v, err := strconv.Atoi(p); err == nil {
			port = v
		}
	}

	dbPath := os.Getenv("DATABASE_URL")
	if dbPath == "" {
		dbPath = "./data/nav.db"
	}

	uploadDir := os.Getenv("UPLOAD_DIR")
	if uploadDir == "" {
		uploadDir = "./data/uploads"
	}

	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}

	staticDir := "./public"
	if info, err := os.Stat(staticDir); err != nil || !info.IsDir() {
		staticDir = "" // 不启用全合一模式
	}

	return Config{
		Port:      port,
		DBPath:    dbPath,
		UploadDir: uploadDir,
		DataDir:   dataDir,
		StaticDir: staticDir,
	}
}

// recoveryMiddleware 捕获 handler panic，防止服务崩溃
func recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				slog.Error("handler panic 已恢复", "error", err, "path", r.URL.Path)
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// cspPolicy 与 next.config.ts 保持一致（Docker 合一模式走静态导出，
// next.config 的 headers() 不生效，CSP 必须由 Go 侧兜底）。
// 'unsafe-inline' 是 Next.js hydration 所必需；connect-src 放行任意
// http(s) 是因为云同步端点（S3/WebDAV/自建）由用户配置、无法预先枚举。
const cspPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline' https://fonts.googleapis.com https://api.github.com https://*.vercel.com https://cdnjs.cloudflare.com https://static.cloudflareinsights.com; " +
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com https://cdnjs.cloudflare.com; " +
	"img-src 'self' data: https://* http://*; " +
	"font-src 'self' https://fonts.gstatic.com https://cdnjs.cloudflare.com; " +
	"connect-src 'self' https: http:; " +
	"form-action 'self'; " +
	"frame-src 'self'"

// securityHeadersMiddleware 注入安全响应头。
func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// HTTPS 反代场景生效；纯 HTTP 部署浏览器按规范忽略该头，无副作用
		h.Set("Strict-Transport-Security", "max-age=31536000")
		if strings.HasPrefix(r.URL.Path, "/_next/static/") {
			// 内容寻址的构建产物，可长期缓存
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else if strings.HasPrefix(r.URL.Path, "/api/") {
			// API 响应含登录态与配置数据，禁止缓存落盘
			h.Set("Cache-Control", "no-store")
		}
		h.Set("Content-Security-Policy", cspPolicy)
		next.ServeHTTP(w, r)
	})
}

// run 执行服务初始化流程，可单元测试
func run(ctx context.Context, cfg Config) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("数据库初始化失败: %w", err)
	}
	defer database.Close()

	if err := db.Migrate(database); err != nil {
		return fmt.Errorf("数据库迁移失败: %w", err)
	}
	slog.Info("数据库初始化完成", "path", cfg.DBPath)

	// session_secret 缓存：避免每个认证请求都查一次库（单连接 SQLite 下会串行排队）
	secrets := session.NewSecretProvider(func(ctx context.Context) (string, error) {
		return queries.GetSetting(ctx, database, "session_secret")
	})

	if err := os.MkdirAll(cfg.UploadDir, 0755); err != nil {
		return fmt.Errorf("创建上传目录失败: %w", err)
	}

	// 启动后台清理任务
	handler.StartLoginAttemptsCleanup(ctx)
	tgbot.StartHistoryCleanup(ctx)

	// Docker service (optional)
	dockerSvc, err := service.NewDockerService()
	if err != nil {
		slog.Warn("Docker 服务初始化失败（无 Docker socket?）", "error", err)
	} else {
		slog.Info("Docker 服务初始化完成")
		defer dockerSvc.Close()
	}

	dockerMetaStore := service.NewDockerMetadataStore(cfg.DataDir + "/docker-metadata.json")

	// Health checker
	notifyCfg := notify.Config{CooldownMinutes: 30}
	if nv, err := queries.GetSetting(context.Background(), database, "monitor_notify"); err == nil && nv != "" {
		json.Unmarshal([]byte(nv), &notifyCfg)
	}
	var hcNotifier service.Notifier
	if notifyCfg.Enabled {
		hcNotifier = notify.NewSender(notifyCfg)
		slog.Info("监控通知已启用", "apprise", notifyCfg.AppriseURL != "")
	}
	healthChecker := service.NewHealthChecker(database, hcNotifier)
	healthChecker.Start(ctx)
	defer healthChecker.Stop()
	slog.Info("健康检查服务已启动")

	// Docker stats snapshotter
	var dockerSnap *service.DockerSnapshotter
	if dockerSvc != nil {
		dockerSnap = service.NewDockerSnapshotter(dockerSvc)
		dockerSnap.Start(ctx)
		defer dockerSnap.Stop()
		slog.Info("Docker stats 快照服务已启动")
	}

	// Telegram Bot + device manager
	var tgBot *tgbot.Bot
	// TOFU 主机密钥校验：已知密钥持久化到 data/ssh_known_hosts.json
	hostKeys := remote.NewHostKeyManager(cfg.DataDir + "/ssh_known_hosts.json")
	deviceMgr := remote.NewManager(remote.NewSSHExec(hostKeys))
	if devCfg, err := queries.GetSetting(context.Background(), database, "device_config"); err == nil {
		deviceMgr.Load(devCfg)
	}
	if bt, err := queries.GetSetting(context.Background(), database, "bot_config"); err == nil && bt != "" {
		var bc tgbot.BotConfig
		if json.Unmarshal([]byte(bt), &bc) == nil && bc.Token != "" {
			tgBot = tgbot.NewBot(bc)
			cmdHandler := &tgbot.CmdHandler{
				Health:  healthChecker,
				Docker:  dockerSvc,
				Devices: deviceMgr,
				DB:      database,
			}
			if aiCfgStr, err := queries.GetSetting(context.Background(), database, "ai_config"); err == nil && aiCfgStr != "" {
				var aiCfg tgbot.LLMConfig
				json.Unmarshal([]byte(aiCfgStr), &aiCfg)
				cmdHandler.LLM = aiCfg
			}
			tgBot.Start(cmdHandler)
			defer tgBot.Stop()
			slog.Info("TG Bot 已启动")
		}
	}

	mux := http.NewServeMux()
	app := &handler.Handler{
		DB:            database,
		Secrets:       secrets,
		HealthChecker: healthChecker,
		DockerSvc:     dockerSvc,
		DockerMeta:    dockerMetaStore,
		DockerSnap:    dockerSnap,
		HostKeys:      hostKeys,
		UploadDir:     cfg.UploadDir,
		DataDir:       cfg.DataDir,
	}

	app.RegisterRoutes(mux)

	// Uploads
	mux.Handle("GET /uploads/", http.StripPrefix("/uploads/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		http.FileServer(http.Dir(cfg.UploadDir)).ServeHTTP(w, r)
	})))

	// All-in-one static serving
	if cfg.StaticDir != "" {
		slog.Info("检测到静态文件，启用合体模式", "dir", cfg.StaticDir)
		mux.Handle("GET /admin", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, cfg.StaticDir+"/admin.html")
		}))
		mux.Handle("GET /", http.FileServer(http.Dir(cfg.StaticDir)))
	}

	// 所有路由注册完毕后再包认证与安全中间件
	// OriginCheck：同站跨源 CSRF 防护（同机其他端口服务可带 SameSite Cookie）
	muxWithAuth := middleware.SessionAuth(secrets)(mux)
	muxWithAuth = middleware.OriginCheck(muxWithAuth)
	muxWithAuth = securityHeadersMiddleware(muxWithAuth)
	rootHandler := recoveryMiddleware(muxWithAuth)

	srv := &http.Server{
		Addr:         ":" + strconv.Itoa(cfg.Port),
		Handler:      rootHandler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: writeTimeout,
		IdleTimeout:  120 * time.Second,
	}
	return serve(ctx, srv)
}

// writeTimeout 须长于处理器内部最长超时（SSH exec 与 LLM 调用均为 30s）：
// 两者相等时超时错误响应写不出去，客户端只收到 EOF。SSE 日志流每次写前
// 自行续期写截止时间，WebSocket 升级后清除截止时间，均不受此值影响。
const writeTimeout = 45 * time.Second

// isStreamRequest 识别长连接端点（handler.RegisterRoutes 里的 WebSocket 终端与
// SSE 日志流）：Shutdown 不会等它们自行结束（WebSocket 已被 Hijack、不受跟踪；
// 日志 follow 永不返回），必须在关闭开始时主动取消，否则会拖满整个关闭超时。
func isStreamRequest(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/v1/ws/") ||
		strings.HasPrefix(r.URL.Path, "/api/v1/admin/docker/logs/")
}

// cancelStreamsOnShutdown 让长连接请求的上下文随 stop 一起取消，其余请求原样放行。
func cancelStreamsOnShutdown(stop context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isStreamRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stopAfter := context.AfterFunc(stop, cancel)
		defer stopAfter()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func serve(ctx context.Context, srv *http.Server) error {
	// 请求上下文不随关闭信号取消：Shutdown 期间在途请求（写库事务）照常完成，
	// Shutdown 返回（或超时强关）后才取消。历史问题：BaseContext 直接用信号
	// 上下文，SIGTERM 一到在途事务即被 database/sql 回滚。
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	streamCtx, cancelStreams := context.WithCancel(baseCtx)
	srv.BaseContext = func(net.Listener) context.Context { return baseCtx }
	srv.Handler = cancelStreamsOnShutdown(streamCtx, srv.Handler)
	srv.RegisterOnShutdown(cancelStreams)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		<-ctx.Done()
		slog.Info("收到关闭信号，开始优雅关闭...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := srv.Shutdown(shutdownCtx)
		if err != nil {
			_ = srv.Close()
		}
		done <- err
	}()

	slog.Info("Nav Server 启动", "addr", srv.Addr)
	err := srv.ListenAndServe()
	cancel() // 启动失败也必须收回关闭协程。
	shutdownErr := <-done
	if err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("服务异常退出: %w", err)
	}
	if shutdownErr != nil {
		return fmt.Errorf("服务关闭失败: %w", shutdownErr)
	}
	slog.Info("HTTP 服务已关闭")
	return nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		healthcheckMain()
		return
	}

	cfg := loadConfig()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg); err != nil {
		slog.Error("服务启动失败", "error", err)
		os.Exit(1)
	}
}

// healthcheckMain 用于 scratch 镜像容器健康检查
func healthcheckMain() {
	port := "8642"
	if p := os.Getenv("PORT"); p != "" {
		port = p
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/api/v1/health")
	if err != nil {
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		os.Exit(1)
	}
	os.Exit(0)
}

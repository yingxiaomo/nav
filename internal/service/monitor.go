package service

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/secret"
)

// HealthChecker periodically performs HTTP health checks on monitor targets
// and holds the most recent results in memory.
type HealthChecker struct {
	db          *sql.DB
	results     map[string]model.CheckResult
	gens        map[string]uint64 // 目标配置版本，编辑/删除时递增，用来丢弃旧配置的在途检查结果
	mu          sync.RWMutex      // 保护 results、gens、notify
	running     bool
	muRun       sync.Mutex
	lifecycleMu sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	started     bool
	stopped     bool
	wg          sync.WaitGroup
	sem         chan struct{} // concurrency limiter
	notify      Notifier      // 通知配置保存后经 SetNotifier 热替换，读写都须持有 mu
}

// Notifier 健康检查状态变更通知接口
type Notifier interface {
	TryNotify(targetID string) bool
	MarkNotified(targetID string)
	ClearNotified(targetID string)
	Send(name, url, status string)
	SendRecovery(name, url string)
}

const maxConcurrentHealthChecks = 10

// NewHealthChecker creates a new HealthChecker.
func NewHealthChecker(db *sql.DB, notifier ...Notifier) *HealthChecker {
	ctx, cancel := context.WithCancel(context.Background())
	hc := &HealthChecker{
		ctx:     ctx,
		cancel:  cancel,
		db:      db,
		results: make(map[string]model.CheckResult),
		gens:    make(map[string]uint64),
		sem:     make(chan struct{}, maxConcurrentHealthChecks),
	}
	if len(notifier) > 0 {
		hc.notify = notifier[0]
	}
	return hc
}

// SetNotifier 替换告警通知器，nil 表示停用。通知配置原先只在启动时读取一次，改完要重启才生效。
func (h *HealthChecker) SetNotifier(n Notifier) {
	h.mu.Lock()
	h.notify = n
	h.mu.Unlock()
}

// Start begins periodic health checks every 60 seconds.
func (h *HealthChecker) Start(ctx context.Context) {
	h.lifecycleMu.Lock()
	if h.started || h.stopped {
		h.lifecycleMu.Unlock()
		return
	}
	h.started = true
	h.wg.Add(1)
	stop := context.AfterFunc(ctx, h.cancel)
	h.lifecycleMu.Unlock()

	go func() {
		defer h.wg.Done()
		defer stop()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		cleanupTicker := time.NewTicker(24 * time.Hour)
		defer cleanupTicker.Stop()
		h.runAllChecks(h.ctx)
		for {
			select {
			case <-ticker.C:
				h.runAllChecks(h.ctx)
			case <-cleanupTicker.C:
				if err := h.cleanOldHistory(); err != nil {
					slog.Warn("清理历史检查记录失败", "error", err)
				}
			case <-h.ctx.Done():
				return
			}
		}
	}()
}

// Stop cancels checks and waits before callers close the database.
func (h *HealthChecker) Stop() {
	h.lifecycleMu.Lock()
	h.stopped = true
	h.cancel()
	h.lifecycleMu.Unlock()
	h.wg.Wait()
}

func (h *HealthChecker) beginCheck() (context.Context, bool) {
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	if h.stopped || h.ctx.Err() != nil {
		return h.ctx, false
	}
	h.wg.Add(1)
	return h.ctx, true
}

// GetResults returns all latest check results for all targets.
func (h *HealthChecker) GetResults() []model.CheckResult {
	targets := h.getTargets()
	h.mu.RLock()
	defer h.mu.RUnlock()

	results := make([]model.CheckResult, 0, len(targets))
	for _, t := range targets {
		r, ok := h.results[t.ID]
		if !ok {
			r = model.CheckResult{
				ID:        t.ID,
				Name:      t.Name,
				URL:       t.URL,
				Status:    "error",
				Latency:   nil,
				LastCheck: nil,
			}
		}
		results = append(results, r)
	}
	return results
}

// runAllChecks performs HTTP checks against all targets in the database.
// Uses a semaphore to limit concurrent HTTP requests.
func (h *HealthChecker) runAllChecks(ctx context.Context) {
	lifecycleCtx, ok := h.beginCheck()
	if !ok {
		return
	}
	defer h.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifecycleCtx, cancel)
	defer stop()
	h.muRun.Lock()
	if h.running {
		h.muRun.Unlock()
		slog.Debug("Health check already in progress, skipping this round")
		return
	}
	h.running = true
	h.muRun.Unlock()

	defer func() {
		h.muRun.Lock()
		h.running = false
		h.muRun.Unlock()
	}()

	// 先快照版本再读配置：读到旧配置的检查，其版本必然早于编辑/删除后的版本
	h.mu.RLock()
	gens := maps.Clone(h.gens)
	h.mu.RUnlock()
	targets := h.getTargets()
	if len(targets) == 0 {
		return
	}

	var wg sync.WaitGroup
	for i := range targets {
		select {
		case h.sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func(t model.MonitorTarget) {
			defer wg.Done()
			defer func() { <-h.sem }() // release
			result := h.checkTarget(ctx, t)

			if ctx.Err() != nil || !h.updateResult(result, gens[t.ID]) {
				return
			}
			h.recordHistory(result)
		}(targets[i])
	}
	wg.Wait()
}

// updateResult keeps cached state and notification cooldown transitions atomic.
// gen 是读取目标配置前取的版本；期间目标被编辑或删除就丢弃结果并返回 false，
// 否则旧地址的在途检查会覆盖新结果、误发告警，或给已删除的目标写结果和历史。
func (h *HealthChecker) updateResult(result model.CheckResult, gen uint64) bool {
	h.mu.Lock()
	if h.gens[result.ID] != gen {
		h.mu.Unlock()
		return false
	}
	prev, hadPrev := h.results[result.ID]
	h.results[result.ID] = result
	n := h.notify
	var alert, recovery bool
	if n != nil {
		if result.Status != "ok" {
			alert = n.TryNotify(result.ID)
		} else if hadPrev && prev.Status != "ok" {
			recovery = true
			n.ClearNotified(result.ID)
		}
	}
	h.mu.Unlock()
	if alert {
		n.Send(result.Name, result.URL, result.Status)
	}
	if recovery {
		n.SendRecovery(result.Name, result.URL)
	}
	return true
}

// genOf 返回目标当前的配置版本，须在读取该目标配置之前调用（见 updateResult）。
func (h *HealthChecker) genOf(id string) uint64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.gens[id]
}

// forgetTarget 在编辑或删除目标后调用：递增版本让在途的旧检查作废，并清掉缓存结果和告警冷却。
// 不清冷却的话，修好地址后没有旧结果可比、不会触发恢复，冷却期内再次宕机就不告警了。
func (h *HealthChecker) forgetTarget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gens[id]++
	delete(h.results, id)
	if h.notify != nil {
		h.notify.ClearNotified(id)
	}
}

// checkTarget performs a check against a target.
// For HTTP targets: tries HEAD first, falls back to GET.
// For Ping targets: uses system ping command.
func (h *HealthChecker) checkTarget(ctx context.Context, target model.MonitorTarget) model.CheckResult {
	timeout := target.Timeout
	if timeout <= 0 {
		timeout = 5000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
	defer cancel()
	if target.CheckType == "ping" {
		return h.pingTarget(ctx, target)
	}

	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	return h.doCheck(client, ctx, target)
}

func (h *HealthChecker) doCheck(client *http.Client, ctx context.Context, target model.MonitorTarget) model.CheckResult {
	// Try HEAD first (faster, lighter)
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, "HEAD", target.URL, nil)
	if err != nil {
		now := model.Now()
		return model.CheckResult{
			ID:        target.ID,
			Name:      target.Name,
			URL:       target.URL,
			Status:    "error",
			Latency:   nil,
			LastCheck: &now,
		}
	}

	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	now := model.Now()

	if err != nil {
		// HEAD failed (timeout/TLS/network) — fall back to GET
		slog.Debug("HEAD 请求失败，回退到 GET", "url", target.URL, "error", err)
		return h.doGetCheck(client, ctx, target)
	}
	resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return model.CheckResult{
			ID:        target.ID,
			Name:      target.Name,
			URL:       target.URL,
			Status:    "ok",
			Latency:   &latency,
			LastCheck: &now,
		}
	}

	// HEAD returned 4xx/5xx — fall back to GET for a definitive status
	return h.doGetCheck(client, ctx, target)
}

// pingTarget 通过 ICMP Ping 检查目标可达性
func (h *HealthChecker) pingTarget(ctx context.Context, target model.MonitorTarget) model.CheckResult {
	host := target.URL
	// 去掉协议前缀
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimPrefix(host, "https://")
	// 去掉路径
	if idx := strings.Index(host, "/"); idx > 0 {
		host = host[:idx]
	}

	count := "1"
	timeout := target.Timeout
	if timeout <= 0 {
		timeout = 5000
	}

	now := model.Now()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "ping", "-n", count, "-w", strconv.Itoa(timeout), host)
	} else {
		// Unix 的 -W 单位因平台而异，由 context 统一限制毫秒级总时长。
		cmd = exec.CommandContext(ctx, "ping", "-c", count, host)
	}

	start := time.Now()
	err := cmd.Run()
	latency := time.Since(start).Milliseconds()

	if err != nil {
		return model.CheckResult{
			ID: target.ID, Name: target.Name, URL: target.URL,
			Status: "timeout", Latency: nil, LastCheck: &now,
		}
	}

	return model.CheckResult{
		ID: target.ID, Name: target.Name, URL: target.URL,
		Status: "ok", Latency: &latency, LastCheck: &now,
	}
}

func (h *HealthChecker) doGetCheck(client *http.Client, ctx context.Context, target model.MonitorTarget) model.CheckResult {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, "GET", target.URL, nil)
	if err != nil {
		now := model.Now()
		return model.CheckResult{
			ID:        target.ID,
			Name:      target.Name,
			URL:       target.URL,
			Status:    "error",
			Latency:   nil,
			LastCheck: &now,
		}
	}

	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	now := model.Now()

	if err != nil {
		return model.CheckResult{
			ID:        target.ID,
			Name:      target.Name,
			URL:       target.URL,
			Status:    "timeout",
			Latency:   nil,
			LastCheck: &now,
		}
	}
	resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return model.CheckResult{
			ID:        target.ID,
			Name:      target.Name,
			URL:       target.URL,
			Status:    "ok",
			Latency:   &latency,
			LastCheck: &now,
		}
	}

	return model.CheckResult{
		ID:        target.ID,
		Name:      target.Name,
		URL:       target.URL,
		Status:    "error",
		Latency:   &latency,
		LastCheck: &now,
	}
}

// -------- CRUD for monitor targets ----------

// GetTargets retrieves all monitor targets from the database.
func (h *HealthChecker) GetTargets() []model.MonitorTarget {
	return h.getTargets()
}

// getTargets retrieves all monitor targets from the database.
func (h *HealthChecker) getTargets() []model.MonitorTarget {
	rows, err := h.db.QueryContext(h.ctx,
		"SELECT id, name, url, COALESCE(icon,''), COALESCE(mac,''), timeout, created_at, COALESCE(ssh_user,''), COALESCE(ssh_pass,''), COALESCE(check_type,'') FROM monitor_targets ORDER BY created_at",
	)
	if err != nil {
		slog.Warn("查询监控目标失败", "error", err)
		return nil
	}
	defer rows.Close()

	var targets []model.MonitorTarget
	for rows.Next() {
		var t model.MonitorTarget
		if err := rows.Scan(&t.ID, &t.Name, &t.URL, &t.Icon, &t.MAC, &t.Timeout, &t.CreatedAt, &t.SSHUser, &t.SSHPass, &t.CheckType); err != nil {
			slog.Warn("扫描监控目标失败", "error", err)
			continue
		}
		// SSH 密码可能加密存储（配置了 NAV_SECRET_KEY），使用前解密
		if pass, err := secret.Decrypt(t.SSHPass); err != nil {
			slog.Warn("解密监控 SSH 密码失败", "target", t.ID, "error", err)
			t.SSHPass = ""
		} else {
			t.SSHPass = pass
		}
		targets = append(targets, t)
	}
	return targets
}

// recordHistory 将一次检查结果写入 check_history，供在线率统计。
func (h *HealthChecker) recordHistory(r model.CheckResult) {
	var latency any
	if r.Latency != nil {
		latency = *r.Latency
	}
	if _, err := h.db.Exec(
		"INSERT INTO check_history (target_id, status, latency, checked_at) VALUES (?, ?, ?, ?)",
		r.ID, r.Status, latency, model.Now(),
	); err != nil {
		slog.Warn("记录检查历史失败", "error", err)
	}
}

// cleanOldHistory 清理 7 天前的历史记录
func (h *HealthChecker) cleanOldHistory() error {
	sevenDaysAgo := time.Now().AddDate(0, 0, -7).UnixMilli()
	_, err := h.db.Exec("DELETE FROM check_history WHERE checked_at < ?", sevenDaysAgo)
	return err
}

// GetUptimeAll 返回所有目标最近 24 小时的在线率（0-100）。
// 用一条 GROUP BY 聚合查询取代逐目标 COUNT，避免目标多时产生 N 次查询。
func (h *HealthChecker) GetUptimeAll() map[string]float64 {
	dayAgo := time.Now().Add(-24 * time.Hour).UnixMilli()

	// 先以全部目标初始化为 0（含尚无历史记录的新目标），保持原有行为
	result := make(map[string]float64)
	for _, t := range h.getTargets() {
		result[t.ID] = 0
	}

	rows, err := h.db.QueryContext(context.Background(),
		`SELECT target_id, COUNT(*), COALESCE(SUM(CASE WHEN status='ok' THEN 1 ELSE 0 END), 0)
		 FROM check_history WHERE checked_at > ? GROUP BY target_id`, dayAgo)
	if err != nil {
		slog.Warn("查询在线率失败", "error", err)
		return result
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var total, ok int
		if err := rows.Scan(&id, &total, &ok); err != nil {
			continue
		}
		if total > 0 {
			result[id] = float64(ok) / float64(total) * 100
		}
	}
	return result
}

// AddTarget creates a new monitor target and triggers an immediate check.
// Returns the created target and any error.
func (h *HealthChecker) AddTarget(input model.MonitorTargetInput) (*model.MonitorTarget, error) {
	timeout := 5000
	if input.Timeout != nil && *input.Timeout > 0 {
		timeout = *input.Timeout
	}
	var checkType string
	if input.CheckType != nil {
		checkType = *input.CheckType
	}

	target := model.MonitorTarget{
		ID:        model.NewID(),
		Name:      input.Name,
		URL:       input.URL,
		Icon:      input.Icon,
		MAC:       input.MAC,
		Timeout:   timeout,
		CreatedAt: model.Now(),
		SSHUser:   input.SSHUser,
		SSHPass:   input.SSHPass,
		CheckType: checkType,
	}

	gen := h.genOf(target.ID)
	_, err := h.db.Exec(
		"INSERT INTO monitor_targets (id, name, url, icon, mac, timeout, created_at, ssh_user, ssh_pass, check_type) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		target.ID, target.Name, target.URL, target.Icon, target.MAC, target.Timeout, target.CreatedAt, target.SSHUser, secret.Encrypt(target.SSHPass), target.CheckType,
	)
	if err != nil {
		return nil, fmt.Errorf("添加监控目标失败: %w", err)
	}

	// 首检放后台：同步检查最长阻塞 HTTP 请求 timeout 毫秒（目标多时成倍放大），
	// 结果由下一轮巡检周期自然补全（检查间隔 60s，数据延迟可接受）
	if ctx, ok := h.beginCheck(); ok {
		go func() {
			defer h.wg.Done()
			result := h.checkTarget(ctx, target)
			if ctx.Err() == nil {
				h.updateResult(result, gen)
			}
		}()
	}

	return &target, nil
}

// UpdateTarget updates an existing monitor target.
// 编辑弹窗不发 timeout/checkType，SSH 密码留空表示不改：这些字段缺省时 COALESCE 保留库里的旧值。
// 密码尤其不能覆盖：未配 NAV_SECRET_KEY 时解密失败显示为空，保存一次就会抹掉库里的密文。
func (h *HealthChecker) UpdateTarget(id string, input model.MonitorTargetInput) error {
	var pass any
	if input.SSHPass != "" {
		pass = secret.Encrypt(input.SSHPass)
	}
	result, err := h.db.Exec(
		"UPDATE monitor_targets SET name=?, url=?, icon=?, mac=?, timeout=COALESCE(?, timeout), ssh_user=?, ssh_pass=COALESCE(?, ssh_pass), check_type=COALESCE(?, check_type) WHERE id=?",
		input.Name, input.URL, input.Icon, input.MAC, input.Timeout, input.SSHUser, pass, input.CheckType, id,
	)
	if err != nil {
		return fmt.Errorf("更新监控目标失败: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("监控目标不存在: %s", id)
	}

	h.forgetTarget(id)
	return nil
}

// CheckNow 对指定 ID 的目标立即执行一次健康检查，并更新内存结果。
// 返回目标信息；如果目标不存在返回 nil。
func (h *HealthChecker) CheckNow(id string) *model.MonitorTarget {
	ctx, ok := h.beginCheck()
	if !ok {
		return nil
	}
	defer h.wg.Done()
	gen := h.genOf(id)
	targets := h.getTargets()
	for _, t := range targets {
		if t.ID == id {
			result := h.checkTarget(ctx, t)
			if ctx.Err() == nil {
				h.updateResult(result, gen)
			}
			return &t
		}
	}
	return nil
}

// DeleteTarget removes a monitor target and its cached results.
func (h *HealthChecker) DeleteTarget(id string) error {
	result, err := h.db.Exec("DELETE FROM monitor_targets WHERE id=?", id)
	if err != nil {
		return fmt.Errorf("删除监控目标失败: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("监控目标不存在: %s", id)
	}

	// 同步清理告警冷却记录，避免重建同名 id 后继承旧冷却窗口
	h.forgetTarget(id)
	return nil
}

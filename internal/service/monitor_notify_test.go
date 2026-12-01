package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/YingXiaoMo/nav/internal/model"
)

// mockNotifier 记录各类通知的调用次数，ShouldNotify 恒真便于观察 Send。
type mockNotifier struct {
	mu         sync.Mutex
	sends      int
	recoveries int
}

func (m *mockNotifier) TryNotify(string) bool    { return true }
func (m *mockNotifier) MarkNotified(string)      {}
func (m *mockNotifier) ClearNotified(string)     {}
func (m *mockNotifier) Send(_, _, _ string)      { m.mu.Lock(); m.sends++; m.mu.Unlock() }
func (m *mockNotifier) SendRecovery(_, _ string) { m.mu.Lock(); m.recoveries++; m.mu.Unlock() }

// TestRecoveryNotification 验证宕机→恢复的翻转会触发一次恢复通知（而非普通告警）。
func TestRecoveryNotification(t *testing.T) {
	database := setupTestDB(t)
	defer database.Close()

	var up atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if up.Load() {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	mock := &mockNotifier{}
	hc := NewHealthChecker(database, mock)
	defer hc.Stop()
	seedMonitorTarget(t, database, srv.URL)

	ctx := context.Background()
	up.Store(false)
	hc.runAllChecks(ctx) // 宕机轮次 → 触发告警
	up.Store(true)
	hc.runAllChecks(ctx) // 恢复轮次 → 触发恢复通知

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if mock.recoveries != 1 {
		t.Errorf("期望 1 次恢复通知，实际 %d", mock.recoveries)
	}
	if mock.sends < 1 {
		t.Errorf("期望至少 1 次宕机告警，实际 %d", mock.sends)
	}
}

type cooldownNotifier struct {
	mockNotifier
	cooled bool
	clears int
}

func (m *cooldownNotifier) TryNotify(string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cooled {
		return false
	}
	m.cooled = true
	return true
}

func (m *cooldownNotifier) ClearNotified(string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cooled = false
	m.clears++
}

func TestCheckNowRecoveryResetsCooldown(t *testing.T) {
	database := setupTestDB(t)
	defer database.Close()
	var up atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	notifier := &cooldownNotifier{}
	hc := NewHealthChecker(database, notifier)
	defer hc.Stop()
	id := seedMonitorTarget(t, database, server.URL)
	hc.runAllChecks(context.Background())
	up.Store(true)
	if hc.CheckNow(id) == nil {
		t.Fatal("manual check did not find target")
	}
	hc.CheckNow(id)
	up.Store(false)
	hc.CheckNow(id)
	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	if notifier.sends != 2 || notifier.recoveries != 1 || notifier.clears != 1 {
		t.Fatalf("notifications: down=%d recovery=%d clear=%d", notifier.sends, notifier.recoveries, notifier.clears)
	}
}

func TestConcurrentRecoveryUpdates(t *testing.T) {
	notifier := &cooldownNotifier{}
	hc := NewHealthChecker(nil, notifier)
	defer hc.Stop()
	hc.updateResult(model.CheckResult{ID: "target", Status: "error"}, 0)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { hc.updateResult(model.CheckResult{ID: "target", Status: "ok"}, 0) })
	}
	wg.Wait()
	if notifier.recoveries != 1 || notifier.clears != 1 {
		t.Fatalf("concurrent recovery repeated: recovery=%d clear=%d", notifier.recoveries, notifier.clears)
	}
}

// 宕机告警后编辑目标修好地址：UpdateTarget 须清掉冷却，否则冷却期内再次宕机不告警。
func TestUpdateTargetClearsCooldown(t *testing.T) {
	database := setupTestDB(t)
	defer database.Close()
	var up atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	notifier := &cooldownNotifier{}
	hc := NewHealthChecker(database, notifier)
	defer hc.Stop()
	id := seedMonitorTarget(t, database, server.URL)
	hc.runAllChecks(context.Background())
	up.Store(true)
	if err := hc.UpdateTarget(id, model.MonitorTargetInput{Name: "renamed", URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	hc.CheckNow(id)
	up.Store(false)
	hc.runAllChecks(context.Background())
	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	if notifier.sends != 2 {
		t.Fatalf("second outage after edit not alerted: sends=%d clears=%d", notifier.sends, notifier.clears)
	}
}

// 编辑或删除目标时，按旧配置发起的在途检查结束后不得写结果、历史或告警。
func TestStaleInflightCheckDropped(t *testing.T) {
	for _, mode := range []string{"update", "delete"} {
		t.Run(mode, func(t *testing.T) {
			database := setupTestDB(t)
			defer database.Close()
			started := make(chan struct{}, 4)
			release := make(chan struct{})
			slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
				w.WriteHeader(http.StatusBadGateway)
			}))
			defer slow.Close()
			good := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			defer good.Close()
			notifier := &mockNotifier{}
			hc := NewHealthChecker(database, notifier)
			defer hc.Stop()
			id := seedMonitorTarget(t, database, slow.URL)
			done := make(chan struct{})
			go func() { hc.runAllChecks(context.Background()); close(done) }()
			<-started
			if mode == "update" {
				if err := hc.UpdateTarget(id, model.MonitorTargetInput{Name: "fixed", URL: good.URL}); err != nil {
					t.Fatal(err)
				}
				hc.CheckNow(id)
			} else if err := hc.DeleteTarget(id); err != nil {
				t.Fatal(err)
			}
			close(release)
			<-done

			hc.mu.RLock()
			r, ok := hc.results[id]
			hc.mu.RUnlock()
			if mode == "update" && r.Status != "ok" || mode == "delete" && ok {
				t.Fatalf("stale result kept: ok=%v status=%q", ok, r.Status)
			}
			var history int
			if err := database.QueryRow("SELECT COUNT(*) FROM check_history WHERE target_id=?", id).Scan(&history); err != nil {
				t.Fatal(err)
			}
			notifier.mu.Lock()
			defer notifier.mu.Unlock()
			if history != 0 || notifier.sends != 0 {
				t.Fatalf("stale check wrote history=%d alerts=%d", history, notifier.sends)
			}
		})
	}
}

package service

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/YingXiaoMo/nav/internal/model"
)

func seedMonitorTarget(t *testing.T, database *sql.DB, url string) string {
	t.Helper()
	id := model.NewID()
	if _, err := database.Exec("INSERT INTO monitor_targets (id, name, url, timeout, created_at) VALUES (?, ?, ?, ?, ?)", id, "lifecycle", url, 10000, model.Now()); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHealthCheckerStopCancelsAndWaits(t *testing.T) {
	for _, mode := range []string{"periodic", "manual", "add", "start"} {
		t.Run(mode, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			database := setupTestDB(t)
			defer database.Close()
			hc := NewHealthChecker(database)
			defer hc.Stop()
			var id string
			if mode == "add" {
				timeout := 10000
				target, err := hc.AddTarget(model.MonitorTargetInput{Name: "added", URL: server.URL, Timeout: &timeout})
				if err != nil {
					t.Fatal(err)
				}
				id = target.ID
			} else {
				id = seedMonitorTarget(t, database, server.URL)
				switch mode {
				case "start":
					hc.Start(context.Background())
				case "manual":
					go hc.CheckNow(id)
				default:
					go hc.runAllChecks(context.Background())
				}
			}
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("check did not start")
			}
			done := make(chan struct{})
			go func() { hc.Stop(); close(done) }()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("Stop did not cancel and join checks")
			}
			if len(hc.sem) != 0 {
				t.Fatal("check semaphore still occupied after Stop")
			}
			if len(hc.results) != 0 {
				t.Fatal("shutdown cancellation published a false failure")
			}
			if hc.CheckNow(id) != nil {
				t.Fatal("stopped checker accepted new work")
			}
		})
	}
}

func TestCheckTargetClosesIdleConnections(t *testing.T) {
	closed := make(chan struct{}, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	server.Start()
	defer server.Close()
	result := new(HealthChecker).checkTarget(context.Background(), model.MonitorTarget{URL: server.URL})
	if result.Status != "ok" {
		t.Fatalf("check failed: %+v", result)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("per-check transport retained an idle connection")
	}
}

func TestCheckTargetHTTPDeadlineIncludesFallback(t *testing.T) {
	methods := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods <- r.Method
		<-r.Context().Done()
	}))
	defer server.Close()
	result := new(HealthChecker).checkTarget(context.Background(), model.MonitorTarget{URL: server.URL, Timeout: 80})
	if result.Status != "timeout" {
		t.Fatalf("result = %+v", result)
	}
	if method := <-methods; method != http.MethodHead {
		t.Fatalf("first method = %s", method)
	}
	select {
	case method := <-methods:
		t.Fatalf("expired check started a fresh %s request", method)
	default:
	}
}

func TestPingHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	result := new(HealthChecker).checkTarget(ctx, model.MonitorTarget{URL: "192.0.2.1", CheckType: "ping", Timeout: 10000})
	if result.Status != "timeout" || time.Since(start) > time.Second {
		t.Fatalf("ping ignored canceled context: %+v (%v)", result, time.Since(start))
	}
}

func TestPingSubsecondDeadline(t *testing.T) {
	if runtime.GOOS != "windows" {
		sleep, err := exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep unavailable for fake ping")
		}
		dir := t.TempDir()
		script := "#!/bin/sh\nexec '" + strings.ReplaceAll(sleep, "'", "'\"'\"'") + "' 10\n"
		if err := os.WriteFile(filepath.Join(dir, "ping"), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
	}
	start := time.Now()
	result := new(HealthChecker).checkTarget(context.Background(), model.MonitorTarget{URL: "192.0.2.1", CheckType: "ping", Timeout: 80})
	if result.Status != "timeout" || time.Since(start) > time.Second {
		t.Fatalf("ping exceeded subsecond deadline: %+v (%v)", result, time.Since(start))
	}
}

package service

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// 没挂载 socket 或 daemon 不可达时初始化必须报错，main 才会走"Docker 不可用"（503 提示）分支。
func TestNewDockerServiceRequiresDaemon(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix://"+filepath.ToSlash(filepath.Join(t.TempDir(), "missing.sock")))
	if svc, err := NewDockerService(); err == nil || svc != nil {
		t.Fatalf("missing socket: svc=%v err=%v, want error", svc, err)
	}

	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_ping" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("OK"))
	}))
	defer daemon.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(daemon.URL, "http://"))
	svc, err := NewDockerService()
	if err != nil {
		t.Fatalf("reachable daemon: %v", err)
	}
	_ = svc.Close()
}

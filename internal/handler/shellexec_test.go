package handler

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/YingXiaoMo/nav/internal/secret"
	"golang.org/x/crypto/ssh"
)

func TestSSHExecDecryptsDevicePassword(t *testing.T) {
	t.Setenv(secret.EnvKey, "ssh-exec-test-key")
	password := "alias-password"
	ciphertext := secret.Encrypt(password)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	authenticated, remoteDone := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(remoteDone)
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		config := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			authenticated <- string(pass)
			return nil, nil
		}}
		config.AddHostKey(signer)
		client, channels, _, err := ssh.NewServerConn(raw, config)
		if err != nil {
			return
		}
		defer client.Close()
		channel, ok := <-channels
		if !ok {
			return
		}
		ch, requests, err := channel.Accept()
		if err != nil {
			return
		}
		defer ch.Close()
		for request := range requests {
			if request.Type != "exec" {
				_ = request.Reply(false, nil)
				continue
			}
			_ = request.Reply(true, nil)
			_, _ = ch.Write([]byte("ok"))
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = ch.Close()
			return
		}
	}()

	body, err := json.Marshal(SSHExecRequest{
		Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port,
		User: "u", Pass: ciphertext, Command: "echo ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	(&Handler{}).SSHExec()(rec, httptest.NewRequest("POST", "/api/v1/ssh/exec", strings.NewReader(string(body))))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"output":"ok"`) {
		t.Fatalf("exec response = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case got := <-authenticated:
		if got != password {
			t.Fatalf("SSH server received %q, want decrypted password", got)
		}
	case <-time.After(time.Second):
		t.Fatal("SSH authentication did not complete")
	}
	select {
	case <-remoteDone:
	case <-time.After(time.Second):
		t.Fatal("SSH server did not stop")
	}
}

func TestSSHExecRejectsUndecryptableDevicePassword(t *testing.T) {
	t.Setenv(secret.EnvKey, "source-key")
	ciphertext := secret.Encrypt("alias-password")
	t.Setenv(secret.EnvKey, "different-key")
	body, err := json.Marshal(SSHExecRequest{Host: "127.0.0.1", User: "u", Pass: ciphertext, Command: "uptime"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	(&Handler{}).SSHExec()(rec, httptest.NewRequest("POST", "/api/v1/ssh/exec", strings.NewReader(string(body))))
	if rec.Code != 400 || strings.Contains(rec.Body.String(), ciphertext) {
		t.Fatalf("undecryptable password response leaked data: %d %s", rec.Code, rec.Body.String())
	}
}

// /ssh/exec 与 WS 终端共用 sshAddr：host 自带端口、裸 IPv6、URL 都要拼成正确的拨号地址。
func TestSSHAddr(t *testing.T) {
	for _, tc := range []struct {
		host string
		port int
		want string
	}{
		{"192.168.1.10", 0, "192.168.1.10:22"},
		{"192.168.1.10:2222", 0, "192.168.1.10:2222"},
		{"192.168.1.10:2222", 22, "192.168.1.10:2222"},
		{"nas.local", 2200, "nas.local:2200"},
		{"fe80::1", 0, "[fe80::1]:22"},
		{"[fe80::1]:2222", 0, "[fe80::1]:2222"},
		{"http://nas.local:8022/path", 0, "nas.local:8022"},
	} {
		if got := sshAddr(tc.host, tc.port); got != tc.want {
			t.Errorf("sshAddr(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}
}

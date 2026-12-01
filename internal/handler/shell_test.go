package handler

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/YingXiaoMo/nav/internal/secret"
)

func TestSSHWebSocketCancellation(t *testing.T) {
	for _, phase := range []string{"handshake", "session", "pty", "shell", "running"} {
		for _, source := range []string{"disconnect", "context"} {
			t.Run(phase+"/"+source, func(t *testing.T) {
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
				entered, remoteDone := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(remoteDone)
					raw, err := listener.Accept()
					if err != nil {
						return
					}
					defer raw.Close()
					if phase == "handshake" {
						close(entered)
						_, _ = io.Copy(io.Discard, raw)
						return
					}
					config := &ssh.ServerConfig{NoClientAuth: true}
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
					if phase == "session" {
						close(entered)
						_ = client.Wait()
						return
					}
					ch, requests, err := channel.Accept()
					if err != nil {
						return
					}
					defer ch.Close()
					for request := range requests {
						if (phase == "pty" && request.Type == "pty-req") || (phase == "shell" && request.Type == "shell") {
							close(entered)
							_ = client.Wait()
							return
						}
						_ = request.Reply(true, nil)
						if request.Type == "shell" {
							close(entered)
						}
					}
				}()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				handlerDone := make(chan struct{})
				h := &Handler{}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(handlerDone)
					h.SSHWebSocket()(w, r.WithContext(ctx))
				}))
				defer server.Close()
				ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer ws.Close()
				if err := ws.WriteJSON(map[string]any{"type": "auth", "host": listener.Addr().String(), "user": "u", "pass": "p"}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					t.Fatal("SSH phase not reached")
				}
				if source == "disconnect" {
					_ = ws.Close()
				} else {
					cancel()
				}
				select {
				case <-handlerDone:
				case <-time.After(time.Second):
					t.Fatal("WebSocket handler did not stop")
				}
				select {
				case <-remoteDone:
				case <-time.After(time.Second):
					t.Fatal("SSH connection leaked")
				}
			})
		}
	}
}

func TestSSHWebSocketDecryptsDevicePassword(t *testing.T) {
	t.Setenv(secret.EnvKey, "ssh-websocket-test-key")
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
			_ = request.Reply(true, nil)
			if request.Type == "shell" {
				_ = client.Wait()
				return
			}
		}
	}()

	handlerDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		(&Handler{}).SSHWebSocket()(w, r)
	}))
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteJSON(map[string]any{"type": "auth", "host": listener.Addr().String(), "user": "u", "pass": ciphertext}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-authenticated:
		if got != password {
			t.Fatalf("SSH server received %q, want decrypted password", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SSH authentication did not complete")
	}
	_ = ws.Close()
	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatal("WebSocket handler did not stop")
	}
	select {
	case <-remoteDone:
	case <-time.After(time.Second):
		t.Fatal("SSH server did not stop")
	}
}

func TestParseSSHHost(t *testing.T) {
	cases := map[string]string{
		"192.168.1.10":          "192.168.1.10",
		"192.168.1.10:2222":     "192.168.1.10:2222",
		"http://host:8080/path": "host:8080",
		"https://example.com/x": "example.com",
		"https://example.com":   "example.com",
		"ssh://box:22#frag":     "box:22",
		"box":                   "box",
	}
	for in, want := range cases {
		got, err := parseSSHHost(in)
		if err != nil {
			t.Errorf("parseSSHHost(%q) 返回错误: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("parseSSHHost(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

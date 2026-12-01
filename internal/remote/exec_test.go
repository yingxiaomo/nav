package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestExecSSHCancellation(t *testing.T) {
	for _, phase := range []string{"banner", "auth", "session", "exec", "output", "success"} {
		t.Run(phase, func(t *testing.T) {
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
			entered, done, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			defer close(release)
			go func() {
				defer close(done)
				raw, err := listener.Accept()
				if err != nil {
					return
				}
				defer raw.Close()
				if phase == "banner" {
					close(entered)
					_, _ = io.Copy(io.Discard, raw)
					return
				}
				config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
					if phase == "auth" {
						close(entered)
						<-release
					}
					return nil, nil
				}}
				config.AddHostKey(signer)
				conn, channels, _, err := ssh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				channel, ok := <-channels
				if !ok {
					return
				}
				if phase == "session" {
					close(entered)
					_ = conn.Wait()
					return
				}
				ch, requests, err := channel.Accept()
				if err != nil {
					return
				}
				defer ch.Close()
				request, ok := <-requests
				if !ok {
					return
				}
				if phase == "exec" {
					close(entered)
					_ = conn.Wait()
					return
				}
				_ = request.Reply(true, nil)
				_, _ = ch.Write([]byte("hello"))
				close(entered)
				if phase == "success" {
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					_ = ch.Close()
				}
				_ = conn.Wait()
			}()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type result struct {
				output string
				err    error
			}
			results := make(chan result, 1)
			go func() {
				output, err := NewSSHExec(nil).ExecSSHContext(ctx, listener.Addr().String(), "u", "p", "echo hello")

				results <- result{output, err}
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("SSH phase not reached")
			}
			if phase != "success" {
				cancel()
			}
			select {
			case got := <-results:
				if phase == "success" {
					if got.err != nil || got.output != "hello" {
						t.Fatalf("result = %q, %v", got.output, got.err)
					}
				} else if got.err == nil {
					t.Fatal("canceled operation succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("SSH operation did not stop on cancellation")
			}
			if phase == "auth" {
				release <- struct{}{}
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("SSH connection was not closed")
			}
		})
	}
}

func TestDialSSHHandshakeTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	client, err := DialSSH(ctx, listener.Addr().String(), &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 80 * time.Millisecond})
	if client != nil {
		client.Close()
	}
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("handshake timeout was not honored: %v (%v)", err, time.Since(start))
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed-out connection leaked")
	}
}

package remote

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSHExec 实现 Executor 接口的 SSH 执行器
type SSHExec struct {
	hostKeys *HostKeyManager
}

// NewSSHExec 创建执行器。hostKeys 用于 TOFU 主机密钥校验；为 nil 时退回到
// 不校验主机密钥（仅用于测试）。
func NewSSHExec(hostKeys *HostKeyManager) *SSHExec {
	return &SSHExec{hostKeys: hostKeys}
}

func (e *SSHExec) hostKeyCallback() ssh.HostKeyCallback {
	if e.hostKeys != nil {
		return e.hostKeys.Callback()
	}
	return ssh.InsecureIgnoreHostKey()
}

// DialSSH bounds TCP dial, key exchange and authentication with the same deadline.
func DialSSH(ctx context.Context, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
	if config.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, config.Timeout)
		defer cancel()
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := raw.SetDeadline(deadline); err != nil {
			raw.Close()
			return nil, err
		}
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, addr, config)
	if err != nil {
		raw.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		raw.Close()
		return nil, err
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		raw.Close()
		return nil, err
	}
	return ssh.NewClient(conn, chans, reqs), nil
}

func (e *SSHExec) ExecSSH(host, username, password, cmd string) (string, error) {
	return e.ExecSSHContext(context.Background(), host, username, password, cmd)
}

func (e *SSHExec) ExecSSHContext(ctx context.Context, host, username, password, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return e.execSSH(ctx, host, username, password, cmd)
}

func (e *SSHExec) execSSH(ctx context.Context, host, username, password, cmd string) (string, error) {
	// host 可能是 "192.168.0.10" 或 "192.168.0.10:22"
	addr := host
	if _, _, err := net.SplitHostPort(host); err != nil {
		addr = net.JoinHostPort(host, "22")
	}

	config := &ssh.ClientConfig{
		User: username,
		Auth: []ssh.AuthMethod{
			ssh.Password(password),
			// OpenWrt / 部分发行版只接受 keyboard-interactive
			ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = password
				}
				return answers, nil
			}),
		},
		HostKeyCallback: e.hostKeyCallback(),
		Timeout:         10 * time.Second,
	}

	conn, err := DialSSH(ctx, addr, config)
	if err != nil {
		return "", fmt.Errorf("SSH 连接失败: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	session, err := conn.NewSession()
	if err != nil {
		return "", fmt.Errorf("SSH 会话创建失败: %w", err)
	}

	stdout := newLimitedBuffer()
	stderr := newLimitedBuffer()
	session.Stdout = stdout
	session.Stderr = stderr

	// 取消时关闭 TCP，使建会话、exec 请求和输出拷贝都能退出；Run 返回后才读缓冲。
	if err := session.Run(cmd); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("命令执行已中断: %w", ctx.Err())
		}
		if errMsg := strings.TrimSpace(stderr.String()); errMsg != "" {
			return "", fmt.Errorf("命令执行失败: %s", errMsg)
		}
		return "", fmt.Errorf("命令执行失败: %w", err)
	}

	out := strings.TrimSpace(stdout.String())
	if stdout.overflow || stderr.overflow {
		out += "\n…（输出超限已截断）"
	}
	if out == "" {
		out = "✅ 命令执行完成（无输出）"
	}
	return truncate(out, 2000), nil
}

// maxSSHOutput 限制单命令输出缓冲：journalctl/ls -R 级输出若不设上限，
// 30 秒内可吃掉数百 MB 内存（截断发生在读完之后就来不及了）。
const maxSSHOutput = 64 * 1024

// limitedBuffer 超限后丢弃后续写入（保留开头），Write 恒报告成功——
// SSH 会话不因缓冲上限而中断。
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func newLimitedBuffer() *limitedBuffer {
	return &limitedBuffer{max: maxSSHOutput}
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if remain := l.max - l.buf.Len(); remain > 0 {
		if len(p) > remain {
			l.buf.Write(p[:remain])
			l.overflow = true
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return l.buf.String() }

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n]) + "..."
	}
	return s
}

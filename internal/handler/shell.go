package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/YingXiaoMo/nav/internal/remote"
	"github.com/YingXiaoMo/nav/internal/secret"
	navsession "github.com/YingXiaoMo/nav/internal/session"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// 仅允许同源发起的 WebSocket 握手，防止用户浏览的恶意网页驱动本端点
	// （跨站 WebSocket 劫持 / 用服务器做内网 SSH 跳板）。无 Origin 头的
	// 非浏览器客户端放行。
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return u.Host == r.Host
	},
}

// wsWriter 对 WebSocket 写操作加互斥：gorilla/websocket 要求同一时刻
// 只有一个 goroutine 调用写方法，并发写会导致 panic 或帧损坏。
// 每次写带 30s 超时：客户端停止读取 TCP 时写会永久阻塞，
// 没有deadline 会让泵 goroutine 和 SSH 会话永久泄漏。
type wsWriter struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

const wsWriteTimeout = 30 * time.Second

func (ww *wsWriter) writeMessage(msgType int, data []byte) error {
	ww.mu.Lock()
	defer ww.mu.Unlock()
	_ = ww.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return ww.conn.WriteMessage(msgType, data)
}

// hostKeyCallback 返回 TOFU 主机密钥校验回调；未注入 HostKeys 时退回不校验。
func (h *Handler) hostKeyCallback() ssh.HostKeyCallback {
	if h.HostKeys != nil {
		return h.HostKeys.Callback()
	}
	return ssh.InsecureIgnoreHostKey()
}

// SSHWebSocket handles GET /api/v1/ws/ssh — WebSocket SSH 代理
//
// SSH 凭据通过 WS 建立后的首条 JSON 消息（type=auth）传递，
// 不走 URL 查询串——查询串会落入反向代理访问日志。
func (h *Handler) SSHWebSocket() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			slog.Error("WebSocket upgrade 失败", "error", err)
			return
		}
		defer conn.Close()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stopWS := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stopWS()

		// 单帧上限：resize/auth 控制帧与终端粘贴均远小于 1MB，
		// 防止恶意超大帧整块读入内存（OOM 放大）
		conn.SetReadLimit(1 << 20)

		ww := &wsWriter{conn: conn}

		// 等待首条认证消息，10s 内未收到则断开
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		_, msg, err := conn.ReadMessage()
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\n未收到 SSH 认证消息: "+err.Error()+"\r\n"))
			return
		}
		_ = conn.SetReadDeadline(time.Time{})

		var auth struct {
			Type string `json:"type"`
			Host string `json:"host"`
			User string `json:"user"`
			Pass string `json:"pass"`
			Port int    `json:"port"`
		}
		if err := json.Unmarshal(msg, &auth); err != nil || auth.Type != "auth" || auth.Host == "" || auth.User == "" {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 认证消息无效\r\n"))
			return
		}
		host, user, pass := auth.Host, auth.User, auth.Pass
		pass, err = secret.Decrypt(pass)
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 密码不可用，请检查服务端加密密钥\r\n"))
			return
		}
		addr := sshAddr(host, auth.Port)

		sshConfig := &ssh.ClientConfig{
			User: user,
			Auth: []ssh.AuthMethod{
				ssh.Password(pass),
				ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
					answers := make([]string, len(questions))
					for i := range questions {
						answers[i] = pass
					}
					return answers, nil
				}),
			},
			HostKeyCallback: h.hostKeyCallback(),
			Timeout:         10 * time.Second,
		}

		type frame struct {
			kind int
			data []byte
		}
		frames := make(chan frame)
		readerDone := make(chan struct{})
		// 握手期间也读取关闭帧，浏览器断开即可取消 SSH 建连。
		go func() {
			defer close(readerDone)
			defer cancel()
			for {
				kind, data, err := conn.ReadMessage()
				if err != nil {
					return
				}
				select {
				case frames <- frame{kind, data}:
				case <-ctx.Done():
					return
				}
			}
		}()
		defer func() {
			cancel()
			_ = conn.Close()
			<-readerDone
		}()

		setupCtx, setupCancel := context.WithTimeout(ctx, 10*time.Second)
		defer setupCancel()
		client, err := remote.DialSSH(setupCtx, addr, sshConfig)
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 连接失败: "+err.Error()+"\r\n"))
			return
		}
		defer client.Close()
		stopClient := context.AfterFunc(ctx, func() { _ = client.Close() })
		defer stopClient()
		stopSetup := context.AfterFunc(setupCtx, func() { _ = client.Close() })
		defer stopSetup()

		session, err := client.NewSession()
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 会话创建失败: "+err.Error()+"\r\n"))
			return
		}

		modes := ssh.TerminalModes{
			ssh.ECHO:          1,
			ssh.TTY_OP_ISPEED: 14400,
			ssh.TTY_OP_OSPEED: 14400,
		}
		if err := session.RequestPty("xterm-256color", 24, 80, modes); err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nPTY 分配失败: "+err.Error()+"\r\n"))
			return
		}

		stdout, err := session.StdoutPipe()
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 管道初始化失败: "+err.Error()+"\r\n"))
			return
		}
		stderr, err := session.StderrPipe()
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 管道初始化失败: "+err.Error()+"\r\n"))
			return
		}
		stdin, err := session.StdinPipe()
		if err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nSSH 管道初始化失败: "+err.Error()+"\r\n"))
			return
		}

		if err := session.Shell(); err != nil {
			_ = ww.writeMessage(websocket.TextMessage, []byte("\r\nShell 启动失败: "+err.Error()+"\r\n"))
			return
		}

		if !stopSetup() || setupCtx.Err() != nil {
			return
		}
		setupCancel()
		_ = ww.writeMessage(websocket.TextMessage, []byte("\x1b[32mSSH 已连接 "+user+"@"+addr+"\x1b[0m\r\n"))

		// 会话凭据留存，stdin 每条消息复核：登出/改密轮换密钥后，
		// 已建立的终端连接立即失效（否则被窃 cookie 开出的终端在登出后仍存活）
		var cookieValue string
		if c, err := r.Cookie(navsession.CookieName); err == nil {
			cookieValue = c.Value
		}
		sessionValid := func() bool {
			if h.Secrets == nil {
				return true
			}
			return navsession.Verify(cookieValue, h.Secrets.Get(r.Context())) != ""
		}

		var wg sync.WaitGroup
		wg.Add(3)
		closeAll := func() {
			// 关整个 client（TCP）而非仅 session channel：远端不响应
			// channel-close 时 session.Wait() 也能解除阻塞
			cancel()
			_ = conn.Close()
			_ = client.Close()
			_ = session.Close()
		}

		// 会话撤销 ticker：登出/改密轮换密钥后 30s 内主动断开——
		// 包括 tail -f 这类只输出不输入的会话。关闭连接会让各泵的
		// Read/Write 以错误返回（不能用读超时续读，见上方 pump 注释）。
		done := make(chan struct{})
		defer close(done)
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					if !sessionValid() {
						slog.Info("SSH 会话已失效，断开连接", "addr", addr)
						_ = ww.writeMessage(websocket.TextMessage, []byte("\r\n会话已失效，连接关闭\r\n"))
						closeAll()
						return
					}
				}
			}
		}()

		// stdout → WebSocket
		go func() {
			defer wg.Done()
			buf := make([]byte, 4096)
			for {
				n, err := stdout.Read(buf)
				if n > 0 {
					if werr := ww.writeMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
						closeAll()
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()

		// stderr → WebSocket
		go func() {
			defer wg.Done()
			buf := make([]byte, 4096)
			for {
				n, err := stderr.Read(buf)
				if n > 0 {
					if werr := ww.writeMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
						closeAll()
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()

		// WebSocket → stdin。
		// 协议分帧：二进制帧 = 终端输入；文本帧 = 控制消息（resize）。
		// 这样用户粘贴恰好形如 resize JSON 的文本不会被误当控制命令吞掉。
		//
		// 注意：这里绝不能用 SetReadDeadline+超时续读做会话复核——
		// gorilla/websocket 规定读出错（含超时）后连接读状态已损坏，
		// 继续读 1000 次会 panic("repeated read on failed websocket
		// connection")，且发生在 pump goroutine，recovery 中间件救不了
		// （历史 Critical bug）。会话撤销由下方 ticker goroutine 主动
		// 关闭连接实现（关闭会让 ReadMessage 以正常错误返回）。
		go func() {
			defer wg.Done()
			for {
				var input frame
				select {
				case input = <-frames:
				case <-ctx.Done():
					closeAll()
					return
				}
				msgType, msg := input.kind, input.data
				if !sessionValid() {
					_ = ww.writeMessage(websocket.TextMessage, []byte("\r\n会话已失效，连接关闭\r\n"))
					closeAll()
					return
				}
				if msgType == websocket.BinaryMessage {
					if _, err := stdin.Write(msg); err != nil {
						closeAll()
						return
					}
					continue
				}
				var resize struct {
					Type   string `json:"type"`
					Cols   int    `json:"cols"`
					Rows   int    `json:"rows"`
					Width  int    `json:"width"`
					Height int    `json:"height"`
				}
				if json.Unmarshal(msg, &resize) == nil && resize.Type == "resize" {
					cols, rows := resize.Cols, resize.Rows
					if cols == 0 {
						cols = resize.Width
					}
					if rows == 0 {
						rows = resize.Height
					}
					if cols > 0 && rows > 0 {
						_ = session.WindowChange(rows, cols)
					}
				}
				// 其他文本帧忽略
			}
		}()

		_ = session.Wait()
		// 先关闭 TCP，再等待泵退出，避免 channel-close 或写阻塞拖住清理。
		closeAll()
		wg.Wait()
	}
}

// sshAddr 拼出 SSH 拨号地址，WS 终端与 /ssh/exec 共用：兼容 host 已带端口、裸 IPv6 或完整 URL，
// 只在没带端口时补上 port（0 视为 22）。直接拼接会把 "ip:2222" 变成 "ip:2222:22"、裸 IPv6 连错主机。
func sshAddr(host string, port int) string {
	if port == 0 {
		port = 22
	}
	addr := host
	if u, err := parseSSHHost(host); err == nil {
		addr = u
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, strconv.Itoa(port))
	}
	return addr
}

// parseSSHHost 从可能的 URL 或 host:port 中提取主机名
func parseSSHHost(raw string) (string, error) {
	// 已经是 host 或 host:port
	i := strings.Index(raw, "://")
	if i < 0 {
		return raw, nil
	}
	// http(s)://host:port/path → 取 host:port 部分
	rest := raw[i+3:]
	if j := strings.IndexAny(rest, "/#"); j >= 0 {
		rest = rest[:j]
	}
	return rest, nil
}

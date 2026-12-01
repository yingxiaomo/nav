package tgbot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// BotConfig TG 机器人配置
type BotConfig struct {
	Token    string `json:"token"`
	ChatID   string `json:"chat_id,omitempty"`
	ProxyURL string `json:"proxy_url,omitempty"` // 代理地址，如 http://192.168.0.1:7890
}

// Bot TG 机器人实例
type Bot struct {
	cfg      BotConfig
	client   *http.Client
	cmd      CommandHandler
	offset   int
	username string // getMe 成功后缓存，用于识别群聊里的 /cmd@用户名
	mu       sync.Mutex
	stopCh   chan struct{}
}

// CommandHandler 处理 /command。chatID 用于回消息与白名单，
// userID 为实际发起人（私聊两者相同；群聊不同，用于发起人绑定）
type CommandHandler interface {
	HandleTG(chatID, userID string, seq uint64, cmd string, args []string) string
}

// KeyboardResponder 可选接口：回复需要携带 inline keyboard（/ask 确认按钮）。
// userID 为消息发起人（区别于 chatID：群聊场景两者不同），用于把待确认
// 动作绑定到发起人。seq 为按 Telegram 顺序的 update 序号（乱序防护）。
// ok=false 时 Bot 回退到普通 HandleTG 路径。
type KeyboardResponder interface {
	HandleTGKeyboard(chatID, userID string, seq uint64, cmd string, args []string) (text string, buttons []InlineButton, ok bool)
}

// CallbackHandler 可选接口：处理 inline keyboard 回调
// （Bot 负责校验 chat 白名单，实现方负责校验发起人与动作本身）。
// clearKeyboard=false 表示按钮仍在使用中（如非发起人的点击被拒绝），
// Bot 不得移除发起人正在使用的确认按钮。
type CallbackHandler interface {
	HandleCallback(chatID, userID, data string) (text string, clearKeyboard bool)
}

// InlineButton inline keyboard 按钮
type InlineButton struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

// NewBot 创建机器人
func NewBot(cfg BotConfig) *Bot {
	transport := &http.Transport{}
	if cfg.ProxyURL != "" {
		if proxyURL, err := url.Parse(cfg.ProxyURL); err == nil {
			transport.Proxy = http.ProxyURL(proxyURL)
		}
	}
	return &Bot{
		cfg: cfg,
		// 长轮询服务器侧超时为 10s，client 超时必须留出余量，
		// 否则无更新时每次都恰好撞上 client 超时 + 3s 退避
		client: &http.Client{Timeout: 20 * time.Second, Transport: transport},
		stopCh: make(chan struct{}),
	}
}

func (b *Bot) apiURL(method string) string {
	return fmt.Sprintf("https://api.telegram.org/bot%s/%s", b.cfg.Token, method)
}

// sanitizeErr 剥离网络错误里的 Bot Token：*url.Error 会携带完整请求 URL，
// DNS/TLS/代理连接失败时 Token 可能随 err 进入容器日志——拿到 Token
// 即可接管整个 Bot。
func (b *Bot) sanitizeErr(err error) string {
	if err == nil {
		return ""
	}
	if b.cfg.Token == "" {
		return err.Error()
	}
	return strings.ReplaceAll(err.Error(), b.cfg.Token, "****")
}

// SendMessage 发送消息（超长自动截断到 Telegram 4096 字符上限内）。
// 不使用 parse_mode=HTML：回复内容含用户数据/AI 输出/容器名等，
// 用 HTML 模式既是注入面（恶意命名的容器可伪造排版）也容易因未转义字符发送失败。
func (b *Bot) SendMessage(chatID, text string) {
	if runes := []rune(text); len(runes) > 4000 {
		text = string(runes[:4000]) + "\n…（消息过长已截断）"
	}
	payload, _ := json.Marshal(map[string]string{"chat_id": chatID, "text": text})
	b.postAPI("sendMessage", payload)
}

// SendMessageWithKeyboard 发送带 inline keyboard 的消息。
// 按钮发送失败时降级为纯文本 + 提示（否则提议已注册而按钮从未送达，
// 用户看不到按钮、旧提议也已失效——状态死锁）。
// buttons 为空时退化为普通消息。
func (b *Bot) SendMessageWithKeyboard(chatID, text string, buttons []InlineButton) {
	if len(buttons) == 0 {
		b.SendMessage(chatID, text)
		return
	}
	if runes := []rune(text); len(runes) > 4000 {
		text = string(runes[:4000]) + "\n…（消息过长已截断）"
	}
	payload, _ := json.Marshal(map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"reply_markup": map[string]any{"inline_keyboard": [][]InlineButton{buttons}},
	})
	if err := b.postAPI("sendMessage", payload); err != nil {
		slog.Warn("按钮消息发送失败，降级纯文本", "error", b.sanitizeErr(err))
		b.SendMessage(chatID, text+"\n\n（按钮发送失败，请发送 /cancel 取消本次操作）")
	}
}

// AnswerCallback 应答 callback query（消除客户端转圈，并可弹提示）
func (b *Bot) AnswerCallback(callbackID, text string) {
	payload, _ := json.Marshal(map[string]string{"callback_query_id": callbackID, "text": text})
	b.postAPI("answerCallbackQuery", payload)
}

// ClearKeyboard 移除消息上的 inline keyboard（确认后防重复点击）
func (b *Bot) ClearKeyboard(chatID string, messageID int) {
	payload, _ := json.Marshal(map[string]any{
		"chat_id": chatID, "message_id": messageID,
		"reply_markup": map[string]any{"inline_keyboard": [][]InlineButton{}},
	})
	b.postAPI("editMessageReplyMarkup", payload)
}

func (b *Bot) postAPI(method string, payload []byte) error {
	resp, err := b.client.Post(b.apiURL(method), "application/json", bytes.NewReader(payload))
	if err != nil {
		slog.Warn("TG 发送失败", "method", method, "error", b.sanitizeErr(err))
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body.Close()
	// 非 2xx 说明消息没有送达（如按钮消息失败）——不能当成功静默吞掉
	if resp.StatusCode != http.StatusOK {
		slog.Warn("TG API 非 2xx", "method", method, "status", resp.StatusCode,
			"body", strings.TrimSpace(string(body)))
		return fmt.Errorf("telegram api %d", resp.StatusCode)
	}
	return nil
}

// Start 开始长轮询消息
func (b *Bot) Start(handler CommandHandler) {
	b.cmd = handler
	slog.Info("TG 机器人已启动")
	// 注册命令菜单最长要等满 client 超时：Telegram 不可达时不能拖住 HTTP 服务启动
	go b.registerCommands()
	go b.pollLoop()
}

func (b *Bot) registerCommands() {
	cmds := []map[string]string{
		{"command": "ai", "description": "AI 对话"},
		{"command": "ask", "description": "AI 诊断内网，可提议命令（需确认）"},
		{"command": "status", "description": "查看监控状态"},
		{"command": "wake", "description": "WOL 唤醒"},
		{"command": "docker", "description": "Docker 管理"},
		{"command": "device", "description": "远程设备"},
		{"command": "organize", "description": "AI 整理书签"},
		{"command": "uptime", "description": "运行时间"},
		{"command": "cancel", "description": "取消待确认的操作"},
		{"command": "help", "description": "帮助"},
	}
	payload, _ := json.Marshal(map[string]any{"commands": cmds})
	_ = b.postAPI("setMyCommands", payload) // 失败已由 postAPI 记录，命令菜单只影响客户端提示
}

// botUsername 返回本 Bot 的用户名（getMe 成功后缓存）。取不到时返回 ""，
// 调用方据此忽略带 @ 后缀的命令（无法确认是发给自己的，走安全的一侧）。
func (b *Bot) botUsername() string {
	b.mu.Lock()
	name := b.username
	b.mu.Unlock()
	if name != "" {
		return name
	}
	resp, err := b.client.Get(b.apiURL("getMe"))
	if err != nil {
		slog.Warn("TG getMe 失败", "error", b.sanitizeErr(err))
		return ""
	}
	defer resp.Body.Close()
	var result struct {
		OK     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || !result.OK {
		return ""
	}
	b.mu.Lock()
	b.username = result.Result.Username
	b.mu.Unlock()
	return result.Result.Username
}

func (b *Bot) Stop() {
	close(b.stopCh)
}

// isAuthorized 校验消息来源 chat_id 是否在配置的白名单内。
// cfg.ChatID 支持逗号分隔的多个 ID；未配置时拒绝所有命令（安全默认）。
func (b *Bot) isAuthorized(chatID string) bool {
	allow := strings.TrimSpace(b.cfg.ChatID)
	if allow == "" {
		return false
	}
	for _, id := range strings.Split(allow, ",") {
		if strings.TrimSpace(id) == chatID {
			return true
		}
	}
	return false
}

// 轮询失败后的指数退避区间
const (
	pollRetryMin = 3 * time.Second
	pollRetryMax = time.Minute
)

func (b *Bot) pollLoop() {
	// 并发上限是全局的：若在每轮 getUpdates 循环内创建，
	// 长任务跨批次存活时总并发会持续超过上限（历史 bug）
	sem := make(chan struct{}, 8)
	// update 序号：在分发 goroutine 之前生成（保证与 Telegram 顺序一致），
	// 用于 /ask 乱序防护——时间戳在并发 goroutine 里不可靠
	updateSeq := uint64(0)
	backoff := pollRetryMin
	for {
		select {
		case <-b.stopCh:
			return
		default:
		}

		updates, err := b.getUpdates()
		if err != nil {
			// 用 Warn：Token 错误（401）、webhook 或另一实例在轮询（409）时 Bot 永久收不到消息，
			// Debug 级在默认日志下看不到；指数退避，避免持续失败时刷屏
			slog.Warn("TG 轮询失败", "error", b.sanitizeErr(err), "retry_in", backoff)
			select {
			case <-b.stopCh:
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, pollRetryMax)
			continue
		}
		backoff = pollRetryMin

		for _, u := range updates {
			b.mu.Lock()
			b.offset = u.ID + 1
			b.mu.Unlock()

			// 每条 update 独立 goroutine 处理（带 panic 兜底 + 并发上限）：
			// /ask 的 LLM 调用与 SSH 执行最长 30s，同步处理会阻塞整个 pollLoop；
			// 信号量限制并发，防止大量 /ask 放大 LLM 费用与资源消耗
			u := u
			updateSeq++
			seq := updateSeq
			sem <- struct{}{}
			go func() {
				defer func() {
					<-sem
					if r := recover(); r != nil {
						slog.Error("TG update 处理 panic", "panic", r, "update", u.ID)
					}
				}()
				b.processUpdate(u, seq)
			}()
		}

		time.Sleep(1 * time.Second)
	}
}

// processUpdate 处理单条 update（消息命令或 inline keyboard 回调）。
// seq 为按 Telegram 顺序分发的序号，供 /ask 乱序防护使用。
func (b *Bot) processUpdate(u tgUpdate, seq uint64) {
	// inline keyboard 回调（/ask 确认执行）
	if u.CallbackQuery != nil {
		b.handleCallbackQuery(u.CallbackQuery)
		return
	}

	if u.Message == nil || u.Message.Text == "" {
		return
	}

	fromID := fmt.Sprintf("%d", u.Message.From.ID)
	if u.Message.Chat != nil {
		fromID = fmt.Sprintf("%d", u.Message.Chat.ID)
	}
	// 发起人 ID（区别于 chatID：私聊两者相同，群聊不同）
	userID := fmt.Sprintf("%d", u.Message.From.ID)

	// 仅处理授权 chat_id 的命令：机器人可对内网设备执行 SSH / Docker
	// 操作，未授权来源必须拒绝（否则任何 Telegram 用户都能远程控制）。
	if !b.isAuthorized(fromID) {
		slog.Warn("TG 未授权来源，已忽略", "from", fromID)
		return
	}

	// 群聊授权模型：白名单是 chat 级的，群内所有成员都能发消息——
	// 状态变更/敏感命令（SSH/Docker/WOL/LLM 消耗）仅限私聊，
	// 防群成员绕过 /ask 的白名单+人工确认直接执行。
	// /status /uptime /ask /help 等只读或绑定发起人的命令不受限。
	isGroup := u.Message.Chat != nil && u.Message.From.ID != u.Message.Chat.ID

	text := strings.TrimSpace(u.Message.Text)
	if !strings.HasPrefix(text, "/") {
		return
	}

	parts := strings.Fields(text)
	cmd := parts[0]
	args := parts[1:]

	// 群里点命令菜单会发 /cmd@BotName：必须在下面的私聊限制之前剥掉后缀，
	// 否则受限命令带上后缀即可绕过限制；后缀指向其它 Bot 时不处理
	if at := strings.IndexByte(cmd, '@'); at >= 0 {
		name := b.botUsername()
		if name == "" || !strings.EqualFold(cmd[at+1:], name) {
			return
		}
		cmd = cmd[:at]
	}

	if isGroup {
		switch cmd {
		case "/docker", "/device", "/wake", "/ai", "/organize":
			// /organize 会批量改写书签数据库并消耗 LLM 配额，同样仅限私聊
			b.SendMessage(fromID, "该命令仅支持私聊使用（安全限制）")
			return
		}
	}

	slog.Info("TG 命令", "from", fromID, "user", userID, "cmd", cmd)

	// /ask 等需要携带确认按钮的命令走 keyboard 路径
	if kr, ok := b.cmd.(KeyboardResponder); ok {
		if resp, buttons, has := kr.HandleTGKeyboard(fromID, userID, seq, cmd, args); has {
			b.SendMessageWithKeyboard(fromID, resp, buttons)
			return
		}
	}

	resp := b.cmd.HandleTG(fromID, userID, seq, cmd, args)
	b.SendMessage(fromID, resp)
}

// handleCallbackQuery 处理 /ask 的确认/取消按钮：
// 与命令相同，先过 chat 白名单，再交给 handler 校验发起人与动作。
// clearKeyboard 仅在按钮已"作废/消费"时为 true——非发起人的点击
// 不得清掉发起人还在使用的按钮。
func (b *Bot) handleCallbackQuery(cb *tgCallbackQuery) {
	if cb.Message == nil || cb.Message.Chat == nil {
		b.AnswerCallback(cb.ID, "无效的确认")
		return
	}
	chatID := fmt.Sprintf("%d", cb.Message.Chat.ID)
	if !b.isAuthorized(chatID) {
		slog.Warn("TG 未授权回调，已忽略", "from", chatID)
		b.AnswerCallback(cb.ID, "未授权")
		return
	}
	ch, ok := b.cmd.(CallbackHandler)
	if !ok {
		b.AnswerCallback(cb.ID, "不支持")
		return
	}

	userID := fmt.Sprintf("%d", cb.From.ID)
	resp, clear := ch.HandleCallback(chatID, userID, cb.Data)
	if resp != "" {
		b.SendMessage(chatID, resp)
	}
	b.AnswerCallback(cb.ID, "")
	if clear {
		b.ClearKeyboard(chatID, cb.Message.ID)
	}
}

type tgUpdate struct {
	ID      int `json:"update_id"`
	Message *struct {
		Text string `json:"text"`
		From struct {
			ID int `json:"id"`
		} `json:"from"`
		Chat *struct {
			ID int `json:"id"`
		} `json:"chat"`
	} `json:"message"`
	CallbackQuery *tgCallbackQuery `json:"callback_query"`
}

type tgCallbackQuery struct {
	ID   string `json:"id"`
	Data string `json:"data"`
	From struct {
		ID int `json:"id"`
	} `json:"from"`
	Message *struct {
		ID   int `json:"message_id"`
		Chat *struct {
			ID int `json:"id"`
		} `json:"chat"`
	} `json:"message"`
}

func (b *Bot) getUpdates() ([]tgUpdate, error) {
	b.mu.Lock()
	off := b.offset
	b.mu.Unlock()

	url := fmt.Sprintf("%s?offset=%d&timeout=10", b.apiURL("getUpdates"), off)
	resp, err := b.client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		OK          bool       `json:"ok"`
		Updates     []tgUpdate `json:"result"`
		ErrorCode   int        `json:"error_code"`
		Description string     `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("telegram 响应解析失败（HTTP %d）: %w", resp.StatusCode, err)
	}
	if !result.OK {
		return nil, fmt.Errorf("telegram api %d: %s", result.ErrorCode, result.Description)
	}
	return result.Updates, nil
}

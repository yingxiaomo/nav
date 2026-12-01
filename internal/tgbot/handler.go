package tgbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/YingXiaoMo/nav/internal/db/queries"
	"github.com/YingXiaoMo/nav/internal/model"
	"github.com/YingXiaoMo/nav/internal/remote"
	"github.com/YingXiaoMo/nav/internal/service"
)

type DeviceManager = remote.Manager

type CmdHandler struct {
	Health  *service.HealthChecker
	Docker  *service.DockerService
	Devices *DeviceManager
	LLM     LLMConfig
	DB      *sql.DB

	// /ask（AI 诊断 + 提议命令确认执行）的运行时状态
	aiops aiopsState
}

// HandleTG /command 入口
func (h *CmdHandler) HandleTG(fromID, userID string, seq uint64, cmd string, args []string) string {
	switch cmd {
	case "/start", "/help":
		return "Nav Bot\n/ai [消息] - AI 对话\n/ask [问题] - AI 诊断内网（可提议命令，需确认）\n/status - 监控状态\n/wake - WOL 唤醒\n/docker - Docker 管理\n/device - 远程设备\n/organize - AI 整理书签\n/uptime - 运行时间\n/cancel - 取消待确认的操作\n/help - 帮助"
	case "/status":
		return h.handleStatus(args)
	case "/wake":
		return h.handleWake(args)
	case "/docker":
		return h.handleDocker(args)
	case "/organize":
		return h.handleOrganize()
	case "/device":
		return h.handleDevice(args)
	case "/ai":
		return h.handleAI(fromID, args)
	case "/ask":
		// 兜底路径（KeyboardResponder 始终可用，生产不会走到这里）：
		// 无发起人信息时以 chatID 兼作发起人
		text, _ := h.handleAsk(fromID, fromID, seq, args)
		return text
	case "/cancel":
		// 绑定发起人：群聊中其他成员不得取消别人的提议
		if h.aiops.takePendingForUser(fromID, userID, "") == nil {
			return "当前没有可取消的待确认操作"
		}
		return "已取消待确认的操作"
	case "/uptime":
		// 非 Linux 平台 sysinfo 用 -1 表示不支持
		if up := service.GetSystemInfo().Uptime; up >= 0 {
			return fmt.Sprintf("运行 %d 秒", up)
		}
		return "运行时间不可用（当前平台不支持采集）"
	default:
		return "未知命令，发送 /help 查看"
	}
}

// HandleTGKeyboard 可选接口（KeyboardResponder）：/ask 需要携带确认按钮。
// userID 为发起人（群聊场景与 chatID 不同），待确认动作与其绑定。
// 确认 token 编入按钮的 callback_data（"askrun:<token>"），旧提议的按钮
// 因 token 不匹配自动失效。返回 ok=false 时 Bot 回退到普通 HandleTG 路径。
func (h *CmdHandler) HandleTGKeyboard(chatID, userID string, seq uint64, cmd string, args []string) (text string, buttons []InlineButton, ok bool) {
	if cmd != "/ask" {
		return "", nil, false
	}
	text, token := h.handleAsk(chatID, userID, seq, args)
	if token == "" {
		return text, nil, true
	}
	return text, []InlineButton{
		{Text: "✅ 执行", Data: cbConfirm + ":" + token},
		{Text: "❌ 取消", Data: cbCancel + ":" + token},
	}, true
}

func (h *CmdHandler) handleAI(fromID string, args []string) string {
	if h.LLM.APIKey == "" {
		return "AI 未配置，请在设置中填写 API Key"
	}
	text := strings.Join(args, " ")
	if text == "" {
		return "用法: /ai 你想说的话"
	}
	resp := callLLM(h.LLM, fromID, text)
	return resp
}

func (h *CmdHandler) handleStatus(args []string) string {
	if h.Health == nil {
		return "健康检查未启动"
	}
	targets := h.Health.GetTargets()
	if len(targets) == 0 {
		return "暂无监控目标"
	}
	if len(args) > 0 {
		name := strings.Join(args, " ")
		for _, t := range targets {
			if strings.Contains(t.Name, name) || strings.Contains(t.URL, name) {
				results := h.Health.GetResults()
				for _, r := range results {
					if r.ID == t.ID {
						icon := map[string]string{"ok": "✅", "error": "⚠️", "timeout": "❌"}[r.Status]
						lat := ""
						if r.Latency != nil {
							lat = fmt.Sprintf("%dms", *r.Latency)
						}
						return fmt.Sprintf("%s %s - %s 延迟:%s", icon, t.Name, r.Status, lat)
					}
				}
			}
		}
		return "未找到匹配的目标"
	}
	var b strings.Builder
	b.WriteString("监控状态\n")
	for _, t := range targets {
		results := h.Health.GetResults()
		for _, r := range results {
			if r.ID == t.ID {
				icon := map[string]string{"ok": "✅", "error": "⚠️", "timeout": "❌"}[r.Status]
				lat := "-"
				if r.Latency != nil {
					lat = fmt.Sprintf("%dms", *r.Latency)
				}
				b.WriteString(fmt.Sprintf("\n%s %s (%s)", icon, t.Name, lat))
				break
			}
		}
	}
	return b.String()
}

func (h *CmdHandler) handleWake(args []string) string {
	if len(args) == 0 {
		return "用法: /wake [名称]"
	}
	name := strings.Join(args, " ")
	for _, t := range h.Health.GetTargets() {
		if strings.Contains(t.Name, name) || strings.Contains(t.URL, name) {
			if t.MAC == "" {
				return fmt.Sprintf("%s 未配置 MAC", t.Name)
			}
			if err := service.WakeOnLAN(t.MAC); err != nil {
				return fmt.Sprintf("唤醒失败: %v", err)
			}
			return fmt.Sprintf("已发送 WOL 到 %s", t.Name)
		}
	}
	return "未找到匹配目标"
}

func (h *CmdHandler) handleDocker(args []string) string {
	if h.Docker == nil {
		return "Docker 不可用"
	}
	if len(args) == 0 {
		return "用法: /docker ps|start|stop|restart [name]"
	}
	switch args[0] {
	case "ps":
		containers, err := h.Docker.ListContainers(context.Background())
		if err != nil {
			return fmt.Sprintf("获取失败: %v", err)
		}
		if len(containers) == 0 {
			return "无容器"
		}
		var b strings.Builder
		b.WriteString("容器\n")
		for _, c := range containers {
			icon := map[string]string{"running": "🟢", "exited": "🔴", "paused": "🟡"}[c.State]
			b.WriteString(fmt.Sprintf("\n%s %s - %s", icon, c.Name, c.State))
		}
		return b.String()
	case "start", "stop", "restart":
		if len(args) < 2 {
			return fmt.Sprintf("用法: /docker %s [名称]", args[0])
		}
		name, ctx := args[1], context.Background()
		var err error
		switch args[0] {
		case "start":
			err = h.Docker.StartContainer(ctx, name)
		case "stop":
			err = h.Docker.StopContainer(ctx, name)
		case "restart":
			err = h.Docker.RestartContainer(ctx, name)
		}
		if err != nil {
			return fmt.Sprintf("失败: %v", err)
		}
		return fmt.Sprintf("%s %s 成功", args[0], name)
	default:
		return "未知 docker 命令"
	}
}

func (h *CmdHandler) handleOrganize() string {
	if h.DB == nil || h.LLM.APIKey == "" {
		return "需要 AI Key"
	}
	rows, err := h.DB.Query("SELECT id, title, url, COALESCE(icon,'') FROM bookmarks")
	if err != nil {
		return "读取书签失败"
	}
	type bk struct{ id, title, url, icon string }
	var bks []bk
	for rows.Next() {
		var b bk
		if err := rows.Scan(&b.id, &b.title, &b.url, &b.icon); err == nil {
			bks = append(bks, b)
		}
	}
	rows.Close()
	if len(bks) == 0 {
		return "暂无书签"
	}
	var sb strings.Builder
	// 只让模型返回序号：逐条复述标题和 URL 时，几十条书签就会撑爆输出上限被截断
	sb.WriteString(`把下面的书签归入合适的分类。只返回 JSON 数组，不要解释，格式：[{"category":"分类名","items":[序号,...]}]。只能使用下面列出的序号，每个序号最多出现一次。`)
	for i, b := range bks {
		sb.WriteString(fmt.Sprintf("\n%d. %s - %s", i+1, b.title, b.url))
	}
	resp, err := chatOnce(h.LLM, "你是书签整理助手，只输出符合要求的 JSON。", sb.String(), min(4000, 500+10*len(bks)))
	if err != nil {
		return "AI 失败: " + err.Error()
	}
	var cats []struct {
		Category string        `json:"category"`
		Items    []json.Number `json:"items"` // 兼容模型把序号写成字符串
	}
	if err := json.Unmarshal([]byte(stripCodeFence(resp)), &cats); err != nil {
		return "AI 格式有误:\n" + resp
	}
	used := make(map[int]bool)
	var result strings.Builder
	result.WriteString("整理完成：")
	for _, cat := range cats {
		if cat.Category == "" || len(cat.Items) == 0 {
			continue
		}
		catID := model.NewID()
		now := model.Now()
		var existing string
		err := h.DB.QueryRow("SELECT id FROM categories WHERE title=?", cat.Category).Scan(&existing)
		switch err {
		case nil:
			catID = existing
		case sql.ErrNoRows:
			if _, err := h.DB.Exec("INSERT INTO categories (id,title,icon,\"order\",created_at) VALUES (?,?,?,?,?)", catID, cat.Category, "Folder", 0, now); err != nil {
				return "创建分类失败"
			}
		default:
			return "读取分类失败"
		}
		matched := 0
		for _, item := range cat.Items {
			n, err := item.Int64()
			if err != nil || n < 1 || n > int64(len(bks)) || used[int(n)] {
				continue
			}
			used[int(n)] = true
			current, err := queries.GetBookmark(context.Background(), h.DB, bks[n-1].id)
			if err != nil {
				return "读取书签失败"
			}
			if current == nil {
				continue
			}
			if current.CategoryID == catID {
				matched++
				continue
			}
			_, err = queries.UpdateBookmark(context.Background(), h.DB, current.ID, model.BookmarkInput{
				CategoryID: catID, Title: current.Title, URL: current.URL, Icon: current.Icon,
				Description: current.Description, Order: current.Order, ParentID: current.ParentID,
				IsFolder: current.IsFolder == 1,
			})
			if err == nil {
				matched++
			} else if !errors.Is(err, queries.ErrBookmarkHasChildren) {
				return "更新书签失败"
			}
		}

		result.WriteString(fmt.Sprintf("\n %s (%d个)", cat.Category, matched))
	}
	return result.String()
}

func (h *CmdHandler) handleDevice(args []string) string {
	if h.Devices == nil {
		return "设备管理未启用"
	}
	if len(args) == 0 {
		return h.Devices.FormatList()
	}
	switch args[0] {
	case "ssh":
		if len(args) < 3 {
			return "用法: /device ssh [名] [命令]"
		}
		out, err := h.Devices.Exec(args[1], strings.Join(args[2:], " "))
		if err != nil {
			return fmt.Sprintf("失败: %v", err)
		}
		return fmt.Sprintf("$ %s\n%s", strings.Join(args[2:], " "), out)
	case "ping":
		if len(args) < 2 {
			return "用法: /device ping [名]"
		}
		out, err := h.Devices.Exec(args[1], "echo pong")
		if err != nil {
			return fmt.Sprintf("不可达: %v", err)
		}
		return fmt.Sprintf("可达: %s", out)
	default:
		return h.Devices.FormatList()
	}
}

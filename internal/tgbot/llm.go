package tgbot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

var chatHistory struct {
	sync.Mutex
	data     map[string][]chatMessage
	lastSeen map[string]time.Time
}

var chatHistoryInit sync.Once

func initHistory() {
	chatHistoryInit.Do(func() {
		chatHistory.data = make(map[string][]chatMessage)
		chatHistory.lastSeen = make(map[string]time.Time)
	})
}

// StartHistoryCleanup 定期清理超过 1 小时未活跃的聊天历史
func StartHistoryCleanup(ctx context.Context) {
	initHistory()
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				chatHistory.Lock()
				now := time.Now()
				for uid, last := range chatHistory.lastSeen {
					if now.Sub(last) > time.Hour {
						delete(chatHistory.data, uid)
						delete(chatHistory.lastSeen, uid)
					}
				}
				chatHistory.Unlock()
			case <-ctx.Done():
				return
			}
		}
	}()
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

// CallLLM 单次问答（无上下文，供网页端快速问答使用）
func CallLLM(cfg LLMConfig, prompt string) (string, error) {
	return CallLLMWithSystem(cfg, "你是 Nav 导航面板内置的智能助手，用简洁的中文回答用户问题。", prompt)
}

// CallLLMWithSystem 单次调用，system 参数承载安全策略/角色规则。
// 安全规则必须走 system message 与用户内容分层：拼进 user message 时，
// 状态快照/用户问题/容器名里的注入文本与安全规则处于同一指令层级。
func CallLLMWithSystem(cfg LLMConfig, system, prompt string) (string, error) {
	return chatOnce(cfg, system, prompt, 1000)
}

// chatOnce 单次 chat/completions 调用；maxTokens 由调用方按预期输出规模决定
func chatOnce(cfg LLMConfig, system, prompt string, maxTokens int) (string, error) {
	if cfg.APIKey == "" {
		return "", fmt.Errorf("AI 未配置")
	}
	cfg = cfg.withDefaults()
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	msgs := []chatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: prompt},
	}
	body := chatRequest{Model: cfg.Model, Messages: msgs, MaxTokens: maxTokens}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("返回 %d", resp.StatusCode)
	}
	var result chatResponse
	json.NewDecoder(resp.Body).Decode(&result)
	if len(result.Choices) == 0 {
		return "", fmt.Errorf("AI 返回为空")
	}
	return strings.TrimSpace(result.Choices[0].Message.Content), nil
}

func callLLM(cfg LLMConfig, uid, text string) string {
	if cfg.APIKey == "" {
		return "AI 未配置"
	}
	cfg = cfg.withDefaults()
	baseURL := strings.TrimRight(cfg.BaseURL, "/")

	initHistory()
	chatHistory.Lock()
	history := chatHistory.data[uid]
	chatHistory.Unlock()

	sysPrompt := "你是一个智能家居助手，可以用中文聊天。如需执行命令，在回复中另起一行以 / 开头写命令。可用命令：/status /wake /docker /device /organize"

	msgs := []chatMessage{{Role: "system", Content: sysPrompt}}
	msgs = append(msgs, history...)
	msgs = append(msgs, chatMessage{Role: "user", Content: text})

	if len(msgs) > 14 {
		msgs = append([]chatMessage{msgs[0]}, msgs[len(msgs)-12:]...)
	}

	body := chatRequest{Model: cfg.Model, Messages: msgs, MaxTokens: 600}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "请求失败: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "AI 请求失败: " + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Sprintf("AI 返回 %d", resp.StatusCode)
	}

	var result chatResponse
	json.NewDecoder(resp.Body).Decode(&result)
	if len(result.Choices) == 0 {
		return "AI 返回为空"
	}

	reply := strings.TrimSpace(result.Choices[0].Message.Content)

	chatHistory.Lock()
	chatHistory.data[uid] = append(chatHistory.data[uid],
		chatMessage{Role: "user", Content: text},
		chatMessage{Role: "assistant", Content: reply})
	chatHistory.lastSeen[uid] = time.Now()
	if len(chatHistory.data[uid]) > 40 {
		chatHistory.data[uid] = chatHistory.data[uid][len(chatHistory.data[uid])-40:]
	}
	chatHistory.Unlock()

	return reply
}

// LLMConfig AI 配置
type LLMConfig struct {
	APIKey  string `json:"api_key"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
}

var defaultLLMConfig = LLMConfig{
	BaseURL: "https://api.openai.com/v1",
	Model:   "gpt-4o-mini",
}

// withDefaults 补齐未配置的 BaseURL/Model：网页端 loadLLMConfig 会补，
// Bot 直接用启动时读到的配置，清空"API 地址"后请求会发往相对路径而失败
func (c LLMConfig) withDefaults() LLMConfig {
	if c.BaseURL == "" {
		c.BaseURL = defaultLLMConfig.BaseURL
	}
	if c.Model == "" {
		c.Model = defaultLLMConfig.Model
	}
	return c
}

// stripCodeFence 去掉模型常给 JSON 套上的 ```json … ``` 围栏
func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
}

// CallLLMWithContext 带上下文的 AI 对话（导出包装 callLLM）
func CallLLMWithContext(cfg LLMConfig, uid, text string) string {
	return callLLM(cfg, uid, text)
}

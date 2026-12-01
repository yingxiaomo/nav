package tgbot

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type recordingHandler struct {
	mu   sync.Mutex
	cmds []string
}

func (h *recordingHandler) HandleTG(_, _ string, _ uint64, cmd string, _ []string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cmds = append(h.cmds, cmd)
	return "ok"
}

// 群聊里的 /cmd@Bot 后缀必须先剥掉再做私聊限制，指向其它 Bot 或无法确认用户名时忽略
func TestProcessUpdateBotUsernameSuffix(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		getMeOK    bool
		wantCmd    string // 期望交给 handler 的命令，"" 表示不应调用
		wantReply  string // 期望 Bot 回复里包含的文字，"" 表示不应回复
	}{
		{"own suffix reaches handler", "/status@navbot", true, "/status", "ok"},
		{"suffix cannot bypass private-only", "/docker@NavBot ps", true, "", "仅支持私聊"},
		{"other bot ignored", "/status@OtherBot", true, "", ""},
		{"unknown own name ignored", "/status@NavBot", false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var replies []string
			b := NewBot(BotConfig{Token: "tok", ChatID: "-100"})
			b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				body := `{"ok":true,"result":{}}`
				switch {
				case strings.HasSuffix(r.URL.Path, "/getMe"):
					body = `{"ok":true,"result":{"username":"NavBot"}}`
					if !tc.getMeOK {
						body = `{"ok":false,"error_code":401,"description":"Unauthorized"}`
					}
				case strings.HasSuffix(r.URL.Path, "/sendMessage"):
					var msg struct{ Text string }
					_ = json.NewDecoder(r.Body).Decode(&msg)
					mu.Lock()
					replies = append(replies, msg.Text)
					mu.Unlock()
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
			})
			h := &recordingHandler{}
			b.cmd = h

			var u tgUpdate
			raw := `{"update_id":1,"message":{"text":` + mustJSON(t, tc.text) + `,"from":{"id":42},"chat":{"id":-100}}}`
			if err := json.Unmarshal([]byte(raw), &u); err != nil {
				t.Fatal(err)
			}
			b.processUpdate(u, 1)

			if got := strings.Join(h.cmds, ","); got != tc.wantCmd {
				t.Errorf("handler cmds = %q, want %q", got, tc.wantCmd)
			}
			got := strings.Join(replies, "\n")
			if (tc.wantReply == "") != (got == "") || !strings.Contains(got, tc.wantReply) {
				t.Errorf("replies = %q, want containing %q", got, tc.wantReply)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

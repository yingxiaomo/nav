package remote

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/YingXiaoMo/nav/internal/secret"
)

type recordExec struct{ calls []string }

func (e *recordExec) ExecSSH(host, username, password, cmd string) (string, error) {
	e.calls = append(e.calls, password)
	return "ok", nil
}

// 解密失败不能把密文当密码去登录，执行时要明确报错；列表提示要与 /device 实际支持的 ssh 语法一致。
func TestLoadUndecryptablePasswordAndListHint(t *testing.T) {
	t.Setenv(secret.EnvKey, "device-key")
	raw, _ := json.Marshal(Config{Devices: []Device{{Name: "nas", Host: "10.0.0.2", Username: "root", Password: secret.Encrypt("pw")}}})
	t.Setenv(secret.EnvKey, "") // 漏设密钥
	exec := &recordExec{}
	m := NewManager(exec)
	if err := m.Load(string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Exec("nas", "uptime"); err == nil || !strings.Contains(err.Error(), secret.EnvKey) {
		t.Fatalf("Exec err=%v, want decrypt error mentioning %s", err, secret.EnvKey)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("ExecSSH called with password %q", exec.calls[0])
	}
	if list := m.FormatList(); !strings.Contains(list, "/device ssh nas <命令>") || strings.Contains(list, "/device exec") {
		t.Fatalf("FormatList hint: %s", list)
	}
}

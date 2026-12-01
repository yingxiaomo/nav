package remote

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/YingXiaoMo/nav/internal/secret"
)

// Device 内网设备
type Device struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Host     string `json:"host,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Label    string `json:"label,omitempty"`
	passErr  error  // Load 时密码解密失败的原因，非空时 Exec 拒绝执行
}

// Config 设备配置列表
type Config struct {
	Devices []Device `json:"devices"`
}

// Manager 设备管理器
type Manager struct {
	mu   sync.RWMutex
	cfg  Config
	exec Executor
}

// Executor 执行器接口
type Executor interface {
	ExecSSH(host, username, password string, cmd string) (string, error)
}

// NewManager 创建设备管理器
func NewManager(exec Executor) *Manager {
	return &Manager{exec: exec}
}

// Load 从 JSON 字符串加载配置。设备密码若为加密存储（配置了 NAV_SECRET_KEY），
// 加载后解密以供 ExecSSH 使用；明文值原样保留（向后兼容）。
func (m *Manager) Load(data string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if data == "" {
		m.cfg = Config{Devices: []Device{}}
		return nil
	}
	if err := json.Unmarshal([]byte(data), &m.cfg); err != nil {
		return err
	}
	for i := range m.cfg.Devices {
		d := &m.cfg.Devices[i]
		pass, err := secret.Decrypt(d.Password)
		if err != nil {
			// 漏设或换了 NAV_SECRET_KEY：不能把密文当密码去登录，置空并在执行时明确报错
			slog.Warn("解密设备 SSH 密码失败", "device", d.Name, "error", err)
			d.passErr = err
		}
		d.Password = pass
	}
	return nil
}

// EncryptDeviceConfigJSON 解析 device_config JSON，对每个设备密码做静态加密后
// 重新序列化，用于写入 settings 前保护凭证。未配置 NAV_SECRET_KEY 时为透传；
// 解析失败时原样返回，不阻断写入。
func EncryptDeviceConfigJSON(data string) string {
	if data == "" {
		return data
	}
	var cfg Config
	if err := json.Unmarshal([]byte(data), &cfg); err != nil {
		return data
	}
	for i := range cfg.Devices {
		cfg.Devices[i].Password = secret.Encrypt(cfg.Devices[i].Password)
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		return data
	}
	return string(out)
}

// Save 序列化配置
func (m *Manager) Save() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	data, _ := json.Marshal(m.cfg)
	return string(data)
}

// List 列出所有设备
func (m *Manager) List() []Device {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Device, len(m.cfg.Devices))
	copy(out, m.cfg.Devices)
	return out
}

// Add 添加设备
func (m *Manager) Add(d Device) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.cfg.Devices {
		if m.cfg.Devices[i].Name == d.Name {
			m.cfg.Devices[i] = d
			return nil
		}
	}
	m.cfg.Devices = append(m.cfg.Devices, d)
	return nil
}

// Remove 删除设备
func (m *Manager) Remove(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.cfg.Devices {
		if m.cfg.Devices[i].Name == name {
			m.cfg.Devices = append(m.cfg.Devices[:i], m.cfg.Devices[i+1:]...)
			return true
		}
	}
	return false
}

// Find 查找设备：先精确匹配，未命中再退回子串匹配（返回副本避免竞态）。
// 精确优先：别名 "as" 不能因子串命中 "nas" 而打错机器。
func (m *Manager) Find(keyword string) *Device {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := range m.cfg.Devices {
		if m.cfg.Devices[i].Name == keyword {
			d := m.cfg.Devices[i]
			return &d
		}
	}
	for i := range m.cfg.Devices {
		if strings.Contains(m.cfg.Devices[i].Name, keyword) {
			d := m.cfg.Devices[i]
			return &d
		}
	}
	return nil
}

// Exec 在设备上执行命令
func (m *Manager) Exec(name, cmd string) (string, error) {
	d := m.Find(name)
	if d == nil {
		return "", fmt.Errorf("未找到设备: %s", name)
	}
	if d.passErr != nil {
		return "", fmt.Errorf("设备 %s 的 SSH 密码无法解密，请检查 NAV_SECRET_KEY: %w", d.Name, d.passErr)
	}
	return m.exec.ExecSSH(d.Host, d.Username, d.Password, cmd)
}

// FormatList 格式化设备列表（用于 TG 显示）
func (m *Manager) FormatList() string {
	devices := m.List()
	if len(devices) == 0 {
		return "未配置远程设备"
	}
	var b strings.Builder
	b.WriteString("远程设备")
	for _, d := range devices {
		label := d.Label
		if label == "" {
			label = d.Name
		}
		b.WriteString("\n " + label + " (" + d.Host + ")")
		b.WriteString("\n  /device ssh " + d.Name + " <命令>")
	}
	return b.String()
}

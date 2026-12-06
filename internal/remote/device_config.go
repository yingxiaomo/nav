package remote

import (
	"encoding/json"

	"github.com/YingXiaoMo/nav/internal/secret"
)

// Device describes a configured SSH device used by browser SSH features.
type Device struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Host     string `json:"host,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Label    string `json:"label,omitempty"`
}

// Config is the persisted device configuration shape.
type Config struct {
	Devices []Device `json:"devices"`
}

// EncryptDeviceConfigJSON encrypts device passwords before settings are stored.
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

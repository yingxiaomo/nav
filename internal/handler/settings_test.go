package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/YingXiaoMo/nav/internal/remote"
	"github.com/YingXiaoMo/nav/internal/secret"
)

func TestUpdateSetting_EncryptsDeviceConfig(t *testing.T) {
	for _, tc := range []struct {
		name, key        string
		alreadyEncrypted bool
	}{
		{"configured key", "test-master-key", false},
		{"already encrypted", "test-master-key", true},
		{"unconfigured key compatibility", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(secret.EnvKey, tc.key)
			h := setupHandler(t)
			password := "ssh-private-password"
			if tc.alreadyEncrypted {
				password = secret.Encrypt(password)
			}
			config := remote.Config{Devices: []remote.Device{{Name: "test", Host: "host.test", Username: "user", Password: password}}}
			rawConfig, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			payload, err := json.Marshal(map[string]string{"value": string(rawConfig)})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("PUT", "/api/v1/settings/device_config", bytes.NewReader(payload))
			req.SetPathValue("key", "device_config")
			rec := httptest.NewRecorder()
			h.UpdateSetting()(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
			}
			var stored string
			if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key='device_config'`).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			var result remote.Config
			if err := json.Unmarshal([]byte(stored), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Devices) != 1 {
				t.Fatalf("devices lost: %s", stored)
			}
			got := result.Devices[0]
			if tc.key != "" && (!secret.IsEncrypted(got.Password) || strings.Contains(stored, "ssh-private-password")) {
				t.Fatalf("device password stored unencrypted")
			}
			plain, err := secret.Decrypt(got.Password)
			if err != nil || plain != "ssh-private-password" {
				t.Fatalf("password round trip failed: %v", err)
			}
			if tc.alreadyEncrypted && got.Password != password {
				t.Fatal("password was encrypted twice")
			}
			if got.Name != "test" || got.Host != "host.test" || got.Username != "user" {
				t.Fatalf("device fields changed: %+v", got)
			}
		})
	}
}

func TestUpdateSetting_PreservesOtherKeysAndProtection(t *testing.T) {
	h := setupHandler(t)
	if _, err := h.DB.Exec(`INSERT INTO settings (key,value) VALUES ('session_secret','original')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key    string
		status int
	}{{"title", http.StatusOK}, {"session_secret", http.StatusForbidden}} {
		req := httptest.NewRequest("PUT", "/api/v1/settings/"+tc.key, bytes.NewBufferString(`{"value":"new title"}`))
		req.SetPathValue("key", tc.key)
		rec := httptest.NewRecorder()
		h.UpdateSetting()(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s: got %d: %s", tc.key, rec.Code, rec.Body.String())
		}
		var stored string
		if err := h.DB.QueryRow(`SELECT value FROM settings WHERE key=?`, tc.key).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		want := "new title"
		if tc.key == "session_secret" {
			want = "original"
		}
		if stored != want {
			t.Errorf("%s = %q, want %q", tc.key, stored, want)
		}
	}
}

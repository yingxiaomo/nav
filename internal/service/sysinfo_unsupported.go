//go:build !linux

package service

import (
	"log/slog"
	"runtime"
	"sync"

	"github.com/YingXiaoMo/nav/internal/model"
)

var unsupportedSystemInfoOnce sync.Once

// GetSystemInfo uses -1 for unsupported metrics, never a valid zero measurement.
func GetSystemInfo() model.SystemInfo {
	unsupportedSystemInfoOnce.Do(func() {
		slog.Warn("system metrics unsupported on this platform", "os", runtime.GOOS)
	})
	return model.SystemInfo{
		CPU:    model.CPUInfo{Usage: -1, Cores: -1},
		Memory: model.MemoryInfo{Total: -1, Used: -1, UsedPercent: -1},
		Disk:   model.DiskInfo{Total: -1, Used: -1, UsedPercent: -1},
		Uptime: -1,
	}
}

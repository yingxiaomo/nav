//go:build !linux

package service

import "testing"

func TestUnsupportedSystemInfo(t *testing.T) {
	info := GetSystemInfo()
	if info.CPU.Usage != -1 || info.CPU.Cores != -1 || info.Uptime != -1 ||
		info.Memory.Total != -1 || info.Memory.Used != -1 || info.Memory.UsedPercent != -1 ||
		info.Disk.Total != -1 || info.Disk.Used != -1 || info.Disk.UsedPercent != -1 {
		t.Fatalf("unsupported metrics must be unavailable, not zero measurements: %+v", info)
	}
}

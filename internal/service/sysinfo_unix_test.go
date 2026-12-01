//go:build linux

package service

import "testing"

// iowait 计数回退会让 idle 增量为负：不能回绕成巨大值，结果限制在 0-100。
func TestCPUBusyPct(t *testing.T) {
	prev := cpuSample{idle: 1000, total: 5000}
	for _, tc := range []struct {
		cur    cpuSample
		want   int
		wantOK bool
	}{
		{cpuSample{idle: 1050, total: 5100}, 50, true},
		{cpuSample{idle: 998, total: 5100}, 100, true}, // idle+iowait 回退
		{cpuSample{idle: 1200, total: 5100}, 0, true},  // idle 增量超过 total 增量
		{cpuSample{idle: 1000, total: 5000}, 0, false},
	} {
		if got, ok := cpuBusyPct(prev, tc.cur); got != tc.want || ok != tc.wantOK {
			t.Errorf("cpuBusyPct(%+v) = %d, %v; want %d, %v", tc.cur, got, ok, tc.want, tc.wantOK)
		}
	}
}

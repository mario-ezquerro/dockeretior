package docker

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/pkg/stdcopy"
)

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		input    uint64
		expected string
	}{
		{0, "0 B"},
		{500, "500 B"},
		{1024, "1.00 KB"},
		{1024 * 1024, "1.00 MB"},
		{15 * 1024 * 1024, "15.00 MB"},
		{1024 * 1024 * 1024, "1.00 GB"},
		{1024 * 1024 * 1024 * 1024, "1.00 TB"},
		{1024 * 1024 * 1024 * 1024 * 1024, "1.00 PB"},
		{math.MaxUint64, "16.00 EB"},
	}

	for _, tc := range tests {
		res := FormatBytes(tc.input)
		if res != tc.expected {
			t.Errorf("FormatBytes(%d) = %q, expected %q", tc.input, res, tc.expected)
		}
	}
}

func TestFormatPackets(t *testing.T) {
	tests := []struct {
		input    uint64
		expected string
	}{
		{0, "0 pkts"},
		{999, "999 pkts"},
		{1000, "1.0k pkts"},
		{2500, "2.5k pkts"},
	}

	for _, tc := range tests {
		res := FormatPackets(tc.input)
		if res != tc.expected {
			t.Errorf("FormatPackets(%d) = %q, expected %q", tc.input, res, tc.expected)
		}
	}
}

func TestMetricsTracker_RecordCPU(t *testing.T) {
	tracker := NewMetricsTracker()
	containerID := "test-container-123"

	for i := 1; i <= 25; i++ {
		pts := tracker.RecordCPU(containerID, float64(i))
		if len(pts) > 20 {
			t.Fatalf("expected max 20 points, got %d", len(pts))
		}
	}

	pts := tracker.history[containerID]
	if len(pts) != 20 {
		t.Fatalf("expected 20 points, got %d", len(pts))
	}
	if pts[0] != 6.0 || pts[19] != 25.0 {
		t.Errorf("expected range [6..25], got [%f..%f]", pts[0], pts[19])
	}
}

func TestCalculateCPUPercent(t *testing.T) {
	prev := types.CPUStats{
		CPUUsage:    types.CPUUsage{TotalUsage: 1000},
		SystemUsage: 10000,
		OnlineCPUs:  2,
	}
	cur := types.CPUStats{
		CPUUsage:    types.CPUUsage{TotalUsage: 1500},
		SystemUsage: 12000,
		OnlineCPUs:  2,
	}

	// No previous baseline returns 0 instead of lifetime average
	pct, cpus, sysDelta := CalculateCPUPercent(cur, types.CPUStats{}, false)
	if pct != 0 || cpus != 2 || sysDelta != 0 {
		t.Fatalf("expected (0, 2, 0) without baseline, got (%f, %d, %f)", pct, cpus, sysDelta)
	}

	// Normal delta: (500 / 2000) * 2 * 100 = 50%
	pct, cpus, _ = CalculateCPUPercent(cur, prev, true)
	if math.Abs(pct-50.0) > 0.001 || cpus != 2 {
		t.Errorf("expected (50.0, 2), got (%f, %d)", pct, cpus)
	}

	// Counter reset (container restarted) must NOT underflow
	reset := types.CPUStats{
		CPUUsage:    types.CPUUsage{TotalUsage: 100},
		SystemUsage: 15000,
		OnlineCPUs:  2,
	}
	pct, _, _ = CalculateCPUPercent(reset, cur, true)
	if pct != 0 {
		t.Errorf("expected 0 on counter reset, got %f", pct)
	}
}

func TestParseContainerStats(t *testing.T) {
	cInfo := types.Container{
		ID:    "abc123def456",
		Names: []string{"/web"},
		Image: "nginx:alpine",
		State: "running",
		Ports: []types.Port{
			{IP: "0.0.0.0", PublicPort: 80, PrivatePort: 80},
			{IP: "::", PublicPort: 80, PrivatePort: 80}, // duplicate IPv6 binding
		},
	}

	stats := types.StatsJSON{
		Stats: types.Stats{
			CPUStats: types.CPUStats{
				CPUUsage:    types.CPUUsage{TotalUsage: 2000},
				SystemUsage: 20000,
				OnlineCPUs:  4,
			},
			MemoryStats: types.MemoryStats{
				Usage:    300 * 1024 * 1024,
				Limit:    1024 * 1024 * 1024,
				MaxUsage: 400 * 1024 * 1024,
				Stats: map[string]uint64{
					"inactive_file": 100 * 1024 * 1024,
				},
			},
			BlkioStats: types.BlkioStats{
				IoServiceBytesRecursive: []types.BlkioStatEntry{
					{Op: "read", Value: 1024},
					{Op: "write", Value: 2048},
				},
			},
			PidsStats: types.PidsStats{Current: 7},
		},
		Networks: map[string]types.NetworkStats{
			"eth0": {RxBytes: 500, TxBytes: 900, RxPackets: 5, TxPackets: 9},
		},
	}

	prev := types.CPUStats{
		CPUUsage:    types.CPUUsage{TotalUsage: 1000},
		SystemUsage: 12000,
		OnlineCPUs:  4,
	}

	m := ParseContainerStats(cInfo, stats, &prev)
	if m.Name != "web" {
		t.Errorf("expected name web, got %s", m.Name)
	}
	if m.Ports != "80->80" {
		t.Errorf("expected deduplicated port '80->80', got %q", m.Ports)
	}
	// (1000/8000)*4*100 = 50%
	if math.Abs(m.CPUPercent-50.0) > 0.001 {
		t.Errorf("expected CPU 50%%, got %f", m.CPUPercent)
	}
	if m.MemUsage != 200*1024*1024 || m.MemCache != 100*1024*1024 {
		t.Errorf("unexpected mem usage/cache: %d / %d", m.MemUsage, m.MemCache)
	}
	if m.NetRxBytes != 500 || m.NetTxBytes != 900 || m.BlkRead != 1024 || m.BlkWrite != 2048 || m.PIDs != 7 {
		t.Errorf("unexpected I/O or PIDs: %+v", m)
	}
}

func TestDemultiplexLogs(t *testing.T) {
	// Multiplexed stdout + stderr stream with multiple frames
	var multiplexed bytes.Buffer
	wOut := stdcopy.NewStdWriter(&multiplexed, stdcopy.Stdout)
	wErr := stdcopy.NewStdWriter(&multiplexed, stdcopy.Stderr)
	_, _ = wOut.Write([]byte("line1 out\n"))
	_, _ = wErr.Write([]byte("line2 err\n"))
	_, _ = wOut.Write([]byte("line3 out\n"))

	decoded, err := DemultiplexLogs(&multiplexed, false)
	if err != nil {
		t.Fatalf("DemultiplexLogs multiplexed failed: %v", err)
	}
	for _, want := range []string{"line1 out", "line2 err", "line3 out"} {
		if !strings.Contains(decoded, want) {
			t.Errorf("expected %q in decoded logs, got %q", want, decoded)
		}
	}
	if strings.ContainsRune(decoded, '\x00') || strings.ContainsRune(decoded, '\x01') || strings.ContainsRune(decoded, '\x02') {
		t.Errorf("found raw docker frame header bytes in decoded logs: %q", decoded)
	}

	// TTY raw stream
	ttyOut, err := DemultiplexLogs(strings.NewReader("raw tty output\n"), true)
	if err != nil || ttyOut != "raw tty output\n" {
		t.Errorf("unexpected tty output: %q, err=%v", ttyOut, err)
	}
}

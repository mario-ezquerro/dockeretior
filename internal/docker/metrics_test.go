package docker

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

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
			"eth0": {RxBytes: 500, TxBytes: 900, RxPackets: 5, TxPackets: 9, RxErrors: 2, TxErrors: 1, RxDropped: 3, TxDropped: 4},
			"eth1": {RxBytes: 100, TxBytes: 200, RxPackets: 1, TxPackets: 2, RxErrors: 1, TxErrors: 0, RxDropped: 0, TxDropped: 1},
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
	if m.NetRxBytes != 600 || m.NetTxBytes != 1100 || m.BlkRead != 1024 || m.BlkWrite != 2048 || m.PIDs != 7 {
		t.Errorf("unexpected I/O or PIDs: %+v", m)
	}
	if m.NetRxErrors != 3 || m.NetTxErrors != 1 || m.NetRxDropped != 3 || m.NetTxDropped != 5 {
		t.Errorf("unexpected net errors/drops: rxErr=%d txErr=%d rxDrop=%d txDrop=%d",
			m.NetRxErrors, m.NetTxErrors, m.NetRxDropped, m.NetTxDropped)
	}
}

func TestFormatRate(t *testing.T) {
	tests := []struct {
		input    float64
		expected string
	}{
		{-5, "0 B/s"},
		{0, "0 B/s"},
		{512, "512 B/s"},
		{1024, "1.0 KB/s"},
		{2560, "2.5 KB/s"},
		{1024 * 1024, "1.0 MB/s"},
		{3 * 1024 * 1024 * 1024, "3.0 GB/s"},
	}
	for _, tc := range tests {
		if got := FormatRate(tc.input); got != tc.expected {
			t.Errorf("FormatRate(%v) = %q, want %q", tc.input, got, tc.expected)
		}
	}
}

func TestMetricsTracker_RecordNet(t *testing.T) {
	tracker := NewMetricsTracker()
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// First sample establishes baseline (0 rates)
	rxB, txB, rxP, txP, rxS, txS := tracker.RecordNet("c1", 1000, 2000, 10, 20, t0)
	if rxB != 0 || txB != 0 || rxP != 0 || txP != 0 || len(rxS) != 1 || len(txS) != 1 {
		t.Fatalf("unexpected baseline: rxB=%v txB=%v rxP=%v txP=%v len=%d/%d", rxB, txB, rxP, txP, len(rxS), len(txS))
	}

	// Too-close sample (<50ms) returns 0 without panic
	rxB, txB, _, _, _, _ = tracker.RecordNet("c1", 2000, 4000, 20, 40, t0.Add(10*time.Millisecond))
	if rxB != 0 || txB != 0 {
		t.Errorf("expected 0 rates for dt < 50ms, got %v / %v", rxB, txB)
	}

	// Normal 2s delta
	t2 := t0.Add(2010 * time.Millisecond)
	rxB, txB, rxP, txP, _, _ = tracker.RecordNet("c1", 4000, 8000, 30, 60, t2)
	if math.Abs(rxB-1000) > 1 || math.Abs(txB-2000) > 1 || math.Abs(rxP-5) > 0.1 || math.Abs(txP-10) > 0.1 {
		t.Errorf("unexpected rates: rxB=%v txB=%v rxP=%v txP=%v", rxB, txB, rxP, txP)
	}

	// Counter reset must not underflow
	t3 := t2.Add(2 * time.Second)
	rxB, txB, rxP, txP, _, _ = tracker.RecordNet("c1", 100, 200, 1, 2, t3)
	if rxB != 0 || txB != 0 || rxP != 0 || txP != 0 {
		t.Errorf("expected 0 rates on counter reset, got rxB=%v txB=%v rxP=%v txP=%v", rxB, txB, rxP, txP)
	}

	// Verify sparkline stays bounded to 20 points and returns a copy
	for i := 0; i < 25; i++ {
		_, _, _, _, rxS, txS = tracker.RecordNet("c1", uint64(500+i*100), uint64(600+i*200), uint64(10+i), uint64(20+i), t3.Add(time.Duration(i+1)*time.Second))
	}
	if len(rxS) != 20 || len(txS) != 20 {
		t.Fatalf("expected 20-point sparkline cap, got %d / %d", len(rxS), len(txS))
	}
	rxS[0] = -999
	if tracker.netRxHist["c1"][0] == -999 {
		t.Errorf("RecordNet must return a copy of sparkline slice")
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

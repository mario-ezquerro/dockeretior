package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
)

// NetworkInterfaceMetrics holds per-interface network counters for a container.
type NetworkInterfaceMetrics struct {
	RxBytes   uint64
	TxBytes   uint64
	RxPackets uint64
	TxPackets uint64
	RxErrors  uint64
	TxErrors  uint64
	RxDropped uint64
	TxDropped uint64
}

// ContainerMetrics holds detailed real-time statistics for a container.
type ContainerMetrics struct {
	ContainerID       string
	Name              string
	Image             string
	State             string
	Status            string
	IsRunning         bool
	ComposeProject    string
	ComposeService    string
	CPUPercent        float64
	CPUTotalSeconds   float64
	OnlineCPUs        int
	CPUSparkline      []float64
	SystemDeltaMs     float64
	MemUsage          uint64
	MemRawUsage       uint64
	MemLimit          uint64
	MemPercent        float64
	MemCache          uint64
	MemMaxUsage       uint64
	NetRxBytes        uint64
	NetTxBytes        uint64
	NetRxPackets      uint64
	NetTxPackets      uint64
	NetRxRateBps      float64
	NetTxRateBps      float64
	NetRxPktsPerSec   float64
	NetTxPktsPerSec   float64
	NetRxErrors       uint64
	NetTxErrors       uint64
	NetRxDropped      uint64
	NetTxDropped      uint64
	NetRxSparkline    []float64
	NetTxSparkline    []float64
	NetworkInterfaces map[string]NetworkInterfaceMetrics
	BlkRead           uint64
	BlkWrite          uint64
	PIDs              uint32
	IPAddress         string
	NetworkName       string
	Ports             string
	Uptime            string
	RestartCount      int
	LastUpdated       time.Time
	ErrorMessage      string
}

const (
	metricsTrackerMaxEntries = 64
	metricsTrackerTTL        = 10 * time.Minute
)

type netSample struct {
	rxBytes uint64
	txBytes uint64
	rxPkts  uint64
	txPkts  uint64
	at      time.Time
}

// MetricsTracker keeps historical sparkline points and previous CPU/network snapshots for containers.
type MetricsTracker struct {
	mu        sync.RWMutex
	history   map[string][]float64
	prevCPU   map[string]types.CPUStats
	prevNet   map[string]netSample
	netRxHist map[string][]float64
	netTxHist map[string][]float64
	lastSeen  map[string]time.Time
}

// NewMetricsTracker constructs an initialized MetricsTracker.
func NewMetricsTracker() *MetricsTracker {
	return &MetricsTracker{
		history:   make(map[string][]float64),
		prevCPU:   make(map[string]types.CPUStats),
		prevNet:   make(map[string]netSample),
		netRxHist: make(map[string][]float64),
		netTxHist: make(map[string][]float64),
		lastSeen:  make(map[string]time.Time),
	}
}

var globalTracker = NewMetricsTracker()

// RecordCPU appends a CPU percentage sample (keeping at most 20 points) and returns a copy.
func (t *MetricsTracker) RecordCPU(id string, val float64) []float64 {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	t.lastSeen[id] = now

	pts := t.history[id]
	pts = append(pts, val)
	if len(pts) > 20 {
		pts = pts[len(pts)-20:]
	}
	t.history[id] = pts
	t.pruneLocked(now)

	res := make([]float64, len(pts))
	copy(res, pts)
	return res
}

// RecordNet computes instantaneous RX/TX rates from the previous sample (guarding dt < 0.05s and counter resets),
// appends rates to bounded 20-point sparklines, and returns copies of both sparklines.
func (t *MetricsTracker) RecordNet(id string, rxBytes, txBytes, rxPkts, txPkts uint64, now time.Time) (rxBps, txBps, rxPps, txPps float64, rxSpark, txSpark []float64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if prev, ok := t.prevNet[id]; ok {
		dt := now.Sub(prev.at).Seconds()
		if dt >= 0.05 {
			if rxBytes >= prev.rxBytes {
				rxBps = float64(rxBytes-prev.rxBytes) / dt
			}
			if txBytes >= prev.txBytes {
				txBps = float64(txBytes-prev.txBytes) / dt
			}
			if rxPkts >= prev.rxPkts {
				rxPps = float64(rxPkts-prev.rxPkts) / dt
			}
			if txPkts >= prev.txPkts {
				txPps = float64(txPkts-prev.txPkts) / dt
			}
		}
	}

	t.prevNet[id] = netSample{
		rxBytes: rxBytes,
		txBytes: txBytes,
		rxPkts:  rxPkts,
		txPkts:  txPkts,
		at:      now,
	}
	t.lastSeen[id] = now

	rxPts := append(t.netRxHist[id], rxBps)
	if len(rxPts) > 20 {
		rxPts = rxPts[len(rxPts)-20:]
	}
	t.netRxHist[id] = rxPts

	txPts := append(t.netTxHist[id], txBps)
	if len(txPts) > 20 {
		txPts = txPts[len(txPts)-20:]
	}
	t.netTxHist[id] = txPts

	t.pruneLocked(now)

	rxSpark = make([]float64, len(rxPts))
	copy(rxSpark, rxPts)
	txSpark = make([]float64, len(txPts))
	copy(txSpark, txPts)
	return rxBps, txBps, rxPps, txPps, rxSpark, txSpark
}

// PrevCPU returns the previously recorded CPUStats for a container, if any.
func (t *MetricsTracker) PrevCPU(id string) (types.CPUStats, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	prev, ok := t.prevCPU[id]
	return prev, ok
}

// SetPrevCPU stores the latest CPUStats sample for future delta calculation.
func (t *MetricsTracker) SetPrevCPU(id string, stats types.CPUStats) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	t.prevCPU[id] = stats
	t.lastSeen[id] = now
	t.pruneLocked(now)
}

func (t *MetricsTracker) pruneLocked(now time.Time) {
	if len(t.lastSeen) <= metricsTrackerMaxEntries {
		return
	}
	for id, seen := range t.lastSeen {
		if now.Sub(seen) > metricsTrackerTTL {
			delete(t.lastSeen, id)
			delete(t.history, id)
			delete(t.prevCPU, id)
			delete(t.prevNet, id)
			delete(t.netRxHist, id)
			delete(t.netTxHist, id)
		}
	}
}

// CalculateCPUPercent computes instantaneous CPU percentage from consecutive CPUStats snapshots.
// It avoids uint64 underflow on container restarts and returns 0 when no valid baseline exists.
func CalculateCPUPercent(cur types.CPUStats, prev types.CPUStats, hasPrev bool) (percent float64, onlineCPUs int, sysDeltaMs float64) {
	onlineCPUs = int(cur.OnlineCPUs)
	if onlineCPUs == 0 {
		onlineCPUs = len(cur.CPUUsage.PercpuUsage)
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}

	if !hasPrev {
		return 0, onlineCPUs, 0
	}
	if cur.CPUUsage.TotalUsage < prev.CPUUsage.TotalUsage || cur.SystemUsage <= prev.SystemUsage {
		return 0, onlineCPUs, 0
	}

	cpuDelta := float64(cur.CPUUsage.TotalUsage - prev.CPUUsage.TotalUsage)
	sysDelta := float64(cur.SystemUsage - prev.SystemUsage)

	sysDeltaMs = sysDelta / 1e6
	if sysDelta > 0 && cpuDelta > 0 {
		percent = (cpuDelta / sysDelta) * float64(onlineCPUs) * 100.0
		maxPct := float64(onlineCPUs) * 100.0
		if percent > maxPct {
			percent = maxPct
		}
		if percent < 0 {
			percent = 0
		}
	}
	return percent, onlineCPUs, sysDeltaMs
}

func baseContainerMetrics(cInfo types.Container) *ContainerMetrics {
	name := "unnamed"
	if len(cInfo.Names) > 0 {
		name = strings.TrimPrefix(cInfo.Names[0], "/")
	}

	ipAddr := "-"
	netName := "-"
	if cInfo.NetworkSettings != nil {
		for nName, nConf := range cInfo.NetworkSettings.Networks {
			netName = nName
			if nConf.IPAddress != "" {
				ipAddr = nConf.IPAddress
				break
			}
		}
	}

	var ports []string
	seenPorts := make(map[string]struct{})
	for _, p := range cInfo.Ports {
		if p.PublicPort > 0 {
			entry := fmt.Sprintf("%d->%d", p.PublicPort, p.PrivatePort)
			if _, exists := seenPorts[entry]; !exists {
				seenPorts[entry] = struct{}{}
				ports = append(ports, entry)
			}
		}
	}
	portsStr := strings.Join(ports, ", ")
	if portsStr == "" {
		portsStr = "-"
	}

	return &ContainerMetrics{
		ContainerID:    cInfo.ID,
		Name:           name,
		Image:          cInfo.Image,
		State:          cInfo.State,
		Status:         cInfo.Status,
		IsRunning:      strings.ToLower(cInfo.State) == "running",
		ComposeProject: cInfo.Labels["com.docker.compose.project"],
		ComposeService: cInfo.Labels["com.docker.compose.service"],
		IPAddress:      ipAddr,
		NetworkName:    netName,
		Ports:          portsStr,
		Uptime:         cInfo.Status,
		LastUpdated:    time.Now(),
	}
}

// ParseContainerStats converts a Docker StatsJSON payload into ContainerMetrics using prevCPU when provided.
func ParseContainerStats(cInfo types.Container, stats types.StatsJSON, prevCPU *types.CPUStats) *ContainerMetrics {
	metrics := baseContainerMetrics(cInfo)

	// 1. CPU calculation using tracked previous sample (falls back to PreCPUStats only when populated).
	var prev types.CPUStats
	hasPrev := false
	if prevCPU != nil && prevCPU.SystemUsage > 0 {
		prev = *prevCPU
		hasPrev = true
	} else if stats.PreCPUStats.SystemUsage > 0 {
		prev = stats.PreCPUStats
		hasPrev = true
	}

	cpuPercent, onlineCPUs, sysDeltaMs := CalculateCPUPercent(stats.CPUStats, prev, hasPrev)
	metrics.OnlineCPUs = onlineCPUs
	metrics.CPUPercent = cpuPercent
	metrics.CPUTotalSeconds = float64(stats.CPUStats.CPUUsage.TotalUsage) / 1e9
	metrics.SystemDeltaMs = sysDeltaMs

	// 2. Memory calculation (subtract inactive file cache when present for working set).
	metrics.MemRawUsage = stats.MemoryStats.Usage
	memUsage := stats.MemoryStats.Usage
	if v, ok := stats.MemoryStats.Stats["total_inactive_file"]; ok && memUsage > v {
		memUsage -= v
		metrics.MemCache = v
	} else if v, ok := stats.MemoryStats.Stats["inactive_file"]; ok && memUsage > v {
		memUsage -= v
		metrics.MemCache = v
	}
	metrics.MemUsage = memUsage
	metrics.MemLimit = stats.MemoryStats.Limit
	metrics.MemMaxUsage = stats.MemoryStats.MaxUsage
	if metrics.MemLimit > 0 {
		metrics.MemPercent = (float64(metrics.MemUsage) / float64(metrics.MemLimit)) * 100.0
	}

	// 3. Network I/O calculation (aggregate and per-interface).
	if len(stats.Networks) > 0 {
		metrics.NetworkInterfaces = make(map[string]NetworkInterfaceMetrics, len(stats.Networks))
	}
	for ifName, netStats := range stats.Networks {
		metrics.NetRxBytes += netStats.RxBytes
		metrics.NetTxBytes += netStats.TxBytes
		metrics.NetRxPackets += netStats.RxPackets
		metrics.NetTxPackets += netStats.TxPackets
		metrics.NetRxErrors += netStats.RxErrors
		metrics.NetTxErrors += netStats.TxErrors
		metrics.NetRxDropped += netStats.RxDropped
		metrics.NetTxDropped += netStats.TxDropped
		metrics.NetworkInterfaces[ifName] = NetworkInterfaceMetrics{
			RxBytes:   netStats.RxBytes,
			TxBytes:   netStats.TxBytes,
			RxPackets: netStats.RxPackets,
			TxPackets: netStats.TxPackets,
			RxErrors:  netStats.RxErrors,
			TxErrors:  netStats.TxErrors,
			RxDropped: netStats.RxDropped,
			TxDropped: netStats.TxDropped,
		}
	}

	// 4. Block I/O & PIDs.
	for _, bio := range stats.BlkioStats.IoServiceBytesRecursive {
		switch strings.ToLower(bio.Op) {
		case "read":
			metrics.BlkRead += bio.Value
		case "write":
			metrics.BlkWrite += bio.Value
		}
	}
	metrics.PIDs = uint32(stats.PidsStats.Current)

	return metrics
}

func (c *Client) getTracker() *MetricsTracker {
	if c != nil && c.tracker != nil {
		return c.tracker
	}
	return globalTracker
}

// FetchContainerMetrics retrieves and parses one-shot metrics for a container,
// tracking consecutive CPUStats and network samples to report instantaneous usage and rates.
func (c *Client) FetchContainerMetrics(ctx context.Context, cInfo types.Container) (*ContainerMetrics, error) {
	tracker := c.getTracker()
	metrics := baseContainerMetrics(cInfo)

	if !metrics.IsRunning {
		metrics.CPUSparkline = tracker.RecordCPU(cInfo.ID, 0.0)
		_, _, _, _, metrics.NetRxSparkline, metrics.NetTxSparkline = tracker.RecordNet(cInfo.ID, 0, 0, 0, 0, time.Now())
		return metrics, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	statsResp, err := c.cli.ContainerStatsOneShot(reqCtx, cInfo.ID)
	if err != nil {
		metrics.ErrorMessage = err.Error()
		metrics.CPUSparkline = tracker.RecordCPU(cInfo.ID, 0.0)
		return metrics, err
	}
	defer statsResp.Body.Close()

	var stats types.StatsJSON
	if err := json.NewDecoder(statsResp.Body).Decode(&stats); err != nil {
		metrics.ErrorMessage = err.Error()
		return metrics, err
	}

	var prevPtr *types.CPUStats
	if prev, ok := tracker.PrevCPU(cInfo.ID); ok {
		prevCopy := prev
		prevPtr = &prevCopy
	}

	metrics = ParseContainerStats(cInfo, stats, prevPtr)
	tracker.SetPrevCPU(cInfo.ID, stats.CPUStats)
	metrics.CPUSparkline = tracker.RecordCPU(cInfo.ID, metrics.CPUPercent)
	metrics.NetRxRateBps, metrics.NetTxRateBps, metrics.NetRxPktsPerSec, metrics.NetTxPktsPerSec, metrics.NetRxSparkline, metrics.NetTxSparkline =
		tracker.RecordNet(cInfo.ID, metrics.NetRxBytes, metrics.NetTxBytes, metrics.NetRxPackets, metrics.NetTxPackets, metrics.LastUpdated)

	return metrics, nil
}

// FormatBytes formats a byte count into human-readable B, KB, MB, GB, TB, PB, EB.
func FormatBytes(b uint64) string {
	const unit = uint64(1024)
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	prefixes := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	div, exp := unit, 0
	for n := b / unit; n >= unit && exp < len(prefixes)-1; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %s", float64(b)/float64(div), prefixes[exp])
}

// FormatRate formats a byte-per-second throughput rate into B/s, KB/s, MB/s, or GB/s.
func FormatRate(bytesPerSec float64) string {
	if bytesPerSec <= 0 {
		return "0 B/s"
	}
	const unit = 1024.0
	if bytesPerSec < unit {
		return fmt.Sprintf("%.0f B/s", bytesPerSec)
	}
	prefixes := []string{"KB/s", "MB/s", "GB/s", "TB/s"}
	val := bytesPerSec / unit
	exp := 0
	for val >= unit && exp < len(prefixes)-1 {
		val /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", val, prefixes[exp])
}

// FormatPackets formats packet numbers with k suffix when >= 1000.
func FormatPackets(p uint64) string {
	if p < 1000 {
		return fmt.Sprintf("%d pkts", p)
	}
	return fmt.Sprintf("%.1fk pkts", float64(p)/1000.0)
}

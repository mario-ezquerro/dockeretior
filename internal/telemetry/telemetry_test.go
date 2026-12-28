package telemetry

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/system"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/netmon"
)

func TestProcParsers(t *testing.T) {
	statRaw := `cpu  1000 200 300 4000 100 50 25 10 0 0
cpu0 500 100 150 2000 50 25 10 5 0 0
cpu1 500 100 150 2000 50 25 15 5 0 0
intr 12345
`
	cpus, err := ParseProcStat(strings.NewReader(statRaw))
	if err != nil || len(cpus) != 2 {
		t.Fatalf("ParseProcStat failed: cpus=%+v err=%v", cpus, err)
	}
	if cpus[0].CPU != "0" || cpus[0].User != 5.0 || cpus[0].Idle != 20.0 {
		t.Errorf("unexpected cpu0 stat: %+v", cpus[0])
	}

	memRaw := `MemTotal:       16384000 kB
MemFree:         2048000 kB
MemAvailable:    8192000 kB
Buffers:          512000 kB
Cached:          4096000 kB
SwapTotal:       2097152 kB
SwapFree:        1048576 kB
`
	mem, err := ParseProcMeminfo(strings.NewReader(memRaw))
	if err != nil {
		t.Fatalf("ParseProcMeminfo failed: %v", err)
	}
	if mem.MemTotal != 16384000*1024 || mem.MemAvailable != 8192000*1024 || mem.SwapTotal != 2097152*1024 {
		t.Errorf("unexpected meminfo: %+v", mem)
	}

	load, err := ParseProcLoadavg(strings.NewReader("1.25 0.90 0.55 2/250 12345\n"))
	if err != nil || load.Load1 != 1.25 || load.Load5 != 0.90 || load.Load15 != 0.55 {
		t.Errorf("unexpected loadavg: %+v err=%v", load, err)
	}

	netRaw := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
  eth0: 10000 100 1 2 0 0 0 0 20000 200 3 4 0 0 0 0
    lo: 500 10 0 0 0 0 0 0 500 10 0 0 0 0 0 0
`
	nets, err := ParseProcNetDev(strings.NewReader(netRaw))
	if err != nil || len(nets) != 2 {
		t.Fatalf("ParseProcNetDev failed: %+v err=%v", nets, err)
	}
	if nets[0].Device != "eth0" || nets[0].RxBytes != 10000 || nets[0].TxBytes != 20000 || nets[0].RxDrop != 2 || nets[0].TxErrors != 3 {
		t.Errorf("unexpected eth0 stats: %+v", nets[0])
	}

	diskRaw := `   8       0 sda 100 0 2048 10 50 0 4096 20 0 0 0
   7       0 loop0 10 0 20 0 0 0 0 0 0 0 0
`
	disks, err := ParseProcDiskstats(strings.NewReader(diskRaw))
	if err != nil || len(disks) != 1 {
		t.Fatalf("ParseProcDiskstats failed: %+v err=%v", disks, err)
	}
	if disks[0].Device != "sda" || disks[0].ReadBytes != 2048*512 || disks[0].WrittenBytes != 4096*512 {
		t.Errorf("unexpected disk stat: %+v", disks[0])
	}

	uptime, err := ParseProcUptime(strings.NewReader("3661.50 7000.00\n"))
	if err != nil || uptime != 3661.50 {
		t.Errorf("unexpected uptime: %v err=%v", uptime, err)
	}

	fd, err := ParseProcFileNR(strings.NewReader("1280\t0\t65536\n"))
	if err != nil || fd.Allocated != 1280 || fd.Maximum != 65536 {
		t.Errorf("unexpected file-nr: %+v err=%v", fd, err)
	}

	mountsRaw := `proc /proc proc rw 0 0
/dev/sda1 / ext4 rw 0 0
overlay /var/lib/docker/overlay2 overlay rw 0 0
/dev/sdb1 /mnt/data\040disk xfs rw 0 0
`
	mounts, err := ParseProcMounts(strings.NewReader(mountsRaw))
	if err != nil || len(mounts) != 2 {
		t.Fatalf("ParseProcMounts failed: %+v err=%v", mounts, err)
	}
	if mounts[1].Mountpoint != "/mnt/data disk" {
		t.Errorf("expected unescaped mountpoint, got %q", mounts[1].Mountpoint)
	}
}

type mockTelemetryDocker struct{}

func (m *mockTelemetryDocker) ListContainers(context.Context, bool) ([]types.Container, error) {
	return []types.Container{
		{
			ID:     "abcdef1234567890",
			Names:  []string{"/api"},
			Image:  "my/api:1.0",
			State:  "running",
			Status: "Up 2h",
			Labels: map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "api"},
		},
	}, nil
}
func (m *mockTelemetryDocker) RestartContainer(context.Context, string) error { return nil }
func (m *mockTelemetryDocker) StopContainer(context.Context, string) error    { return nil }
func (m *mockTelemetryDocker) StartContainer(context.Context, string) error   { return nil }
func (m *mockTelemetryDocker) PauseContainer(context.Context, string) error   { return nil }
func (m *mockTelemetryDocker) UnpauseContainer(context.Context, string) error { return nil }
func (m *mockTelemetryDocker) RemoveContainer(context.Context, string, bool) error {
	return nil
}
func (m *mockTelemetryDocker) InspectContainer(context.Context, string) (types.ContainerJSON, error) {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			RestartCount: 2,
			State:        &types.ContainerState{Running: true, OOMKilled: false},
			HostConfig:   &container.HostConfig{},
		},
	}, nil
}
func (m *mockTelemetryDocker) ListNetworks(context.Context) ([]types.NetworkResource, error) {
	return nil, nil
}
func (m *mockTelemetryDocker) ExecCommand(context.Context, string, []string) (string, error) {
	return "", nil
}
func (m *mockTelemetryDocker) GetContainerLogs(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (m *mockTelemetryDocker) FetchContainerLogs(context.Context, string, string) (string, error) {
	return "", nil
}
func (m *mockTelemetryDocker) FetchContainerMetrics(_ context.Context, c types.Container) (*docker.ContainerMetrics, error) {
	return &docker.ContainerMetrics{
		ContainerID:     c.ID,
		Name:            "api",
		Image:           c.Image,
		State:           c.State,
		IsRunning:       true,
		ComposeProject:  "shop",
		ComposeService:  "api",
		CPUTotalSeconds: 42.5,
		CPUPercent:      12.3,
		MemRawUsage:     256 << 20,
		MemUsage:        200 << 20,
		MemCache:        56 << 20,
		MemMaxUsage:     300 << 20,
		MemLimit:        512 << 20,
		BlkRead:         1024,
		BlkWrite:        2048,
		PIDs:            9,
		NetworkInterfaces: map[string]docker.NetworkInterfaceMetrics{
			"eth0": {RxBytes: 4000, TxBytes: 8000, RxPackets: 40, TxPackets: 80, RxErrors: 1, TxErrors: 2, RxDropped: 3, TxDropped: 4},
		},
	}, nil
}
func (m *mockTelemetryDocker) ServerInfo(context.Context) (system.Info, error) {
	return system.Info{ServerVersion: "27.0.0", OperatingSystem: "Linux", NCPU: 4, MemTotal: 8 << 30}, nil
}
func (m *mockTelemetryDocker) DiskUsage(context.Context) (types.DiskUsage, error) {
	return types.DiskUsage{
		LayersSize: 2 << 30,
		Images:     []*image.Summary{{ID: "i1", Size: 2 << 30, Containers: 1}},
	}, nil
}
func (m *mockTelemetryDocker) PruneUnused(context.Context) (uint64, error) { return 0, nil }
func (m *mockTelemetryDocker) Close() error                                { return nil }

func TestHTTPServerMetricsAndEndpoints(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	fakeHost := func() HostSnapshot {
		return HostSnapshot{
			CPUs:        []CPUStat{{CPU: "0", User: 12.5, Idle: 80.0}},
			Memory:      MemoryStat{MemTotal: 8 << 30, MemAvailable: 4 << 30, MemFree: 2 << 30},
			Load:        LoadAvg{Load1: 0.75, Load5: 0.5, Load15: 0.25},
			Filesystems: []FilesystemStat{{Device: "/dev/sda1", Mountpoint: "/", FSType: "ext4", SizeBytes: 100 << 30, FreeBytes: 50 << 30, AvailBytes: 45 << 30}},
			Disks:       []DiskIOStat{{Device: "sda", ReadBytes: 1000, WrittenBytes: 2000, ReadsCompleted: 10, WritesCompleted: 20}},
			Networks:    []NetDevStat{{Device: "eth0", RxBytes: 5000, TxBytes: 9000}},
			UptimeSec:   1234.5,
			FileFD:      FileFDStat{Allocated: 100, Maximum: 10000},
			Uname:       UnameInfo{Sysname: "Linux", Nodename: "test-host", Release: "6.10", Machine: "x86_64"},
		}
	}

	exp, err := NewExporterWithHostFunc(ctx, Config{
		ListenAddr:     ":8080",
		ScrapeInterval: 15 * time.Second,
		AuditInterval:  60 * time.Second,
		Version:        "1.4.0",
	}, &mockTelemetryDocker{}, fakeHost)
	if err != nil {
		t.Fatalf("NewExporterWithHostFunc failed: %v", err)
	}
	defer func() { _ = exp.Shutdown(context.Background()) }()

	exp.RefreshNow(ctx, true)
	exp.mu.Lock()
	if len(exp.containers) > 0 {
		exp.containers[0].NetSummary = netmon.QuickNetSummary{
			OK:             true,
			StateCounts:    map[string]int{"LISTEN": 1, "ESTABLISHED": 2},
			ExternalCount:  1,
			TCPRetransSegs: 7,
		}
	}
	exp.mu.Unlock()

	srv := NewServer(exp)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. /healthz
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Errorf("unexpected /healthz: code=%d body=%q", resp.StatusCode, string(body))
	}

	// 2. / (must be plain text, NO HTML web UI)
	resp, err = http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/plain") || strings.Contains(strings.ToLower(string(body)), "<html") {
		t.Errorf("expected plain text index without HTML UI, got ct=%q body=%q", resp.Header.Get("Content-Type"), string(body))
	}

	// 3. /metrics
	resp, err = http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics failed: %v", err)
	}
	metricsBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	metricsText := string(metricsBytes)

	requiredMetrics := []string{
		"node_cpu_seconds_total",
		"node_memory_MemTotal_bytes",
		"node_load1",
		"node_filesystem_size_bytes",
		"node_disk_read_bytes_total",
		"node_network_receive_bytes_total",
		"node_uptime_seconds",
		"node_uname_info",
		"container_cpu_usage_seconds_total",
		"container_cpu_usage_percent",
		"container_memory_working_set_bytes",
		"container_network_receive_bytes_total",
		"container_network_receive_errors_total",
		"container_network_transmit_errors_total",
		"container_network_receive_packets_dropped_total",
		"container_network_transmit_packets_dropped_total",
		"container_network_sockets",
		"container_network_external_connections",
		"container_network_tcp_retransmits_total",
		"container_fs_reads_bytes_total",
		"container_restarts_total",
		"container_oom_killed",
		"dockeretior_up",
		"dockeretior_autodoctor_health_score",
		"dockeretior_docker_storage_bytes",
	}
	for _, want := range requiredMetrics {
		if !strings.Contains(metricsText, want) {
			t.Errorf("missing expected Prometheus metric %q in /metrics output", want)
		}
	}
	for _, forbidden := range []string{"_seconds_seconds", "_bytes_bytes", "_total_total"} {
		if strings.Contains(metricsText, forbidden) {
			t.Errorf("found duplicated metric suffix %q in /metrics output", forbidden)
		}
	}
}

func TestNormalizeListenAddr(t *testing.T) {
	valid := map[string]string{
		"":               ":8080",
		"8080":           ":8080",
		" 9090 ":         ":9090",
		":9100":          ":9100",
		"127.0.0.1:9200": "127.0.0.1:9200",
		"[::1]:9300":     "[::1]:9300",
	}
	for in, want := range valid {
		got, err := NormalizeListenAddr(in)
		if err != nil {
			t.Errorf("NormalizeListenAddr(%q) unexpected error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeListenAddr(%q) = %q, want %q", in, got, want)
		}
	}

	invalid := []string{"0", "-1", "70000", "abc", "127.0.0.1:0", "127.0.0.1:abc", "127.0.0.1"}
	for _, in := range invalid {
		if got, err := NormalizeListenAddr(in); err == nil {
			t.Errorf("NormalizeListenAddr(%q) expected error, got %q", in, got)
		}
	}
}

func TestListenWithFallback(t *testing.T) {
	// Occupy a random local TCP port
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind blocker: %v", err)
	}
	defer blocker.Close()
	busyAddr := blocker.Addr().String()

	// autoFallback=false must return *PortInUseError with a free suggested address
	_, _, _, err = ListenWithFallback(busyAddr, false, 50)
	var inUse *PortInUseError
	if !errors.As(err, &inUse) {
		t.Fatalf("expected *PortInUseError, got %v", err)
	}
	if inUse.SuggestedAddr == "" || inUse.SuggestedAddr == busyAddr {
		t.Fatalf("expected free suggested address different from %s, got %q", busyAddr, inUse.SuggestedAddr)
	}

	// autoFallback=true binds another port and serves /healthz with X-Dockeretior-Version header
	ln, actualAddr, fellBack, err := ListenWithFallback(busyAddr, true, 50)
	if err != nil {
		t.Fatalf("ListenWithFallback autoFallback=true failed: %v", err)
	}
	if !fellBack || actualAddr == busyAddr {
		t.Fatalf("expected fallback from %s, got fellBack=%v actualAddr=%s", busyAddr, fellBack, actualAddr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	exp, err := NewExporterWithHostFunc(ctx, Config{
		ListenAddr:     actualAddr,
		ScrapeInterval: 15 * time.Second,
		AuditInterval:  60 * time.Second,
		Version:        "1.5.1",
	}, nil, func() HostSnapshot { return HostSnapshot{} })
	if err != nil {
		_ = ln.Close()
		t.Fatalf("NewExporterWithHostFunc failed: %v", err)
	}
	srv := NewServer(exp)
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(ctx, ln)
		close(done)
	}()

	resp, err := http.Get("http://" + actualAddr + "/healthz")
	if err != nil {
		cancel()
		<-done
		t.Fatalf("GET /healthz on fallback port failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get(VersionHeader) != "1.5.1" {
		t.Errorf("unexpected /healthz response: status=%d header=%q", resp.StatusCode, resp.Header.Get(VersionHeader))
	}
	cancel()
	<-done
}

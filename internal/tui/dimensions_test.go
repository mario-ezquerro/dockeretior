package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/system"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/compose"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/history"
	"github.com/mario-ezquerro/dockeretior/internal/netmon"
	"github.com/mario-ezquerro/dockeretior/internal/vtscreen"
	"github.com/mattn/go-runewidth"
)

func assertFitsBounds(t *testing.T, label, out string, w, h int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		visWidth := runewidth.StringWidth(stripANSI(line))
		if visWidth > w {
			t.Errorf("[%s %dx%d] Line %d exceeds width %d! visWidth=%d: %q", label, w, h, i, w, visWidth, line)
		}
	}
	if len(lines) > h {
		t.Errorf("[%s %dx%d] Total lines %d exceeds height %d!", label, w, h, len(lines), h)
	}
}

func TestDimensionsFit(t *testing.T) {
	containers := []types.Container{
		{ID: "60ee145d3271abcd", Names: []string{"/web-frontend"}, Image: "nginx:1.27-alpine", State: "running", Status: "Up 2 hours", Ports: []types.Port{{IP: "0.0.0.0", PublicPort: 80, PrivatePort: 80}}},
		{ID: "91ff22334455beef", Names: []string{"/api-backend-service"}, Image: "mycompany/api:latest", State: "paused", Status: "Up 10 min (Paused)"},
		{ID: "11aa22bb33cc44dd", Names: []string{"/postgres-db"}, Image: "postgres:16-alpine", State: "exited", Status: "Exited (137) 2 days ago"},
	}

	metrics := &docker.ContainerMetrics{
		ContainerID:  containers[0].ID,
		Name:         "web-frontend",
		State:        "running",
		IsRunning:    true,
		CPUPercent:   32.5,
		OnlineCPUs:   4,
		CPUSparkline: []float64{5, 10, 20, 32.5},
		MemUsage:     128 << 20,
		MemLimit:     1 << 30,
		MemPercent:   12.5,
		NetRxBytes:   2 << 20,
		NetTxBytes:   1 << 20,
		PIDs:         18,
		IPAddress:    "172.18.0.5",
		NetworkName:  "web",
		Ports:        "80->80",
		Uptime:       "Up 2 hours",
	}

	report := &autodoctor.HealthReport{
		HealthScore: 55,
		HealthLabel: "Crítico",
		HealthBadge: "🔴",
		GeneratedAt: time.Now(),
		Subsystems: []autodoctor.SubsystemStatus{
			{Name: "Docker Engine", Status: autodoctor.SeverityOK, Summary: "Docker v27.0.0, 4 CPUs"},
			{Name: "Seguridad", Status: autodoctor.SeverityCritical, Summary: "1 alerta crítica"},
		},
		TopActions: []autodoctor.Issue{
			{Severity: autodoctor.SeverityCritical, Title: "Privileged container", Target: "builder", RootCause: "privileged=true", Recommendation: "Remove flag"},
			{Severity: autodoctor.SeverityWarning, Title: "DB port exposed", Target: "postgres", RootCause: "0.0.0.0", Recommendation: "Bind to 127.0.0.1"},
		},
		Trends: []history.TrendFinding{
			{Target: "postgres", Metric: "Consumo de RAM", ChangeText: "+60%", IsWarning: true},
		},
		Storage: autodoctor.StorageAudit{TotalReclaimableBytes: 8 << 30},
	}

	ds := daemon.Status{
		Backend:       daemon.BackendSystemdSystem,
		UnitInstalled: true,
		UnitPath:      daemon.SystemUnitPath,
		Active:        true,
		ActiveState:   "active",
		Enabled:       true,
		EnabledState:  "enabled",
		PID:           1234,
		ListenAddr:    ":8080",
		MetricsURL:    "http://127.0.0.1:8080/metrics",
		HealthOK:      true,
		RawStatus:     "● dockeretior.service - Active (running)",
	}

	stack := &compose.ComposeStack{
		FileName: "docker-compose.yml",
		Services: map[string]compose.ServiceInfo{
			"api":      {Name: "api", Image: "mycompany/api:v1", Ports: []string{"8080:8080"}, DependsOn: []string{"postgres"}},
			"postgres": {Name: "postgres", Image: "postgres:16-alpine", Volumes: []string{"pg:/data"}},
		},
		Networks: []string{"internal"},
		Volumes:  []string{"pg"},
	}
	proj := &compose.ComposeProject{
		FileName: stack.FileName,
		Stack:    stack,
		Graph:    compose.BuildTopologyGraph(stack),
	}

	sysInfo := system.Info{
		ServerVersion:     "27.0.0",
		OperatingSystem:   "Rocky Linux 9",
		KernelVersion:     "5.14.0",
		Architecture:      "x86_64",
		Containers:        3,
		ContainersRunning: 2,
		ContainersStopped: 1,
		Images:            10,
		Driver:            "overlay2",
		NCPU:              4,
		MemTotal:          8 << 30,
	}

	np := NewNotepad(t.TempDir())
	np.lines = [][]rune{[]rune("linea 1 de prueba con texto bastante largo para comprobar el scroll horizontal en 80x24"), []rune("segunda línea con ñ y €")}
	np.filePath = "/etc/docker/daemon.json"
	np.dirty = true
	np.lastSearch = "texto"

	testSizes := []struct{ w, h int }{
		{80, 24},
		{90, 24},
		{100, 24},
		{100, 30},
		{120, 24},
		{120, 30},
		{140, 40},
	}

	longLog := strings.Repeat("2026-10-01T12:00:00Z INFO sample log entry with extra text for truncation testing\n", 40)
	longJSON := strings.Repeat("  \"key\": \"value with long content that should truncate cleanly\",\n", 40)
	longMetrics := strings.Repeat("container_cpu_usage_seconds_total{name=\"api\"} 42.5\n", 40)

	dsConflict := ds
	dsConflict.Active = false
	dsConflict.HealthOK = false
	dsConflict.PortOccupied = true
	dsConflict.SuggestedAddr = ":8081"

	netRep := &netmon.Report{
		ContainerID:    containers[0].ID,
		Name:           "web-frontend",
		Image:          "nginx:1.27-alpine",
		State:          "running",
		IsRunning:      true,
		PID:            4242,
		NetworkMode:    "web",
		Source:         netmon.SourceHostProc,
		SourceNote:     "Lectura directa /proc/4242/net",
		RxBytes:        2 << 20,
		TxBytes:        1 << 20,
		RxRateBps:      4096,
		TxRateBps:      2048,
		TotalRxDropped: 2,
		RxSparkline:    []float64{100, 400, 1200, 4096},
		TxSparkline:    []float64{50, 200, 800, 2048},
		StateCounts:    map[string]int{"LISTEN": 1, "ESTABLISHED": 2, "CLOSE_WAIT": 5, "TIME_WAIT": 3, "UNCONN": 1},
		ListenCount:    1,
		InboundCount:   1,
		OutboundCount:  1,
		ExternalCount:  1,
		Interfaces: []netmon.InterfaceInfo{
			{Name: "eth0", RxBytes: 2 << 20, TxBytes: 1 << 20, RxRateBps: 4096, TxRateBps: 2048, RxPackets: 120, TxPackets: 90, RxDropped: 2, IPv4: "172.18.0.5", Network: "web"},
		},
		Networks: []netmon.NetworkAttachment{
			{Name: "web", Driver: "bridge", IPv4: "172.18.0.5", Gateway: "172.18.0.1", Subnet: "172.18.0.0/16", MAC: "02:42:ac:12:00:05", Aliases: []string{"web"}, Peers: []string{"api (172.18.0.6)"}},
		},
		Ports: []netmon.PortBinding{
			{Proto: "tcp", ContainerPort: 80, HostIP: "0.0.0.0", HostPort: 80, Published: true, PublicExposure: true, ListenStatus: "ok"},
			{Proto: "tcp", ContainerPort: 8080, HostIP: "0.0.0.0", HostPort: 8080, Published: true, PublicExposure: true, ListenStatus: "loopback_only"},
		},
		DNS: netmon.DNSConfig{Hostname: "web-host", Nameservers: []string{"127.0.0.11"}, Search: []string{"local"}},
		Sockets: []netmon.SocketEntry{
			{Proto: "tcp", Direction: "LISTEN", LocalIP: "0.0.0.0", LocalPort: 80, RemoteIP: "0.0.0.0", State: "LISTEN", ServiceName: "HTTP", Process: "42/nginx"},
			{Proto: "tcp", Direction: "OUTBOUND", LocalIP: "172.18.0.5", LocalPort: 50000, RemoteIP: "8.8.8.8", RemotePort: 443, State: "ESTABLISHED", PeerLabel: "dns.google", ServiceName: "HTTPS", IsExternal: true},
		},
		Peers: []netmon.PeerSummary{
			{RemoteIP: "8.8.8.8", RemotePort: 443, PeerLabel: "dns.google", ServiceName: "HTTPS", Direction: "OUTBOUND", IsExternal: true, Established: 1, CloseWait: 5, Total: 6},
		},
		Routes: []netmon.RouteEntry{
			{Iface: "eth0", CIDR: "default", Gateway: "172.18.0.1", Flags: "UG", IsDefault: true},
		},
		ARP: []netmon.ARPEntry{
			{IP: "172.18.0.1", MAC: "02:42:ac:12:00:01", State: "REACHABLE", Device: "eth0", PeerLabel: "gw:web"},
		},
		SNMP:    netmon.SNMPStats{TCPActiveOpens: 10, TCPPassiveOpens: 20, TCPCurrEstab: 2, TCPRetransSegs: 4, DeltaRetrans: 1, UDPInDatagrams: 5, IPInReceives: 100},
		HasSNMP: true,
		Findings: []netmon.NetFinding{
			{Severity: netmon.SeverityCritical, Title: "Puerto publicado 8080/tcp solo escucha en loopback", Detail: "Detalle largo de prueba", Recommendation: "Escucha en 0.0.0.0"},
			{Severity: netmon.SeverityWarning, Title: "Paquetes descartados", Detail: "RX drop=2", Recommendation: "Revisa MTU"},
		},
	}

	for _, sz := range testSizes {
		sc := vtscreen.New(sz.w, sz.h)
		_, _ = sc.Write([]byte("\x1b[32muser@srv:~$\x1b[0m docker ps\r\n"))
		_, _ = sc.Write([]byte("CONTAINER ID   IMAGE          STATUS        NAMES\r\n"))
		_, _ = sc.Write([]byte("a1b2c3d4e5f6   nginx:alpine   Up 2 hours    web-ñ-界\r\n"))
		bg := sc.Snapshot()

		assertFitsBounds(t, "MainMenu", renderMainMenuView(1, ds, false, report, len(containers), nil, "Ready", false, nil, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "MainMenuConflict", renderMainMenuView(1, dsConflict, false, report, len(containers), nil, "Puerto ocupado", false, nil, sz.w, sz.h), sz.w, sz.h)
		overlayOut := renderMainMenuView(1, ds, false, report, len(containers), nil, "", true, bg, sz.w, sz.h)
		assertFitsBounds(t, "MainMenuOverlay", overlayOut, sz.w, sz.h)
		if !strings.Contains(overlayOut, "docker ps") {
			t.Errorf("[MainMenuOverlay %dx%d] expected live shell text 'docker ps' visible behind floating menu", sz.w, sz.h)
		}

		hdr := ncFillSpan(" DOCKERETIOR ", sz.w, ncTopBarStyle)
		ftr := RenderNCFunctionBar([]BottomBarItem{{Key: "Esc", Label: "Volver"}}, sz.w)
		assertFitsBounds(t, "MainMenuHelp", fitModalFrameBg(hdr, RenderHelpModal(sz.w), ftr, sz.w, sz.h, NCBlack), sz.w, sz.h)
		assertFitsBounds(t, "MainMenuOverlayHelp", fitModalFrameOverlay(RenderHelpModal(sz.w), ftr, bg, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "PortModal", fitModalFrameBg(hdr, renderPortModal("Puerto :8080 ocupado por otro proceso. Elige otro puerto libre:", "8081", sz.w), ftr, sz.w, sz.h, NCBlue), sz.w, sz.h)
		assertFitsBounds(t, "MainMenuOverlayPortModal", fitModalFrameOverlay(renderPortModal("Puerto :8080 ocupado:", "8081", sz.w), ftr, bg, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "DaemonLogs", renderDaemonView(ds, false, 0, longLog, 5, "Status ok", sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "DaemonConflict", renderDaemonView(dsConflict, false, 0, longLog, 0, "Conflicto", sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "DaemonMetrics", renderDaemonView(ds, false, 1, longMetrics, 5, "Status ok", sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "Dashboard", renderContainersDashboard(containers, 0, metrics, report, false, "Status message", false, false, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "HelpModal", renderContainersDashboard(containers, 0, metrics, report, false, "", false, true, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "DeleteModal", renderContainersDashboard(containers, 0, metrics, report, false, "", true, false, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "AutoDoctor", renderAutoDoctorView(report, false, "Test status", 0, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "ComposeFiles", renderComposeView("/srv/app", []compose.FileEntry{{Name: "docker-compose.yml", IsCompose: true, ServiceCount: 2}}, proj, 0, false, "", "", sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "ComposeTopology", renderComposeView("/srv/app", nil, proj, 0, true, "", "", sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "Logs", renderLogsView("web-frontend", longLog, 5, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "Inspect", renderInspectView(longJSON, 5, sz.w, sz.h), sz.w, sz.h)
		assertFitsBounds(t, "SystemInfo", renderSystemInfoView(sysInfo, sz.w, sz.h), sz.w, sz.h)

		np.modal = npModalNone
		assertFitsBounds(t, "Notepad", np.View(sz.w, sz.h), sz.w, sz.h)
		np.openBrowserModal()
		assertFitsBounds(t, "NotepadOpenModal", np.View(sz.w, sz.h), sz.w, sz.h)
		np.openModalInput(npModalSaveAs, "/tmp/demo.txt")
		assertFitsBounds(t, "NotepadSaveAsModal", np.View(sz.w, sz.h), sz.w, sz.h)
		np.openModalInput(npModalSearch, "texto")
		assertFitsBounds(t, "NotepadSearchModal", np.View(sz.w, sz.h), sz.w, sz.h)
		np.modal = npModalConfirmDiscard
		assertFitsBounds(t, "NotepadConfirmModal", np.View(sz.w, sz.h), sz.w, sz.h)

		assertFitsBounds(t, "NetworkEmpty", renderNetworkView(nil, false, 0, 0, 0, 0, false, 0, "", sz.w, sz.h), sz.w, sz.h)
		for tab := 0; tab < 4; tab++ {
			assertFitsBounds(t, "NetworkTab", renderNetworkView(netRep, false, 0, 3, tab, 0, true, 0, "OK", sz.w, sz.h), sz.w, sz.h)
		}
	}
}

func TestFormatCompactCount(t *testing.T) {
	cases := []struct {
		in   uint64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{12450, "12.4k"},
		{618420, "618.4k"},
		{2_500_000, "2.5M"},
		{3_200_000_000, "3.2G"},
	}
	for _, tc := range cases {
		if got := formatCompactCount(tc.in); got != tc.want {
			t.Errorf("formatCompactCount(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

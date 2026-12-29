package netmon

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/go-connections/nat"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
)

type mockNetDocker struct {
	inspects map[string]types.ContainerJSON
	metrics  map[string]*docker.ContainerMetrics
	networks []types.NetworkResource
	execOut  string
	execErr  error
	execHits int
}

func (m *mockNetDocker) ListContainers(context.Context, bool) ([]types.Container, error) {
	return nil, nil
}
func (m *mockNetDocker) RestartContainer(context.Context, string) error { return nil }
func (m *mockNetDocker) StopContainer(context.Context, string) error    { return nil }
func (m *mockNetDocker) StartContainer(context.Context, string) error   { return nil }
func (m *mockNetDocker) PauseContainer(context.Context, string) error   { return nil }
func (m *mockNetDocker) UnpauseContainer(context.Context, string) error { return nil }
func (m *mockNetDocker) RemoveContainer(context.Context, string, bool) error {
	return nil
}
func (m *mockNetDocker) InspectContainer(_ context.Context, id string) (types.ContainerJSON, error) {
	return m.inspects[id], nil
}
func (m *mockNetDocker) ListNetworks(context.Context) ([]types.NetworkResource, error) {
	return m.networks, nil
}
func (m *mockNetDocker) ExecCommand(_ context.Context, _ string, _ []string) (string, error) {
	m.execHits++
	return m.execOut, m.execErr
}
func (m *mockNetDocker) GetContainerLogs(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (m *mockNetDocker) FetchContainerLogs(context.Context, string, string) (string, error) {
	return "", nil
}
func (m *mockNetDocker) FetchContainerMetrics(_ context.Context, c types.Container) (*docker.ContainerMetrics, error) {
	if cm, ok := m.metrics[c.ID]; ok {
		return cm, nil
	}
	return &docker.ContainerMetrics{ContainerID: c.ID, IsRunning: c.State == "running"}, nil
}
func (m *mockNetDocker) ServerInfo(context.Context) (system.Info, error) { return system.Info{}, nil }
func (m *mockNetDocker) DiskUsage(context.Context) (types.DiskUsage, error) {
	return types.DiskUsage{}, nil
}
func (m *mockNetDocker) PruneUnused(context.Context) (uint64, error) { return 0, nil }
func (m *mockNetDocker) Close() error                                { return nil }

func TestParseProcNetSockets(t *testing.T) {
	// On little-endian x86_64/arm64 Linux: 0100007F=127.0.0.1, 020012AC=172.18.0.2, 030012AC=172.18.0.3, 08080808=8.8.8.8
	rawTCP := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1111 1 0000000000000000
   1: 020012AC:C350 030012AC:1538 01 0000000A:00000014 01:00000005 00000002  1000        0 2222 1 0000000000000000
   2: 020012AC:C351 08080808:01BB 08 00000000:00000000 00:00000000 00000000  1000        0 3333 1 0000000000000000
   bad line
`
	socks, err := ParseProcNetSockets(strings.NewReader(rawTCP), "tcp", false)
	if err != nil {
		t.Fatalf("ParseProcNetSockets tcp failed: %v", err)
	}
	if len(socks) != 3 {
		t.Fatalf("expected 3 tcp sockets, got %d", len(socks))
	}
	if socks[0].LocalIP != "127.0.0.1" || socks[0].LocalPort != 80 || socks[0].State != "LISTEN" || socks[0].Inode != 1111 {
		t.Errorf("unexpected sock[0]: %+v", socks[0])
	}
	if socks[1].LocalIP != "172.18.0.2" || socks[1].RemoteIP != "172.18.0.3" || socks[1].RemotePort != 5432 || socks[1].State != "ESTABLISHED" || socks[1].TxQueue != 10 || socks[1].RxQueue != 20 || socks[1].Retransmit != 2 {
		t.Errorf("unexpected sock[1]: %+v", socks[1])
	}
	if socks[2].RemoteIP != "8.8.8.8" || socks[2].RemotePort != 443 || socks[2].State != "CLOSE_WAIT" {
		t.Errorf("unexpected sock[2]: %+v", socks[2])
	}

	// IPv6 loopback and IPv4-mapped IPv6
	rawTCP6 := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 4444
   1: 0000000000000000FFFF0000020012AC:1F90 0000000000000000FFFF000001010101:9000 01 00000000:00000000 00:00000000 00000000 0 0 5555
`
	s6, err := ParseProcNetSockets(strings.NewReader(rawTCP6), "tcp6", true)
	if err != nil || len(s6) != 2 {
		t.Fatalf("ParseProcNetSockets tcp6 failed: %+v err=%v", s6, err)
	}
	if s6[0].LocalIP != "::1" || s6[0].LocalPort != 8080 {
		t.Errorf("expected ::1:8080, got %s:%d", s6[0].LocalIP, s6[0].LocalPort)
	}
	if s6[1].LocalIP != "172.18.0.2" || s6[1].RemoteIP != "1.1.1.1" {
		t.Errorf("expected mapped v4 172.18.0.2 -> 1.1.1.1, got %s -> %s", s6[1].LocalIP, s6[1].RemoteIP)
	}

	rawUDP := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0B00007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000 0 0 6666
`
	u, err := ParseProcNetSockets(strings.NewReader(rawUDP), "udp", false)
	if err != nil || len(u) != 1 || u[0].LocalIP != "127.0.0.11" || u[0].LocalPort != 53 || u[0].State != "UNCONN" {
		t.Fatalf("unexpected udp parse: %+v err=%v", u, err)
	}
}

func TestParseProcNetAuxiliaryTables(t *testing.T) {
	routeRaw := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	010012AC	0003	0	0	0	00000000	1500	0	0
eth0	000012AC	00000000	0001	0	0	0	0000FFFF	0	0	0
`
	routes, err := ParseProcNetRoute(strings.NewReader(routeRaw))
	if err != nil || len(routes) != 2 {
		t.Fatalf("routes failed: %+v err=%v", routes, err)
	}
	if !routes[0].IsDefault || routes[0].Gateway != "172.18.0.1" || routes[0].Flags != "UG" || routes[0].MTU != 1500 {
		t.Errorf("unexpected default route: %+v", routes[0])
	}
	if routes[1].CIDR != "172.18.0.0/16" || routes[1].Flags != "U" {
		t.Errorf("unexpected subnet route: %+v", routes[1])
	}

	arpRaw := `IP address       HW type     Flags       HW address            Mask     Device
172.18.0.1       0x1         0x2         02:42:5a:8c:10:01     *        eth0
172.18.0.99      0x1         0x0         00:00:00:00:00:00     *        eth0
`
	arps, err := ParseProcNetARP(strings.NewReader(arpRaw))
	if err != nil || len(arps) != 2 {
		t.Fatalf("arp failed: %+v err=%v", arps, err)
	}
	if arps[0].State != "REACHABLE" || arps[1].State != "INCOMPLETE" {
		t.Errorf("unexpected arp states: %+v", arps)
	}

	snmpRaw := `Ip: Forwarding DefaultTTL InReceives OutRequests InDiscards OutDiscards OutNoRoutes
Ip: 0 64 1000 900 1 2 3
Tcp: ActiveOpens PassiveOpens AttemptFails EstabResets CurrEstab InSegs OutSegs RetransSegs InErrs OutRsts
Tcp: 50 30 4 2 5 800 600 18 1 7
Udp: InDatagrams OutDatagrams InErrors NoPorts
Udp: 120 110 2 3
Icmp: InMsgs OutMsgs InErrors
Icmp: 10 9 1
`
	snmp, err := ParseProcNetSNMP(strings.NewReader(snmpRaw))
	if err != nil {
		t.Fatalf("snmp failed: %v", err)
	}
	if snmp.TCPRetransSegs != 18 || snmp.TCPAttemptFails != 4 || snmp.TCPOutRsts != 7 || snmp.UDPNoPorts != 3 || snmp.IPOutNoRoutes != 3 || snmp.ICMPInMsgs != 10 {
		t.Errorf("unexpected snmp: %+v", snmp)
	}

	devRaw := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
  eth0: 1024 10 1 2 0 0 0 0 2048 20 3 4 0 0 0 0
`
	devs, err := ParseProcNetDev(strings.NewReader(devRaw))
	if err != nil || devs["eth0"].RxBytes != 1024 || devs["eth0"].TxBytes != 2048 || devs["eth0"].RxDropped != 2 || devs["eth0"].TxDropped != 4 {
		t.Fatalf("dev parse failed: %+v err=%v", devs, err)
	}

	ns, search, opts := ParseResolvConf(strings.NewReader("# comment\nnameserver 127.0.0.11\nsearch app.local svc.local\noptions ndots:0\n"))
	if len(ns) != 1 || ns[0] != "127.0.0.11" || len(search) != 2 || len(opts) != 1 {
		t.Fatalf("resolv.conf failed: ns=%v search=%v opts=%v", ns, search, opts)
	}
}

func TestIsExternalIP(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{"0.0.0.0", false},
		{"::", false},
		{"127.0.0.1", false},
		{"::1", false},
		{"10.0.0.5", false},
		{"172.18.0.2", false},
		{"192.168.1.10", false},
		{"169.254.1.1", false},
		{"224.0.0.1", false},
		{"fc00::1", false},
		{"::ffff:172.18.0.3", false},
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"::ffff:8.8.4.4", true},
		{"2606:4700:4700::1111", true},
		{"not-an-ip", false},
	}
	for _, tc := range tests {
		if got := IsExternalIP(tc.ip); got != tc.want {
			t.Errorf("IsExternalIP(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestWellKnownService(t *testing.T) {
	if got := WellKnownService(3000); got != "" {
		t.Errorf("expected empty label for generic port 3000, got %q", got)
	}
	if got := WellKnownService(5000); got != "" {
		t.Errorf("expected empty label for generic port 5000, got %q", got)
	}
	if got := WellKnownService(5432); got != "PostgreSQL" {
		t.Errorf("expected PostgreSQL for port 5432, got %q", got)
	}
}

func TestAnalyzeContainerDiagnosticsAndPeerResolution(t *testing.T) {
	apiContainer := types.Container{
		ID:    "api1111111112222",
		Names: []string{"/api"},
		Image: "my/api:1.0",
		State: "running",
		Ports: []types.Port{
			{IP: "0.0.0.0", PublicPort: 8080, PrivatePort: 8080, Type: "tcp"},
			{IP: "0.0.0.0", PublicPort: 5432, PrivatePort: 5432, Type: "tcp"},
		},
		NetworkSettings: &types.SummaryNetworkSettings{
			Networks: map[string]*network.EndpointSettings{
				"appnet": {IPAddress: "172.18.0.2", Gateway: "172.18.0.1"},
			},
		},
	}
	pgContainer := types.Container{
		ID:    "pg33333333334444",
		Names: []string{"/postgres"},
		State: "running",
		NetworkSettings: &types.SummaryNetworkSettings{
			Networks: map[string]*network.EndpointSettings{
				"appnet": {IPAddress: "172.18.0.3"},
			},
		},
	}

	mock := &mockNetDocker{
		inspects: map[string]types.ContainerJSON{
			apiContainer.ID: {
				ContainerJSONBase: &types.ContainerJSONBase{
					ID:         apiContainer.ID,
					State:      &types.ContainerState{Running: true, Status: "running", Pid: 4242},
					HostConfig: &container.HostConfig{NetworkMode: "appnet"},
				},
				Config: &container.Config{Hostname: "api-host"},
				NetworkSettings: &types.NetworkSettings{
					NetworkSettingsBase: types.NetworkSettingsBase{
						Ports: nat.PortMap{
							"8080/tcp": {{HostIP: "0.0.0.0", HostPort: "8080"}},
							"5432/tcp": {{HostIP: "0.0.0.0", HostPort: "5432"}},
							"9090/tcp": {{HostIP: "0.0.0.0", HostPort: "9090"}},
						},
					},
					Networks: map[string]*network.EndpointSettings{
						"appnet": {IPAddress: "172.18.0.2", Gateway: "172.18.0.1", NetworkID: "net1234567890"},
					},
				},
			},
		},
		metrics: map[string]*docker.ContainerMetrics{
			apiContainer.ID: {
				ContainerID:  apiContainer.ID,
				IsRunning:    true,
				NetRxBytes:   10000,
				NetTxBytes:   20000,
				NetRxDropped: 3,
				NetworkInterfaces: map[string]docker.NetworkInterfaceMetrics{
					"eth0": {RxBytes: 10000, TxBytes: 20000, RxPackets: 100, TxPackets: 120, RxDropped: 3},
				},
			},
		},
		networks: []types.NetworkResource{
			{
				Name:   "appnet",
				ID:     "net1234567890",
				Driver: "bridge",
				IPAM:   network.IPAM{Config: []network.IPAMConfig{{Subnet: "172.18.0.0/16", Gateway: "172.18.0.1"}}},
				Containers: map[string]types.EndpointResource{
					apiContainer.ID: {Name: "api", IPv4Address: "172.18.0.2/16"},
					pgContainer.ID:  {Name: "postgres", IPv4Address: "172.18.0.3/16"},
				},
			},
		},
	}

	// Build 5 CLOSE_WAIT sockets + 1 loopback_only (8080) + 1 outbound to postgres (5432) + 1 outbound to 8.8.8.8:443 + 1 inbound to 8080
	// Notice 9090 has NO listening socket (not_listening), 5432 is exposed on 0.0.0.0 (sensitive port), and 8080 listens only on 127.0.0.1 (loopback_only).
	tcpRaw := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 100
   1: 020012AC:C001 030012AC:1538 01 00000000:00000000 00:00000000 00000000 0 0 101
   2: 020012AC:1F90 010012AC:A000 01 00000000:00000000 00:00000000 00000000 0 0 102
   3: 020012AC:C002 08080808:01BB 08 00000000:00000000 00:00000000 00000000 0 0 103
   4: 020012AC:C003 08080808:01BB 08 00000000:00000000 00:00000000 00000000 0 0 104
   5: 020012AC:C004 08080808:01BB 08 00000000:00000000 00:00000000 00000000 0 0 105
   6: 020012AC:C005 08080808:01BB 08 00000000:00000000 00:00000000 00000000 0 0 106
   7: 020012AC:C006 08080808:01BB 08 00000000:00000000 00:00000000 00000000 0 0 107
`
	snmpRaw := `Tcp: ActiveOpens PassiveOpens AttemptFails EstabResets CurrEstab InSegs OutSegs RetransSegs InErrs OutRsts
Tcp: 20 10 2 0 2 500 200 15 0 1
`
	a := NewAnalyzer()
	a.readNS = func(context.Context, docker.API, string, int) (*NamespaceSnapshot, bool) {
		return &NamespaceSnapshot{
			TCP:        tcpRaw,
			SNMP:       snmpRaw,
			ResolvConf: "nameserver 127.0.0.11\n",
			Source:     SourceHostProc,
			Note:       "test /proc",
			InodeProcs: map[uint64]string{100: "42/api-srv"},
		}, true
	}

	rep, err := a.AnalyzeContainer(context.Background(), mock, apiContainer, []types.Container{apiContainer, pgContainer}, false)
	if err != nil {
		t.Fatalf("AnalyzeContainer failed: %v", err)
	}

	// Verify peer resolution & directions
	var foundPG, foundGW, foundListen bool
	for _, s := range rep.Sockets {
		if s.RemoteIP == "172.18.0.3" && s.PeerLabel == "postgres" && s.Direction == "OUTBOUND" && s.ServiceName == "PostgreSQL" {
			foundPG = true
		}
		if s.RemoteIP == "172.18.0.1" && strings.Contains(s.PeerLabel, "gw:appnet") && s.Direction == "INBOUND" {
			foundGW = true
		}
		if s.State == "LISTEN" && s.LocalPort == 8080 && s.Process == "42/api-srv" {
			foundListen = true
		}
	}
	if !foundPG || !foundGW || !foundListen {
		t.Fatalf("missing expected sockets: pg=%t gw=%t listen=%t", foundPG, foundGW, foundListen)
	}
	if rep.ExternalCount != 5 {
		t.Errorf("expected ExternalCount=5, got %d", rep.ExternalCount)
	}

	// Verify port listen statuses
	statusByPort := make(map[uint16]string)
	for _, p := range rep.Ports {
		statusByPort[p.ContainerPort] = p.ListenStatus
	}
	if statusByPort[8080] != "loopback_only" {
		t.Errorf("expected 8080 loopback_only, got %q", statusByPort[8080])
	}
	if statusByPort[9090] != "not_listening" {
		t.Errorf("expected 9090 not_listening, got %q", statusByPort[9090])
	}

	// Verify key findings
	var gotLoopback, gotNotListening, gotRetrans, gotDrop, gotCloseWait, gotSensitive bool
	for _, f := range rep.Findings {
		switch {
		case strings.Contains(f.Title, "loopback"):
			gotLoopback = true
		case strings.Contains(f.Title, "sin socket en escucha"):
			gotNotListening = true
		case strings.Contains(f.Title, "Retransmisiones TCP"):
			gotRetrans = true
		case strings.Contains(f.Title, "descartados"):
			gotDrop = true
		case strings.Contains(f.Title, "CLOSE_WAIT"):
			gotCloseWait = true
		case strings.Contains(f.Title, "PostgreSQL"):
			gotSensitive = true
		}
	}
	if !gotLoopback || !gotNotListening || !gotRetrans || !gotDrop || !gotCloseWait || !gotSensitive {
		t.Errorf("missing expected findings: loopback=%t notListen=%t retrans=%t drop=%t cw=%t sensitive=%t; all=%+v",
			gotLoopback, gotNotListening, gotRetrans, gotDrop, gotCloseWait, gotSensitive, rep.Findings)
	}

	cli := RenderCLIReport(rep)
	if !strings.Contains(cli, "postgres") || !strings.Contains(cli, "[EXT]") {
		t.Errorf("unexpected CLI report: %s", cli)
	}
}

func TestAnalyzeContainerStoppedAndExecFallback(t *testing.T) {
	stopped := types.Container{ID: "stop123", Names: []string{"/old"}, State: "exited"}
	mock := &mockNetDocker{
		inspects: map[string]types.ContainerJSON{
			"stop123": {ContainerJSONBase: &types.ContainerJSONBase{ID: "stop123", State: &types.ContainerState{Running: false, Status: "exited"}}},
		},
	}
	a := NewAnalyzer()
	rep, err := a.AnalyzeContainer(context.Background(), mock, stopped, []types.Container{stopped}, false)
	if err != nil {
		t.Fatalf("stopped AnalyzeContainer failed: %v", err)
	}
	if rep.Source != SourceStopped || rep.IsRunning {
		t.Errorf("expected SourceStopped, got %s (running=%t)", rep.Source, rep.IsRunning)
	}

	// Exec fallback test
	mock.execOut = "===TCP===\n  sl  local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n   0: 00000000:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 99\n===RESOLV===\nnameserver 1.1.1.1\n"
	snap, ok := readExecProcNet(context.Background(), mock, "run123")
	if !ok || snap.Source != SourceContainerExec || mock.execHits != 1 {
		t.Fatalf("exec fallback failed: ok=%t snap=%+v hits=%d", ok, snap, mock.execHits)
	}
	socks, err := ParseProcNetSockets(strings.NewReader(snap.TCP), "tcp", false)
	if err != nil || len(socks) != 1 || socks[0].LocalPort != 80 {
		t.Errorf("unexpected exec sockets: %+v err=%v", socks, err)
	}
}

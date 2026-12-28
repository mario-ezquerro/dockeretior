package netmon

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
)

type ifaceSample struct {
	rxBytes uint64
	txBytes uint64
	at      time.Time
}

type dnsCacheEntry struct {
	host      string
	expiresAt time.Time
}

// Analyzer inspects container network namespaces, resolves peers, computes rates/deltas,
// and detects connectivity or performance anomalies.
type Analyzer struct {
	mu         sync.Mutex
	prevSNMP   map[string]SNMPStats
	prevIfaces map[string]ifaceSample
	dnsCache   map[string]dnsCacheEntry
	readNS     func(ctx context.Context, cli docker.API, containerID string, pid int) (*NamespaceSnapshot, bool)
}

// NewAnalyzer creates a thread-safe network Analyzer.
func NewAnalyzer() *Analyzer {
	return &Analyzer{
		prevSNMP:   make(map[string]SNMPStats),
		prevIfaces: make(map[string]ifaceSample),
		dnsCache:   make(map[string]dnsCacheEntry),
	}
}

func defaultReadNS(ctx context.Context, cli docker.API, containerID string, pid int) (*NamespaceSnapshot, bool) {
	if snap, ok := readHostProcNet(pid); ok {
		return snap, true
	}
	return readExecProcNet(ctx, cli, containerID)
}

var sensitiveExposedPorts = map[uint16]string{
	2375:  "Docker API sin TLS",
	2379:  "etcd",
	3306:  "MySQL/MariaDB",
	5432:  "PostgreSQL",
	5672:  "RabbitMQ",
	6379:  "Redis",
	9200:  "Elasticsearch",
	11211: "Memcached",
	27017: "MongoDB",
}

func containerDisplayName(c types.Container) string {
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	if len(c.ID) > 12 {
		return c.ID[:12]
	}
	return c.ID
}

// AnalyzeContainer performs a full network analysis for target using Docker API plus
// direct /proc/<pid>/net (Linux) or exec fallback (macOS / remote Docker / hidepid).
func (a *Analyzer) AnalyzeContainer(
	ctx context.Context,
	cli docker.API,
	target types.Container,
	allContainers []types.Container,
	resolveDNS bool,
) (*Report, error) {
	if cli == nil {
		return nil, fmt.Errorf("cliente Docker no disponible")
	}
	now := time.Now()
	name := containerDisplayName(target)
	rep := &Report{
		ContainerID: target.ID,
		Name:        name,
		Image:       target.Image,
		State:       target.State,
		IsRunning:   strings.EqualFold(target.State, "running"),
		CollectedAt: now,
		StateCounts: make(map[string]int),
		ResolveDNS:  resolveDNS,
		Source:      SourceStopped,
		SourceNote:  "Contenedor detenido (solo metadatos Docker)",
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	insp, inspErr := cli.InspectContainer(reqCtx, target.ID)
	metrics, _ := cli.FetchContainerMetrics(reqCtx, target)
	networks, _ := cli.ListNetworks(reqCtx)

	netByName := make(map[string]types.NetworkResource, len(networks))
	for _, nr := range networks {
		netByName[nr.Name] = nr
	}

	// Build IP -> peer label map across all containers and Docker networks.
	ipLabels := map[string]string{
		"127.0.0.1":  "loopback",
		"::1":        "loopback",
		"127.0.0.11": "docker-dns",
	}
	for _, nr := range networks {
		for _, cfg := range nr.IPAM.Config {
			if cfg.Gateway != "" {
				ipLabels[cfg.Gateway] = fmt.Sprintf("gw:%s", nr.Name)
			}
		}
		for _, ep := range nr.Containers {
			ip := stripCIDR(ep.IPv4Address)
			if ip != "" && ep.Name != "" {
				ipLabels[ip] = ep.Name
			}
			ip6 := stripCIDR(ep.IPv6Address)
			if ip6 != "" && ep.Name != "" {
				ipLabels[ip6] = ep.Name
			}
		}
	}
	for _, c := range allContainers {
		cName := containerDisplayName(c)
		if c.NetworkSettings != nil {
			for _, ns := range c.NetworkSettings.Networks {
				if ns == nil {
					continue
				}
				if ns.IPAddress != "" {
					ipLabels[ns.IPAddress] = cName
				}
				if ns.GlobalIPv6Address != "" {
					ipLabels[ns.GlobalIPv6Address] = cName
				}
				if ns.Gateway != "" {
					if _, exists := ipLabels[ns.Gateway]; !exists {
						ipLabels[ns.Gateway] = "gateway"
					}
				}
			}
		}
	}

	// Populate inspect-derived metadata (PID, NetworkMode, Networks, DNS, Ports).
	if inspErr == nil && insp.ContainerJSONBase != nil {
		if insp.State != nil {
			rep.PID = insp.State.Pid
			rep.IsRunning = insp.State.Running
			if insp.State.Status != "" {
				rep.State = insp.State.Status
			}
		}
		if insp.HostConfig != nil {
			rep.NetworkMode = string(insp.HostConfig.NetworkMode)
			rep.DNS.Nameservers = append(rep.DNS.Nameservers, insp.HostConfig.DNS...)
			rep.DNS.Search = append(rep.DNS.Search, insp.HostConfig.DNSSearch...)
			rep.DNS.Options = append(rep.DNS.Options, insp.HostConfig.DNSOptions...)
			rep.DNS.ExtraHosts = append(rep.DNS.ExtraHosts, insp.HostConfig.ExtraHosts...)
		}
		if insp.Config != nil {
			rep.DNS.Hostname = insp.Config.Hostname
			rep.DNS.Domainname = insp.Config.Domainname
		}
		if insp.NetworkSettings != nil {
			netNames := make([]string, 0, len(insp.NetworkSettings.Networks))
			for nName := range insp.NetworkSettings.Networks {
				netNames = append(netNames, nName)
			}
			sort.Strings(netNames)
			for _, nName := range netNames {
				ep := insp.NetworkSettings.Networks[nName]
				if ep == nil {
					continue
				}
				att := NetworkAttachment{
					Name:      nName,
					NetworkID: shortID(ep.NetworkID),
					IPv4:      ep.IPAddress,
					IPv6:      ep.GlobalIPv6Address,
					Gateway:   ep.Gateway,
					MAC:       ep.MacAddress,
					Aliases:   append([]string(nil), ep.Aliases...),
				}
				if nr, ok := netByName[nName]; ok {
					att.Driver = nr.Driver
					att.Internal = nr.Internal
					if len(nr.IPAM.Config) > 0 {
						att.Subnet = nr.IPAM.Config[0].Subnet
						if att.Gateway == "" {
							att.Gateway = nr.IPAM.Config[0].Gateway
						}
					}
					for cID, peerEP := range nr.Containers {
						if cID == target.ID || peerEP.Name == "" || peerEP.Name == name {
							continue
						}
						peerIP := stripCIDR(peerEP.IPv4Address)
						if peerIP != "" {
							att.Peers = append(att.Peers, fmt.Sprintf("%s (%s)", peerEP.Name, peerIP))
						} else {
							att.Peers = append(att.Peers, peerEP.Name)
						}
					}
					sort.Strings(att.Peers)
				}
				if att.IPv4 != "" {
					ipLabels[att.IPv4] = name
				}
				rep.Networks = append(rep.Networks, att)
			}
			rep.Ports = extractPortBindings(insp, target)
		}
	} else {
		rep.Ports = extractPortBindings(types.ContainerJSON{}, target)
	}

	// Copy aggregate metrics if available.
	ifaceStats := make(map[string]docker.NetworkInterfaceMetrics)
	if metrics != nil {
		rep.RxBytes = metrics.NetRxBytes
		rep.TxBytes = metrics.NetTxBytes
		rep.RxRateBps = metrics.NetRxRateBps
		rep.TxRateBps = metrics.NetTxRateBps
		rep.RxPktsPerSec = metrics.NetRxPktsPerSec
		rep.TxPktsPerSec = metrics.NetTxPktsPerSec
		rep.TotalRxErrors = metrics.NetRxErrors
		rep.TotalTxErrors = metrics.NetTxErrors
		rep.TotalRxDropped = metrics.NetRxDropped
		rep.TotalTxDropped = metrics.NetTxDropped
		rep.RxSparkline = append([]float64(nil), metrics.NetRxSparkline...)
		rep.TxSparkline = append([]float64(nil), metrics.NetTxSparkline...)
		for k, v := range metrics.NetworkInterfaces {
			ifaceStats[k] = v
		}
	}

	// Read live kernel network tables when running.
	var snap *NamespaceSnapshot
	var hasNS bool
	if rep.IsRunning {
		readerFn := a.readNS
		if readerFn == nil {
			readerFn = defaultReadNS
		}
		snap, hasNS = readerFn(reqCtx, cli, target.ID, rep.PID)
		if hasNS && snap != nil {
			rep.Source = snap.Source
			rep.SourceNote = snap.Note
		} else {
			rep.Source = SourceDockerAPIOnly
			rep.SourceNote = "Sin acceso a /proc/net (solo API Docker y estadísticas de interfaz)"
		}
	}

	if hasNS && snap != nil {
		if snap.ResolvConf != "" {
			ns, search, opts := ParseResolvConf(strings.NewReader(snap.ResolvConf))
			if len(ns) > 0 {
				rep.DNS.Nameservers = ns
			}
			if len(search) > 0 {
				rep.DNS.Search = search
			}
			if len(opts) > 0 {
				rep.DNS.Options = opts
			}
		}

		// Merge /proc/net/dev interfaces if Docker stats missed any.
		if snap.Dev != "" {
			if devStats, err := ParseProcNetDev(strings.NewReader(snap.Dev)); err == nil {
				for ifName, ds := range devStats {
					if _, exists := ifaceStats[ifName]; !exists {
						ifaceStats[ifName] = ds
					}
				}
			}
		}

		// Parse TCP/UDP sockets.
		var rawSockets []SocketEntry
		for _, spec := range []struct {
			raw   string
			proto string
			ipv6  bool
		}{
			{snap.TCP, "tcp", false},
			{snap.TCP6, "tcp6", true},
			{snap.UDP, "udp", false},
			{snap.UDP6, "udp6", true},
		} {
			if strings.TrimSpace(spec.raw) == "" {
				continue
			}
			parsed, err := ParseProcNetSockets(strings.NewReader(spec.raw), spec.proto, spec.ipv6)
			if err == nil {
				rawSockets = append(rawSockets, parsed...)
			}
		}

		// Index container listening ports & declared container ports for inbound/outbound detection.
		listenPorts := make(map[uint16]bool)
		for _, s := range rawSockets {
			if s.State == "LISTEN" {
				listenPorts[s.LocalPort] = true
			}
		}
		for _, pb := range rep.Ports {
			if pb.ContainerPort > 0 {
				listenPorts[pb.ContainerPort] = true
			}
		}

		dnsLookups := 0
		for i := range rawSockets {
			s := &rawSockets[i]
			if snap.InodeProcs != nil && s.Inode > 0 {
				s.Process = snap.InodeProcs[s.Inode]
			}
			rep.StateCounts[s.State]++

			switch {
			case s.State == "LISTEN":
				s.Direction = "LISTEN"
				s.ServiceName = WellKnownService(s.LocalPort)
				rep.ListenCount++
			case strings.HasPrefix(s.Proto, "udp") && s.State == "UNCONN":
				s.Direction = "UDP"
				s.ServiceName = WellKnownService(s.LocalPort)
			default:
				if listenPorts[s.LocalPort] {
					s.Direction = "INBOUND"
					s.ServiceName = WellKnownService(s.LocalPort)
					rep.InboundCount++
				} else {
					s.Direction = "OUTBOUND"
					s.ServiceName = WellKnownService(s.RemotePort)
					if s.ServiceName == "" {
						s.ServiceName = WellKnownService(s.LocalPort)
					}
					rep.OutboundCount++
				}
			}

			if !isWildcardIP(s.RemoteIP) {
				if lbl, ok := ipLabels[s.RemoteIP]; ok {
					s.PeerLabel = lbl
				}
				s.IsExternal = IsExternalIP(s.RemoteIP)
				if s.IsExternal && s.Direction != "LISTEN" {
					rep.ExternalCount++
				}
				if resolveDNS && s.IsExternal && s.PeerLabel == "" && dnsLookups < 10 {
					host, lookedUp := a.lookupPTR(ctx, s.RemoteIP)
					if lookedUp {
						dnsLookups++
					}
					if host != "" {
						s.PeerLabel = host
					}
				}
			}
		}

		sortSockets(rawSockets)
		rep.Sockets = rawSockets
		rep.Peers = aggregatePeers(rawSockets)

		if snap.Route != "" {
			if routes, err := ParseProcNetRoute(strings.NewReader(snap.Route)); err == nil {
				rep.Routes = routes
			}
		}
		if snap.ARP != "" {
			if arps, err := ParseProcNetARP(strings.NewReader(snap.ARP)); err == nil {
				for i := range arps {
					if lbl, ok := ipLabels[arps[i].IP]; ok {
						arps[i].PeerLabel = lbl
					}
				}
				rep.ARP = arps
			}
		}
		if snap.SNMP != "" {
			if snmp, err := ParseProcNetSNMP(strings.NewReader(snap.SNMP)); err == nil {
				a.mu.Lock()
				if prev, ok := a.prevSNMP[target.ID]; ok {
					if snmp.TCPRetransSegs >= prev.TCPRetransSegs {
						snmp.DeltaRetrans = snmp.TCPRetransSegs - prev.TCPRetransSegs
					}
					if snmp.TCPAttemptFails >= prev.TCPAttemptFails {
						snmp.DeltaAttemptFails = snmp.TCPAttemptFails - prev.TCPAttemptFails
					}
					if snmp.TCPOutRsts >= prev.TCPOutRsts {
						snmp.DeltaOutRsts = snmp.TCPOutRsts - prev.TCPOutRsts
					}
				}
				a.prevSNMP[target.ID] = snmp
				a.mu.Unlock()
				rep.SNMP = snmp
				rep.HasSNMP = true
			}
		}
	}

	// Build sorted InterfaceInfo slice with per-interface live throughput rates.
	ifNames := make([]string, 0, len(ifaceStats))
	for ifName := range ifaceStats {
		ifNames = append(ifNames, ifName)
	}
	sort.Strings(ifNames)
	a.mu.Lock()
	for _, ifName := range ifNames {
		st := ifaceStats[ifName]
		key := target.ID + "|" + ifName
		var rxBps, txBps float64
		if prev, ok := a.prevIfaces[key]; ok {
			dt := now.Sub(prev.at).Seconds()
			if dt >= 0.05 {
				if st.RxBytes >= prev.rxBytes {
					rxBps = float64(st.RxBytes-prev.rxBytes) / dt
				}
				if st.TxBytes >= prev.txBytes {
					txBps = float64(st.TxBytes-prev.txBytes) / dt
				}
			}
		}
		a.prevIfaces[key] = ifaceSample{rxBytes: st.RxBytes, txBytes: st.TxBytes, at: now}

		info := InterfaceInfo{
			Name:      ifName,
			RxBytes:   st.RxBytes,
			TxBytes:   st.TxBytes,
			RxRateBps: rxBps,
			TxRateBps: txBps,
			RxPackets: st.RxPackets,
			TxPackets: st.TxPackets,
			RxErrors:  st.RxErrors,
			TxErrors:  st.TxErrors,
			RxDropped: st.RxDropped,
			TxDropped: st.TxDropped,
		}
		if ifName == "lo" {
			info.IPv4 = "127.0.0.1"
			info.Network = "loopback"
		} else if len(rep.Networks) > 0 && (ifName == "eth0" || len(rep.Networks) == 1) {
			info.IPv4 = rep.Networks[0].IPv4
			info.MAC = rep.Networks[0].MAC
			info.Network = rep.Networks[0].Name
		}
		rep.Interfaces = append(rep.Interfaces, info)
	}
	a.mu.Unlock()

	// Cross-check published ports against real listening sockets.
	evaluatePortBindings(rep, hasNS)

	// Run automated diagnostics.
	rep.Findings = generateFindings(rep, hasNS)

	return rep, nil
}

func (a *Analyzer) lookupPTR(ctx context.Context, ip string) (host string, queried bool) {
	now := time.Now()
	a.mu.Lock()
	if entry, ok := a.dnsCache[ip]; ok && now.Before(entry.expiresAt) {
		a.mu.Unlock()
		return entry.host, false
	}
	a.mu.Unlock()

	lookupCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(lookupCtx, ip)
	if err == nil && len(names) > 0 {
		host = strings.TrimSuffix(names[0], ".")
	}

	a.mu.Lock()
	a.dnsCache[ip] = dnsCacheEntry{
		host:      host,
		expiresAt: now.Add(5 * time.Minute),
	}
	a.mu.Unlock()
	return host, true
}

func extractPortBindings(insp types.ContainerJSON, target types.Container) []PortBinding {
	var out []PortBinding
	seen := make(map[string]bool)

	if insp.NetworkSettings != nil {
		for portSpec, bindings := range insp.NetworkSettings.Ports {
			spec := string(portSpec)
			parts := strings.SplitN(spec, "/", 2)
			cPort, _ := strconv.ParseUint(parts[0], 10, 16)
			proto := "tcp"
			if len(parts) == 2 && parts[1] != "" {
				proto = strings.ToLower(parts[1])
			}
			if len(bindings) == 0 {
				key := fmt.Sprintf("%s/%d/none", proto, cPort)
				if !seen[key] {
					seen[key] = true
					out = append(out, PortBinding{
						Proto:         proto,
						ContainerPort: uint16(cPort),
						Published:     false,
						ListenStatus:  "unknown",
					})
				}
				continue
			}
			for _, b := range bindings {
				hPort, _ := strconv.ParseUint(b.HostPort, 10, 16)
				hostIP := b.HostIP
				if hostIP == "" {
					hostIP = "0.0.0.0"
				}
				key := fmt.Sprintf("%s/%d/%s/%d", proto, cPort, hostIP, hPort)
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, PortBinding{
					Proto:          proto,
					ContainerPort:  uint16(cPort),
					HostIP:         hostIP,
					HostPort:       uint16(hPort),
					Published:      hPort > 0,
					PublicExposure: hPort > 0 && (hostIP == "0.0.0.0" || hostIP == "::"),
					ListenStatus:   "unknown",
				})
			}
		}
	}

	// Fallback / supplement from Container list summary.
	for _, p := range target.Ports {
		proto := strings.ToLower(p.Type)
		if proto == "" {
			proto = "tcp"
		}
		hostIP := p.IP
		if p.PublicPort > 0 && hostIP == "" {
			hostIP = "0.0.0.0"
		}
		key := fmt.Sprintf("%s/%d/%s/%d", proto, p.PrivatePort, hostIP, p.PublicPort)
		if p.PublicPort == 0 {
			key = fmt.Sprintf("%s/%d/none", proto, p.PrivatePort)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, PortBinding{
			Proto:          proto,
			ContainerPort:  p.PrivatePort,
			HostIP:         hostIP,
			HostPort:       p.PublicPort,
			Published:      p.PublicPort > 0,
			PublicExposure: p.PublicPort > 0 && (hostIP == "0.0.0.0" || hostIP == "::"),
			ListenStatus:   "unknown",
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Published != out[j].Published {
			return out[i].Published
		}
		if out[i].ContainerPort != out[j].ContainerPort {
			return out[i].ContainerPort < out[j].ContainerPort
		}
		return out[i].HostIP < out[j].HostIP
	})
	return out
}

func evaluatePortBindings(rep *Report, hasNS bool) {
	for i := range rep.Ports {
		pb := &rep.Ports[i]
		if !hasNS {
			pb.ListenStatus = "unknown"
			continue
		}
		isUDP := pb.Proto == "udp"
		foundNonLoopback := false
		foundLoopback := false
		for _, s := range rep.Sockets {
			sUDP := strings.HasPrefix(s.Proto, "udp")
			if sUDP != isUDP || s.LocalPort != pb.ContainerPort {
				continue
			}
			if !isUDP && s.State != "LISTEN" {
				continue
			}
			if s.LocalIP == "127.0.0.1" || s.LocalIP == "::1" {
				foundLoopback = true
			} else {
				foundNonLoopback = true
			}
		}
		switch {
		case foundNonLoopback:
			pb.ListenStatus = "ok"
		case foundLoopback:
			pb.ListenStatus = "loopback_only"
		default:
			pb.ListenStatus = "not_listening"
		}
	}
}

func socketPriority(s SocketEntry) int {
	if strings.HasPrefix(s.Proto, "udp") {
		if s.State == "ESTABLISHED" {
			return 2
		}
		return 7
	}
	switch s.State {
	case "LISTEN":
		return 0
	case "ESTABLISHED":
		return 1
	case "SYN_SENT":
		return 2
	case "SYN_RECV", "NEW_SYN_RECV":
		return 3
	case "CLOSE_WAIT":
		return 4
	case "TIME_WAIT":
		return 5
	default:
		return 6
	}
}

func sortSockets(sockets []SocketEntry) {
	sort.Slice(sockets, func(i, j int) bool {
		pi, pj := socketPriority(sockets[i]), socketPriority(sockets[j])
		if pi != pj {
			return pi < pj
		}
		if sockets[i].IsExternal != sockets[j].IsExternal {
			return sockets[i].IsExternal
		}
		if sockets[i].LocalPort != sockets[j].LocalPort {
			return sockets[i].LocalPort < sockets[j].LocalPort
		}
		if sockets[i].RemoteIP != sockets[j].RemoteIP {
			return sockets[i].RemoteIP < sockets[j].RemoteIP
		}
		return sockets[i].RemotePort < sockets[j].RemotePort
	})
}

func aggregatePeers(sockets []SocketEntry) []PeerSummary {
	type key struct {
		ip   string
		port uint16
		dir  string
	}
	m := make(map[key]*PeerSummary)
	for _, s := range sockets {
		if s.Direction == "LISTEN" || isWildcardIP(s.RemoteIP) {
			continue
		}
		// Group inbound client ephemeral ports under port 0 to avoid high-cardinality noise.
		rPort := s.RemotePort
		if s.Direction == "INBOUND" {
			rPort = 0
		}
		k := key{ip: s.RemoteIP, port: rPort, dir: s.Direction}
		p, ok := m[k]
		if !ok {
			p = &PeerSummary{
				RemoteIP:    s.RemoteIP,
				RemotePort:  rPort,
				PeerLabel:   s.PeerLabel,
				ServiceName: s.ServiceName,
				Direction:   s.Direction,
				IsExternal:  s.IsExternal,
			}
			m[k] = p
		}
		p.Total++
		switch s.State {
		case "ESTABLISHED":
			p.Established++
		case "TIME_WAIT":
			p.TimeWait++
		case "CLOSE_WAIT":
			p.CloseWait++
		case "SYN_SENT":
			p.SynSent++
		default:
			p.Other++
		}
	}
	out := make([]PeerSummary, 0, len(m))
	for _, p := range m {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		if out[i].IsExternal != out[j].IsExternal {
			return out[i].IsExternal
		}
		return out[i].RemoteIP < out[j].RemoteIP
	})
	return out
}

func generateFindings(rep *Report, hasNS bool) []NetFinding {
	var findings []NetFinding

	// 1 & 2. Published port vs real listening socket checks.
	seenPortDiag := make(map[string]bool)
	for _, pb := range rep.Ports {
		if !pb.Published {
			continue
		}
		pKey := fmt.Sprintf("%s/%d", pb.Proto, pb.ContainerPort)
		if seenPortDiag[pKey] {
			continue
		}
		seenPortDiag[pKey] = true

		if pb.ListenStatus == "loopback_only" {
			findings = append(findings, NetFinding{
				Severity:       SeverityCritical,
				Title:          fmt.Sprintf("Puerto publicado %d/%s solo escucha en loopback (127.0.0.1/::1)", pb.ContainerPort, pb.Proto),
				Detail:         fmt.Sprintf("Docker publica %s:%d -> %d/%s, pero el proceso interno solo acepta conexiones locales.", pb.HostIP, pb.HostPort, pb.ContainerPort, pb.Proto),
				Recommendation: "Configura la aplicación para escuchar en 0.0.0.0 (o ::) en lugar de 127.0.0.1/localhost.",
			})
		} else if pb.ListenStatus == "not_listening" {
			findings = append(findings, NetFinding{
				Severity:       SeverityWarning,
				Title:          fmt.Sprintf("Puerto publicado %d/%s sin socket en escucha", pb.ContainerPort, pb.Proto),
				Detail:         fmt.Sprintf("Docker mapea %s:%d -> %d/%s pero no hay ningún proceso escuchando en ese puerto interno.", pb.HostIP, pb.HostPort, pb.ContainerPort, pb.Proto),
				Recommendation: "Comprueba los logs del contenedor (F3) o que el servicio haya terminado de arrancar en ese puerto.",
			})
		}
	}

	// 3. TCP retransmissions.
	if rep.HasSNMP {
		retrans := rep.SNMP.TCPRetransSegs
		outSegs := rep.SNMP.TCPOutSegs
		ratio := 0.0
		if outSegs > 0 {
			ratio = (float64(retrans) / float64(outSegs)) * 100.0
		}
		if rep.SNMP.DeltaRetrans >= 5 || (retrans >= 10 && ratio >= 2.0) {
			findings = append(findings, NetFinding{
				Severity:       SeverityCritical,
				Title:          fmt.Sprintf("Retransmisiones TCP elevadas (%d total, %.1f%%)", retrans, ratio),
				Detail:         fmt.Sprintf("Delta reciente: +%d segmentos retransmitidos de %d enviados.", rep.SNMP.DeltaRetrans, outSegs),
				Recommendation: "Revisa congestión de red, MTU en redes bridge/overlay o saturación del host/destino.",
			})
		} else if rep.SNMP.DeltaRetrans > 0 || retrans >= 25 {
			findings = append(findings, NetFinding{
				Severity:       SeverityWarning,
				Title:          fmt.Sprintf("Retransmisiones TCP detectadas (%d total, +%.0f)", retrans, float64(rep.SNMP.DeltaRetrans)),
				Detail:         fmt.Sprintf("Ratio de retransmisión TCP: %.2f%% (%d/%d segmentos).", ratio, retrans, outSegs),
				Recommendation: "Vigila latencia entre contenedores o enlaces externos en la pestaña Tráfico & Peers.",
			})
		}
	}

	// 4. Connection failures / SYN_SENT / resets.
	synSent := rep.StateCounts["SYN_SENT"]
	if (rep.HasSNMP && (rep.SNMP.TCPAttemptFails > 0 || rep.SNMP.TCPOutRsts > 5)) || synSent > 0 {
		sev := SeverityWarning
		detail := fmt.Sprintf("AttemptFails=%d, OutRsts=%d, SYN_SENT=%d", rep.SNMP.TCPAttemptFails, rep.SNMP.TCPOutRsts, synSent)
		findings = append(findings, NetFinding{
			Severity:       sev,
			Title:          "Fallos de conexión o resets TCP detectados",
			Detail:         detail,
			Recommendation: "Verifica firewalls (firewalld/iptables), DNS o que el servicio remoto esté aceptando conexiones.",
		})
	}

	// 5. Interface errors or drops.
	errDropTotal := rep.TotalRxErrors + rep.TotalTxErrors + rep.TotalRxDropped + rep.TotalTxDropped
	if errDropTotal > 0 {
		findings = append(findings, NetFinding{
			Severity:       SeverityWarning,
			Title:          fmt.Sprintf("Errores/paquetes descartados en interfaz (%d)", errDropTotal),
			Detail:         fmt.Sprintf("RX err=%d drop=%d │ TX err=%d drop=%d", rep.TotalRxErrors, rep.TotalRxDropped, rep.TotalTxErrors, rep.TotalTxDropped),
			Recommendation: "Inspecciona MTU, colas del driver veth/bridge y presión de CPU del host.",
		})
	}

	// 6. CLOSE_WAIT leak detection.
	closeWait := rep.StateCounts["CLOSE_WAIT"]
	if closeWait >= 20 {
		findings = append(findings, NetFinding{
			Severity:       SeverityCritical,
			Title:          fmt.Sprintf("Acumulación crítica de sockets CLOSE_WAIT (%d)", closeWait),
			Detail:         "Posible fuga de sockets: el peer remoto cerró la conexión pero el contenedor no ejecuta close().",
			Recommendation: "Revisa timeouts y cierre explícito de clientes HTTP/DB en la aplicación.",
		})
	} else if closeWait >= 5 {
		findings = append(findings, NetFinding{
			Severity:       SeverityWarning,
			Title:          fmt.Sprintf("Sockets CLOSE_WAIT acumulados (%d)", closeWait),
			Detail:         "Hay varias conexiones esperando a ser cerradas por la aplicación dentro del contenedor.",
			Recommendation: "Si el número sigue creciendo, investiga conexiones sin cerrar o goroutines bloqueadas.",
		})
	}

	// 7. High TIME_WAIT churn.
	timeWait := rep.StateCounts["TIME_WAIT"]
	if timeWait >= 50 {
		findings = append(findings, NetFinding{
			Severity:       SeverityWarning,
			Title:          fmt.Sprintf("Alto número de sockets TIME_WAIT (%d)", timeWait),
			Detail:         "Indica apertura y cierre continuo de conexiones TCP sin reutilización.",
			Recommendation: "Activa HTTP Keep-Alive o pooling de conexiones hacia bases de datos y APIs.",
		})
	}

	// 8. Sensitive database/infra ports publicly exposed on 0.0.0.0 / ::.
	seenSensitive := make(map[uint16]bool)
	for _, pb := range rep.Ports {
		if !pb.PublicExposure || seenSensitive[pb.ContainerPort] {
			continue
		}
		if svc, ok := sensitiveExposedPorts[pb.ContainerPort]; ok {
			seenSensitive[pb.ContainerPort] = true
			sev := SeverityWarning
			if pb.ContainerPort == 2375 {
				sev = SeverityCritical
			}
			findings = append(findings, NetFinding{
				Severity:       sev,
				Title:          fmt.Sprintf("Puerto sensible expuesto públicamente: %s (%d -> %d)", svc, pb.HostPort, pb.ContainerPort),
				Detail:         fmt.Sprintf("Publicado en %s:%d, accesible desde cualquier interfaz de red.", pb.HostIP, pb.HostPort),
				Recommendation: fmt.Sprintf("Restringe el binding a 127.0.0.1:%d:%d o usa una red interna privada/firewalld.", pb.HostPort, pb.ContainerPort),
			})
		}
	}

	// 9. Host network mode.
	if rep.NetworkMode == "host" {
		findings = append(findings, NetFinding{
			Severity:       SeverityInfo,
			Title:          "Contenedor usando network_mode: host",
			Detail:         "Comparte directamente la pila de red y los sockets del servidor host (sin aislamiento de namespace).",
			Recommendation: "Confirma que es intencional; en caso contrario usa una red bridge dedicada.",
		})
	}

	// 10. Active external destinations.
	if hasNS && rep.ExternalCount > 0 {
		var extList []string
		seenExt := make(map[string]bool)
		for _, p := range rep.Peers {
			if !p.IsExternal {
				continue
			}
			label := p.RemoteIP
			if p.PeerLabel != "" {
				label = fmt.Sprintf("%s (%s)", p.PeerLabel, p.RemoteIP)
			}
			if p.RemotePort > 0 {
				label = fmt.Sprintf("%s:%d", label, p.RemotePort)
			}
			if !seenExt[label] {
				seenExt[label] = true
				extList = append(extList, label)
				if len(extList) >= 4 {
					break
				}
			}
		}
		detail := fmt.Sprintf("Se detectan %d sockets activos hacia IPs públicas.", rep.ExternalCount)
		if len(extList) > 0 {
			detail = fmt.Sprintf("Destinos: %s", strings.Join(extList, ", "))
		}
		findings = append(findings, NetFinding{
			Severity:       SeverityInfo,
			Title:          fmt.Sprintf("Conexiones salientes a Internet (%d)", rep.ExternalCount),
			Detail:         detail,
			Recommendation: "Verifica que los destinos externos corresponden al comportamiento esperado del servicio.",
		})
	}

	// 11. Healthy summary when no warnings/criticals exist.
	hasProblem := false
	for _, f := range findings {
		if f.Severity == SeverityCritical || f.Severity == SeverityWarning {
			hasProblem = true
			break
		}
	}
	if !hasProblem {
		findings = append(findings, NetFinding{
			Severity:       SeverityOK,
			Title:          "Red del contenedor saludable sin anomalías detectadas.",
			Detail:         fmt.Sprintf("LISTEN=%d, ESTAB=%d, TIME_WAIT=%d, CLOSE_WAIT=%d.", rep.ListenCount, rep.StateCounts["ESTABLISHED"], rep.StateCounts["TIME_WAIT"], rep.StateCounts["CLOSE_WAIT"]),
			Recommendation: "No se requieren acciones correctivas.",
		})
	}

	return findings
}

func stripCIDR(addr string) string {
	if addr == "" {
		return ""
	}
	if idx := strings.IndexByte(addr, '/'); idx >= 0 {
		return addr[:idx]
	}
	return addr
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// RenderCLIReport formats a detailed human-readable network report for terminal output.
func RenderCLIReport(rep *Report) string {
	if rep == nil {
		return "Sin datos de red.\n"
	}
	var b strings.Builder
	b.WriteString("================================================================================\n")
	fmt.Fprintf(&b, "ANÁLISIS DE RED: %s (%s)\n", rep.Name, shortID(rep.ContainerID))
	b.WriteString("================================================================================\n")
	fmt.Fprintf(&b, "Imagen / Estado : %s │ %s (PID %d)\n", rep.Image, rep.State, rep.PID)
	fmt.Fprintf(&b, "Modo Red        : %s │ Fuente: %s (%s)\n", fallbackStr(rep.NetworkMode, "-"), rep.Source, rep.SourceNote)
	fmt.Fprintf(&b, "Tráfico         : RX %s (%s) │ TX %s (%s) │ Err/Drop: %d/%d\n",
		docker.FormatBytes(rep.RxBytes), docker.FormatRate(rep.RxRateBps),
		docker.FormatBytes(rep.TxBytes), docker.FormatRate(rep.TxRateBps),
		rep.TotalRxErrors+rep.TotalTxErrors, rep.TotalRxDropped+rep.TotalTxDropped,
	)
	fmt.Fprintf(&b, "Sockets         : LISTEN=%d │ ESTAB=%d (←%d →%d) │ TIME_WAIT=%d │ CLOSE_WAIT=%d │ EXT=%d\n",
		rep.ListenCount, rep.StateCounts["ESTABLISHED"], rep.InboundCount, rep.OutboundCount,
		rep.StateCounts["TIME_WAIT"], rep.StateCounts["CLOSE_WAIT"], rep.ExternalCount,
	)

	if len(rep.Networks) > 0 {
		b.WriteString("--------------------------------------------------------------------------------\n")
		b.WriteString("REDES DOCKER:\n")
		for _, n := range rep.Networks {
			fmt.Fprintf(&b, "  • %s (%s) IP=%s GW=%s Subnet=%s\n", n.Name, fallbackStr(n.Driver, "-"), fallbackStr(n.IPv4, "-"), fallbackStr(n.Gateway, "-"), fallbackStr(n.Subnet, "-"))
		}
	}

	if len(rep.Ports) > 0 {
		b.WriteString("--------------------------------------------------------------------------------\n")
		b.WriteString("PUERTOS:\n")
		for _, p := range rep.Ports {
			mapping := fmt.Sprintf("interno %d/%s", p.ContainerPort, p.Proto)
			if p.Published {
				mapping = fmt.Sprintf("%s:%d -> %d/%s", p.HostIP, p.HostPort, p.ContainerPort, p.Proto)
			}
			fmt.Fprintf(&b, "  • %-28s [%s]\n", mapping, p.ListenStatus)
		}
	}

	if len(rep.Sockets) > 0 {
		b.WriteString("--------------------------------------------------------------------------------\n")
		b.WriteString("CONEXIONES (máx 40):\n")
		limit := min(40, len(rep.Sockets))
		for _, s := range rep.Sockets[:limit] {
			local := fmt.Sprintf("%s:%d", s.LocalIP, s.LocalPort)
			remote := fmt.Sprintf("%s:%d", s.RemoteIP, s.RemotePort)
			if s.PeerLabel != "" {
				remote = fmt.Sprintf("%s (%s)", s.PeerLabel, remote)
			}
			if s.IsExternal {
				remote += " [EXT]"
			}
			extra := s.ServiceName
			if s.Process != "" {
				if extra != "" {
					extra += " "
				}
				extra += s.Process
			}
			fmt.Fprintf(&b, "  %-4s %-8s %-21s -> %-26s %-11s %s\n", s.Proto, s.Direction, local, remote, s.State, extra)
		}
	}

	b.WriteString("--------------------------------------------------------------------------------\n")
	b.WriteString("DIAGNÓSTICO:\n")
	for _, f := range rep.Findings {
		fmt.Fprintf(&b, "  [%s] %s\n", f.Severity, f.Title)
		if f.Detail != "" {
			fmt.Fprintf(&b, "     ↳ %s\n", f.Detail)
		}
		if f.Recommendation != "" {
			fmt.Fprintf(&b, "     ↳ Acción: %s\n", f.Recommendation)
		}
	}
	b.WriteString("================================================================================\n")
	return b.String()
}

// RenderCLISummaryTable formats a concise multi-container network overview table.
func RenderCLISummaryTable(reports []*Report) string {
	var b strings.Builder
	b.WriteString("CONTENEDOR              MODO     IP              LISTEN ESTAB EXT  CW   RX TOTAL    TX TOTAL    ESTADO\n")
	b.WriteString("--------------------------------------------------------------------------------------------------------\n")
	if len(reports) == 0 {
		b.WriteString("(sin contenedores activos para analizar)\n")
		return b.String()
	}
	for _, r := range reports {
		ip := "-"
		if len(r.Networks) > 0 && r.Networks[0].IPv4 != "" {
			ip = r.Networks[0].IPv4
		}
		status := "OK"
		for _, f := range r.Findings {
			if f.Severity == SeverityCritical {
				status = "CRÍTICO"
				break
			}
			if f.Severity == SeverityWarning {
				status = "ALERTA"
			}
		}
		name := r.Name
		if len(name) > 22 {
			name = name[:20] + ".."
		}
		fmt.Fprintf(&b, "%-23s %-8s %-15s %-6d %-5d %-4d %-4d %-11s %-11s %s\n",
			name,
			fallbackStr(r.NetworkMode, "-"),
			ip,
			r.ListenCount,
			r.StateCounts["ESTABLISHED"],
			r.ExternalCount,
			r.StateCounts["CLOSE_WAIT"],
			docker.FormatBytes(r.RxBytes),
			docker.FormatBytes(r.TxBytes),
			status,
		)
	}
	return b.String()
}

func fallbackStr(s, fb string) string {
	if s == "" {
		return fb
	}
	return s
}

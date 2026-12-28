package netmon

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/mario-ezquerro/dockeretior/internal/docker"
)

var tcpStates = map[string]string{
	"01": "ESTABLISHED",
	"02": "SYN_SENT",
	"03": "SYN_RECV",
	"04": "FIN_WAIT1",
	"05": "FIN_WAIT2",
	"06": "TIME_WAIT",
	"07": "CLOSE",
	"08": "CLOSE_WAIT",
	"09": "LAST_ACK",
	"0A": "LISTEN",
	"0B": "CLOSING",
	"0C": "NEW_SYN_RECV",
}

var udpStates = map[string]string{
	"01": "ESTABLISHED",
	"07": "UNCONN",
}

var wellKnownServices = map[uint16]string{
	22:    "SSH",
	25:    "SMTP",
	53:    "DNS",
	80:    "HTTP",
	123:   "NTP",
	443:   "HTTPS",
	587:   "SMTP",
	2375:  "Docker",
	2376:  "Docker-TLS",
	2379:  "etcd",
	3000:  "Grafana/App",
	3306:  "MySQL",
	4317:  "OTLP-gRPC",
	4318:  "OTLP-HTTP",
	5000:  "Registry/App",
	5432:  "PostgreSQL",
	5672:  "RabbitMQ",
	6379:  "Redis",
	8080:  "HTTP-Alt",
	8443:  "HTTPS-Alt",
	9090:  "Prometheus",
	9092:  "Kafka",
	9200:  "Elasticsearch",
	11211: "Memcached",
	27017: "MongoDB",
}

// WellKnownService returns a short service name for standard TCP/UDP ports, or "".
func WellKnownService(port uint16) string {
	return wellKnownServices[port]
}

// parseHexIPv4 decodes a Linux /proc/net 8-hex-digit IPv4 address using native byte order.
func parseHexIPv4(hexStr string) (net.IP, error) {
	if len(hexStr) != 8 {
		return nil, fmt.Errorf("invalid ipv4 hex %q", hexStr)
	}
	v, err := strconv.ParseUint(hexStr, 16, 32)
	if err != nil {
		return nil, err
	}
	var b [4]byte
	binary.NativeEndian.PutUint32(b[:], uint32(v))
	return net.IPv4(b[0], b[1], b[2], b[3]).To4(), nil
}

// parseHexIPv6 decodes a Linux /proc/net 32-hex-digit IPv6 address (4x 32-bit native-endian words).
func parseHexIPv6(hexStr string) (net.IP, error) {
	if len(hexStr) != 32 {
		return nil, fmt.Errorf("invalid ipv6 hex %q", hexStr)
	}
	ip := make(net.IP, 16)
	for i := 0; i < 4; i++ {
		chunk := hexStr[i*8 : (i+1)*8]
		v, err := strconv.ParseUint(chunk, 16, 32)
		if err != nil {
			return nil, err
		}
		binary.NativeEndian.PutUint32(ip[i*4:(i+1)*4], uint32(v))
	}
	if v4 := ip.To4(); v4 != nil {
		return v4, nil
	}
	return ip, nil
}

func parseAddrPort(token string, ipv6 bool) (string, uint16, error) {
	parts := strings.SplitN(token, ":", 2)
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("invalid addr:port %q", token)
	}
	var (
		ip  net.IP
		err error
	)
	if ipv6 {
		ip, err = parseHexIPv6(parts[0])
	} else {
		ip, err = parseHexIPv4(parts[0])
	}
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return "", 0, err
	}
	return ip.String(), uint16(port), nil
}

// ParseProcNetSockets parses /proc/net/{tcp,tcp6,udp,udp6} content.
func ParseProcNetSockets(r io.Reader, proto string, ipv6 bool) ([]SocketEntry, error) {
	isUDP := strings.HasPrefix(strings.ToLower(proto), "udp")
	scanner := bufio.NewScanner(r)
	var out []SocketEntry

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[0] == "sl" {
			continue
		}
		localIP, localPort, err := parseAddrPort(fields[1], ipv6)
		if err != nil {
			continue
		}
		remoteIP, remotePort, err := parseAddrPort(fields[2], ipv6)
		if err != nil {
			continue
		}

		stateHex := strings.ToUpper(fields[3])
		var state string
		if isUDP {
			state = udpStates[stateHex]
			if state == "" {
				state = "STATE_" + stateHex
			}
		} else {
			state = tcpStates[stateHex]
			if state == "" {
				state = "STATE_" + stateHex
			}
		}

		var txQ, rxQ uint64
		qParts := strings.SplitN(fields[4], ":", 2)
		if len(qParts) == 2 {
			txQ, _ = strconv.ParseUint(qParts[0], 16, 64)
			rxQ, _ = strconv.ParseUint(qParts[1], 16, 64)
		}
		retrans, _ := strconv.ParseUint(fields[6], 16, 64)
		uid, _ := strconv.ParseUint(fields[7], 10, 32)
		inode, _ := strconv.ParseUint(fields[9], 10, 64)

		out = append(out, SocketEntry{
			Proto:      proto,
			LocalIP:    localIP,
			LocalPort:  localPort,
			RemoteIP:   remoteIP,
			RemotePort: remotePort,
			State:      state,
			TxQueue:    txQ,
			RxQueue:    rxQ,
			Retransmit: retrans,
			UID:        uint32(uid),
			Inode:      inode,
		})
	}
	return out, scanner.Err()
}

// ParseProcNetRoute parses IPv4 kernel routing entries from /proc/net/route.
func ParseProcNetRoute(r io.Reader) ([]RouteEntry, error) {
	scanner := bufio.NewScanner(r)
	var out []RouteEntry
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 || fields[0] == "Iface" {
			continue
		}
		destIP, err := parseHexIPv4(fields[1])
		if err != nil {
			continue
		}
		gwIP, err := parseHexIPv4(fields[2])
		if err != nil {
			continue
		}
		maskIP, err := parseHexIPv4(fields[7])
		if err != nil {
			continue
		}
		flagVal, _ := strconv.ParseUint(fields[3], 16, 32)
		flags := decodeRouteFlags(flagVal)
		metric, _ := strconv.Atoi(fields[6])
		mtu := 0
		if len(fields) >= 9 {
			mtu, _ = strconv.Atoi(fields[8])
		}

		ones, _ := net.IPMask(maskIP.To4()).Size()
		isDefault := destIP.Equal(net.IPv4zero) && maskIP.Equal(net.IPv4zero)
		cidr := fmt.Sprintf("%s/%d", destIP.String(), ones)
		if isDefault {
			cidr = "default"
		}

		out = append(out, RouteEntry{
			Iface:       fields[0],
			Destination: destIP.String(),
			Gateway:     gwIP.String(),
			Mask:        maskIP.String(),
			CIDR:        cidr,
			Flags:       flags,
			Metric:      metric,
			MTU:         mtu,
			IsDefault:   isDefault,
		})
	}
	return out, scanner.Err()
}

func decodeRouteFlags(f uint64) string {
	var b strings.Builder
	if f&0x0001 != 0 {
		b.WriteByte('U')
	}
	if f&0x0002 != 0 {
		b.WriteByte('G')
	}
	if f&0x0004 != 0 {
		b.WriteByte('H')
	}
	if b.Len() == 0 {
		return fmt.Sprintf("0x%x", f)
	}
	return b.String()
}

// ParseProcNetARP parses /proc/net/arp neighbor entries.
func ParseProcNetARP(r io.Reader) ([]ARPEntry, error) {
	scanner := bufio.NewScanner(r)
	var out []ARPEntry
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] == "IP" {
			continue
		}
		flags := fields[2]
		state := flags
		switch strings.ToLower(flags) {
		case "0x2":
			state = "REACHABLE"
		case "0x6":
			state = "PERMANENT"
		case "0x0":
			state = "INCOMPLETE"
		}
		out = append(out, ARPEntry{
			IP:     fields[0],
			MAC:    fields[3],
			Flags:  flags,
			State:  state,
			Device: fields[5],
		})
	}
	return out, scanner.Err()
}

// ParseProcNetSNMP parses Ip, Tcp, Udp, and Icmp counters from /proc/net/snmp.
func ParseProcNetSNMP(r io.Reader) (SNMPStats, error) {
	var stats SNMPStats
	headers := make(map[string][]string)

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		colonIdx := strings.IndexByte(line, ':')
		if colonIdx <= 0 {
			continue
		}
		section := line[:colonIdx]
		if section != "Ip" && section != "Tcp" && section != "Udp" && section != "Icmp" {
			continue
		}
		fields := strings.Fields(line[colonIdx+1:])
		if len(fields) == 0 {
			continue
		}
		if prev, hasHeader := headers[section]; !hasHeader {
			headers[section] = fields
			continue
		} else {
			delete(headers, section)
			limit := min(len(prev), len(fields))
			for i := 0; i < limit; i++ {
				val, err := strconv.ParseUint(fields[i], 10, 64)
				if err != nil {
					continue
				}
				assignSNMPField(&stats, section, prev[i], val)
			}
		}
	}
	return stats, scanner.Err()
}

func assignSNMPField(s *SNMPStats, section, key string, val uint64) {
	switch section {
	case "Tcp":
		switch key {
		case "ActiveOpens":
			s.TCPActiveOpens = val
		case "PassiveOpens":
			s.TCPPassiveOpens = val
		case "AttemptFails":
			s.TCPAttemptFails = val
		case "EstabResets":
			s.TCPEstabResets = val
		case "CurrEstab":
			s.TCPCurrEstab = val
		case "InSegs":
			s.TCPInSegs = val
		case "OutSegs":
			s.TCPOutSegs = val
		case "RetransSegs":
			s.TCPRetransSegs = val
		case "InErrs":
			s.TCPInErrs = val
		case "OutRsts":
			s.TCPOutRsts = val
		}
	case "Udp":
		switch key {
		case "InDatagrams":
			s.UDPInDatagrams = val
		case "OutDatagrams":
			s.UDPOutDatagrams = val
		case "InErrors":
			s.UDPInErrors = val
		case "NoPorts":
			s.UDPNoPorts = val
		}
	case "Ip":
		switch key {
		case "InReceives":
			s.IPInReceives = val
		case "OutRequests":
			s.IPOutRequests = val
		case "InDiscards":
			s.IPInDiscards = val
		case "OutDiscards":
			s.IPOutDiscards = val
		case "OutNoRoutes":
			s.IPOutNoRoutes = val
		}
	case "Icmp":
		switch key {
		case "InMsgs":
			s.ICMPInMsgs = val
		case "OutMsgs":
			s.ICMPOutMsgs = val
		case "InErrors":
			s.ICMPInErrors = val
		}
	}
}

// ParseProcNetDev parses per-interface counters from /proc/net/dev.
func ParseProcNetDev(r io.Reader) (map[string]docker.NetworkInterfaceMetrics, error) {
	out := make(map[string]docker.NetworkInterfaceMetrics)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		colonIdx := strings.IndexByte(line, ':')
		if colonIdx <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:colonIdx])
		fields := strings.Fields(line[colonIdx+1:])
		if len(fields) < 12 {
			continue
		}
		parse := func(idx int) uint64 {
			v, _ := strconv.ParseUint(fields[idx], 10, 64)
			return v
		}
		out[name] = docker.NetworkInterfaceMetrics{
			RxBytes:   parse(0),
			RxPackets: parse(1),
			RxErrors:  parse(2),
			RxDropped: parse(3),
			TxBytes:   parse(8),
			TxPackets: parse(9),
			TxErrors:  parse(10),
			TxDropped: parse(11),
		}
	}
	return out, scanner.Err()
}

// ParseResolvConf extracts nameservers, search domains, and options from /etc/resolv.conf.
func ParseResolvConf(r io.Reader) (nameservers, search, options []string) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if hashIdx := strings.IndexByte(line, '#'); hashIdx >= 0 {
			line = strings.TrimSpace(line[:hashIdx])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "nameserver":
			nameservers = append(nameservers, fields[1])
		case "search":
			search = append(search, fields[1:]...)
		case "domain":
			search = append(search, fields[1])
		case "options":
			options = append(options, fields[1:]...)
		}
	}
	return nameservers, search, options
}

// IsExternalIP returns true when ipStr parses to a valid routable public IP
// (excluding unspecified, loopback, RFC1918/ULA private, link-local, and multicast addresses).
func IsExternalIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	return true
}

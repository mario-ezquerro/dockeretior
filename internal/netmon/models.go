package netmon

import "time"

// DataSource identifies how live container network kernel tables were gathered.
type DataSource string

const (
	SourceHostProc      DataSource = "proc"
	SourceContainerExec DataSource = "exec"
	SourceDockerAPIOnly DataSource = "api"
	SourceStopped       DataSource = "stopped"
)

// FindingSeverity classifies network diagnostic findings.
type FindingSeverity string

const (
	SeverityCritical FindingSeverity = "CRITICAL"
	SeverityWarning  FindingSeverity = "WARNING"
	SeverityInfo     FindingSeverity = "INFO"
	SeverityOK       FindingSeverity = "OK"
)

// SocketEntry represents a single TCP or UDP socket inside a container network namespace.
type SocketEntry struct {
	Proto       string
	LocalIP     string
	LocalPort   uint16
	RemoteIP    string
	RemotePort  uint16
	State       string
	Direction   string // LISTEN, INBOUND, OUTBOUND, UDP
	TxQueue     uint64
	RxQueue     uint64
	Retransmit  uint64
	UID         uint32
	Inode       uint64
	Process     string
	PeerLabel   string
	ServiceName string
	IsExternal  bool
}

// PeerSummary aggregates sockets talking to the same remote IP/port endpoint.
type PeerSummary struct {
	RemoteIP    string
	RemotePort  uint16
	PeerLabel   string
	ServiceName string
	Direction   string
	IsExternal  bool
	Established int
	TimeWait    int
	CloseWait   int
	SynSent     int
	Other       int
	Total       int
}

// RouteEntry represents a kernel IPv4 routing table row from /proc/net/route.
type RouteEntry struct {
	Iface       string
	Destination string
	Gateway     string
	Mask        string
	CIDR        string
	Flags       string
	Metric      int
	MTU         int
	IsDefault   bool
}

// ARPEntry represents a neighbor entry from /proc/net/arp.
type ARPEntry struct {
	IP        string
	MAC       string
	Flags     string
	State     string
	Device    string
	PeerLabel string
}

// InterfaceInfo combines Docker stats counters/rates with container interface addressing.
type InterfaceInfo struct {
	Name      string
	RxBytes   uint64
	TxBytes   uint64
	RxRateBps float64
	TxRateBps float64
	RxPackets uint64
	TxPackets uint64
	RxErrors  uint64
	TxErrors  uint64
	RxDropped uint64
	TxDropped uint64
	IPv4      string
	MAC       string
	Network   string
}

// NetworkAttachment describes a Docker network connected to the container.
type NetworkAttachment struct {
	Name      string
	NetworkID string
	Driver    string
	IPv4      string
	IPv6      string
	Gateway   string
	Subnet    string
	MAC       string
	Aliases   []string
	Internal  bool
	Peers     []string
}

// PortBinding compares Docker declared/published ports with actual listening sockets.
type PortBinding struct {
	Proto          string
	ContainerPort  uint16
	HostIP         string
	HostPort       uint16
	Published      bool
	PublicExposure bool
	ListenStatus   string // "ok" | "loopback_only" | "not_listening" | "unknown"
}

// DNSConfig stores resolver settings extracted from Docker inspect and /etc/resolv.conf.
type DNSConfig struct {
	Hostname    string
	Domainname  string
	Nameservers []string
	Search      []string
	Options     []string
	ExtraHosts  []string
}

// SNMPStats holds cumulative kernel protocol counters from /proc/net/snmp and live deltas.
type SNMPStats struct {
	// TCP
	TCPActiveOpens  uint64
	TCPPassiveOpens uint64
	TCPAttemptFails uint64
	TCPEstabResets  uint64
	TCPCurrEstab    uint64
	TCPInSegs       uint64
	TCPOutSegs      uint64
	TCPRetransSegs  uint64
	TCPInErrs       uint64
	TCPOutRsts      uint64

	// UDP
	UDPInDatagrams  uint64
	UDPOutDatagrams uint64
	UDPInErrors     uint64
	UDPNoPorts      uint64

	// IP
	IPInReceives  uint64
	IPOutRequests uint64
	IPInDiscards  uint64
	IPOutDiscards uint64
	IPOutNoRoutes uint64

	// ICMP
	ICMPInMsgs   uint64
	ICMPOutMsgs  uint64
	ICMPInErrors uint64

	// Deltas since previous sample
	DeltaRetrans      uint64
	DeltaAttemptFails uint64
	DeltaOutRsts      uint64
}

// NetFinding describes a diagnostic insight or anomaly detected on a container's network.
type NetFinding struct {
	Severity       FindingSeverity
	Title          string
	Detail         string
	Recommendation string
}

// Report is the complete network analysis snapshot for a single container.
type Report struct {
	ContainerID    string
	Name           string
	Image          string
	State          string
	IsRunning      bool
	PID            int
	NetworkMode    string
	Source         DataSource
	SourceNote     string
	CollectedAt    time.Time
	RxBytes        uint64
	TxBytes        uint64
	RxRateBps      float64
	TxRateBps      float64
	RxPktsPerSec   float64
	TxPktsPerSec   float64
	TotalRxErrors  uint64
	TotalTxErrors  uint64
	TotalRxDropped uint64
	TotalTxDropped uint64
	RxSparkline    []float64
	TxSparkline    []float64
	Interfaces     []InterfaceInfo
	Networks       []NetworkAttachment
	Ports          []PortBinding
	DNS            DNSConfig
	Sockets        []SocketEntry
	Peers          []PeerSummary
	Routes         []RouteEntry
	ARP            []ARPEntry
	SNMP           SNMPStats
	HasSNMP        bool
	StateCounts    map[string]int
	ExternalCount  int
	ListenCount    int
	InboundCount   int
	OutboundCount  int
	Findings       []NetFinding
	ResolveDNS     bool
}

// QuickNetSummary is a lightweight snapshot collected directly from /proc/<pid>/net for Prometheus scraping.
type QuickNetSummary struct {
	StateCounts    map[string]int
	ExternalCount  int
	TCPRetransSegs uint64
	OK             bool
}

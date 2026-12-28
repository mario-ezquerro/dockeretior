package netmon

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mario-ezquerro/dockeretior/internal/docker"
)

const maxProcFileBytes = 2 << 20 // 2 MiB cap per /proc file

// NamespaceSnapshot holds raw text collected from a container's network namespace.
type NamespaceSnapshot struct {
	TCP        string
	TCP6       string
	UDP        string
	UDP6       string
	Route      string
	ARP        string
	SNMP       string
	Dev        string
	ResolvConf string
	Source     DataSource
	Note       string
	InodeProcs map[uint64]string
}

func readCappedFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxProcFileBytes))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// readHostProcNet reads /proc/<pid>/net/* directly on Linux without executing inside the container.
func readHostProcNet(pid int) (*NamespaceSnapshot, bool) {
	if runtime.GOOS != "linux" || pid <= 0 {
		return nil, false
	}
	base := filepath.Join("/proc", strconv.Itoa(pid), "net")
	tcpRaw, err := readCappedFile(filepath.Join(base, "tcp"))
	if err != nil {
		return nil, false
	}

	snap := &NamespaceSnapshot{
		TCP:    tcpRaw,
		Source: SourceHostProc,
		Note:   fmt.Sprintf("Lectura directa /proc/%d/net", pid),
	}
	snap.TCP6, _ = readCappedFile(filepath.Join(base, "tcp6"))
	snap.UDP, _ = readCappedFile(filepath.Join(base, "udp"))
	snap.UDP6, _ = readCappedFile(filepath.Join(base, "udp6"))
	snap.Route, _ = readCappedFile(filepath.Join(base, "route"))
	snap.ARP, _ = readCappedFile(filepath.Join(base, "arp"))
	snap.SNMP, _ = readCappedFile(filepath.Join(base, "snmp"))
	snap.Dev, _ = readCappedFile(filepath.Join(base, "dev"))
	if resolv, rErr := readCappedFile(filepath.Join("/proc", strconv.Itoa(pid), "root", "etc", "resolv.conf")); rErr == nil {
		snap.ResolvConf = resolv
	}
	snap.InodeProcs = scanContainerInodeProcs(pid)
	return snap, true
}

// scanContainerInodeProcs maps socket inodes to "PID/comm" for pid and up to 63 descendants.
// Returns nil immediately if /proc/<pid>/fd is unreadable (e.g. non-root user).
func scanContainerInodeProcs(rootPID int) map[uint64]string {
	if runtime.GOOS != "linux" || rootPID <= 0 {
		return nil
	}
	fdDir := filepath.Join("/proc", strconv.Itoa(rootPID), "fd")
	if _, err := os.ReadDir(fdDir); err != nil {
		return nil
	}

	inodeMap := make(map[uint64]string)
	queue := []int{rootPID}
	visited := map[int]bool{rootPID: true}
	const maxPIDs = 64

	for len(queue) > 0 && len(visited) <= maxPIDs {
		pid := queue[0]
		queue = queue[1:]

		pidStr := strconv.Itoa(pid)
		commRaw, _ := readCappedFile(filepath.Join("/proc", pidStr, "comm"))
		comm := strings.TrimSpace(commRaw)
		if comm == "" {
			comm = "proc"
		}
		label := fmt.Sprintf("%d/%s", pid, comm)

		entries, err := os.ReadDir(filepath.Join("/proc", pidStr, "fd"))
		if err == nil {
			for _, e := range entries {
				target, rErr := os.Readlink(filepath.Join("/proc", pidStr, "fd", e.Name()))
				if rErr != nil {
					continue
				}
				if strings.HasPrefix(target, "socket:[") && strings.HasSuffix(target, "]") {
					numStr := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
					if inode, pErr := strconv.ParseUint(numStr, 10, 64); pErr == nil {
						if _, exists := inodeMap[inode]; !exists {
							inodeMap[inode] = label
						}
					}
				}
			}
		}

		if len(visited) >= maxPIDs {
			continue
		}
		tasks, tErr := os.ReadDir(filepath.Join("/proc", pidStr, "task"))
		if tErr != nil {
			continue
		}
		for _, t := range tasks {
			childRaw, cErr := readCappedFile(filepath.Join("/proc", pidStr, "task", t.Name(), "children"))
			if cErr != nil {
				continue
			}
			for _, tok := range strings.Fields(childRaw) {
				childPID, pErr := strconv.Atoi(tok)
				if pErr != nil || visited[childPID] {
					continue
				}
				visited[childPID] = true
				queue = append(queue, childPID)
				if len(visited) >= maxPIDs {
					break
				}
			}
		}
	}

	if len(inodeMap) == 0 {
		return nil
	}
	return inodeMap
}

const execProcProbeScript = `
echo "===TCP==="; cat /proc/net/tcp 2>/dev/null || true
echo "===TCP6==="; cat /proc/net/tcp6 2>/dev/null || true
echo "===UDP==="; cat /proc/net/udp 2>/dev/null || true
echo "===UDP6==="; cat /proc/net/udp6 2>/dev/null || true
echo "===ROUTE==="; cat /proc/net/route 2>/dev/null || true
echo "===ARP==="; cat /proc/net/arp 2>/dev/null || true
echo "===SNMP==="; cat /proc/net/snmp 2>/dev/null || true
echo "===DEV==="; cat /proc/net/dev 2>/dev/null || true
echo "===RESOLV==="; cat /etc/resolv.conf 2>/dev/null || true
`

// readExecProcNet falls back to a single sh -c cat probe when host /proc/<pid>/net is unavailable
// (e.g. macOS Docker Desktop/OrbStack/Colima, remote DOCKER_HOST, or hidepid=2).
func readExecProcNet(ctx context.Context, cli docker.API, containerID string) (*NamespaceSnapshot, bool) {
	if cli == nil || containerID == "" {
		return nil, false
	}
	execCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	out, err := cli.ExecCommand(execCtx, containerID, []string{"sh", "-c", execProcProbeScript})
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, false
	}

	sections := parseMarkedSections(out)
	if strings.TrimSpace(sections["TCP"]) == "" && strings.TrimSpace(sections["TCP6"]) == "" &&
		strings.TrimSpace(sections["UDP"]) == "" && strings.TrimSpace(sections["UDP6"]) == "" {
		return nil, false
	}

	return &NamespaceSnapshot{
		TCP:        sections["TCP"],
		TCP6:       sections["TCP6"],
		UDP:        sections["UDP"],
		UDP6:       sections["UDP6"],
		Route:      sections["ROUTE"],
		ARP:        sections["ARP"],
		SNMP:       sections["SNMP"],
		Dev:        sections["DEV"],
		ResolvConf: sections["RESOLV"],
		Source:     SourceContainerExec,
		Note:       "Lectura vía exec (/proc/net interno del contenedor)",
	}, true
}

func parseMarkedSections(raw string) map[string]string {
	out := make(map[string]string)
	var curKey string
	var buf strings.Builder

	flush := func() {
		if curKey != "" {
			out[curKey] = buf.String()
			buf.Reset()
		}
	}

	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "===") && strings.HasSuffix(trimmed, "===") && len(trimmed) > 6 {
			flush()
			curKey = strings.TrimSuffix(strings.TrimPrefix(trimmed, "==="), "===")
			continue
		}
		if curKey != "" {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	flush()
	return out
}

// QuickHostProcSummary performs a lightweight Linux-only /proc/<pid>/net read for Prometheus scraping.
// It never runs exec inside containers and safely returns OK=false on non-Linux hosts or permission errors.
func QuickHostProcSummary(pid int) QuickNetSummary {
	if runtime.GOOS != "linux" || pid <= 0 {
		return QuickNetSummary{}
	}
	base := filepath.Join("/proc", strconv.Itoa(pid), "net")
	tcpRaw, err := readCappedFile(filepath.Join(base, "tcp"))
	if err != nil {
		return QuickNetSummary{}
	}

	summary := QuickNetSummary{
		StateCounts: make(map[string]int),
		OK:          true,
	}

	ingest := func(raw, proto string, ipv6 bool) {
		if raw == "" {
			return
		}
		socks, pErr := ParseProcNetSockets(strings.NewReader(raw), proto, ipv6)
		if pErr != nil {
			return
		}
		for _, s := range socks {
			summary.StateCounts[s.State]++
			if !isWildcardIP(s.RemoteIP) && IsExternalIP(s.RemoteIP) && s.State != "LISTEN" {
				summary.ExternalCount++
			}
		}
	}

	ingest(tcpRaw, "tcp", false)
	if tcp6Raw, rErr := readCappedFile(filepath.Join(base, "tcp6")); rErr == nil {
		ingest(tcp6Raw, "tcp6", true)
	}
	if udpRaw, rErr := readCappedFile(filepath.Join(base, "udp")); rErr == nil {
		ingest(udpRaw, "udp", false)
	}
	if udp6Raw, rErr := readCappedFile(filepath.Join(base, "udp6")); rErr == nil {
		ingest(udp6Raw, "udp6", true)
	}
	if snmpRaw, rErr := readCappedFile(filepath.Join(base, "snmp")); rErr == nil {
		if snmp, sErr := ParseProcNetSNMP(strings.NewReader(snmpRaw)); sErr == nil {
			summary.TCPRetransSegs = snmp.TCPRetransSegs
		}
	}

	return summary
}

func isWildcardIP(ip string) bool {
	return ip == "" || ip == "0.0.0.0" || ip == "::"
}

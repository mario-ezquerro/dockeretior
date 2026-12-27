package telemetry

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// HostSnapshot aggregates node_exporter-style host metrics collected at a point in time.
type HostSnapshot struct {
	CPUs        []CPUStat
	Memory      MemoryStat
	Load        LoadAvg
	Filesystems []FilesystemStat
	Disks       []DiskIOStat
	Networks    []NetDevStat
	UptimeSec   float64
	FileFD      FileFDStat
	Uname       UnameInfo
	NumCPU      int
}

// CPUStat holds cumulative CPU time in seconds for a single logical CPU core.
type CPUStat struct {
	CPU     string
	User    float64
	Nice    float64
	System  float64
	Idle    float64
	IOWait  float64
	IRQ     float64
	SoftIRQ float64
	Steal   float64
}

// MemoryStat holds host memory and swap metrics in bytes.
type MemoryStat struct {
	MemTotal     float64
	MemFree      float64
	MemAvailable float64
	Buffers      float64
	Cached       float64
	SwapTotal    float64
	SwapFree     float64
}

// LoadAvg holds 1-, 5-, and 15-minute host load averages.
type LoadAvg struct {
	Load1  float64
	Load5  float64
	Load15 float64
}

// MountEntry represents a parsed entry from /proc/mounts.
type MountEntry struct {
	Device     string
	Mountpoint string
	FSType     string
}

// FilesystemStat holds capacity statistics for a real mounted filesystem.
type FilesystemStat struct {
	Device     string
	Mountpoint string
	FSType     string
	SizeBytes  float64
	FreeBytes  float64
	AvailBytes float64
}

// DiskIOStat holds cumulative block device I/O counters.
type DiskIOStat struct {
	Device          string
	ReadsCompleted  float64
	WritesCompleted float64
	ReadBytes       float64
	WrittenBytes    float64
}

// NetDevStat holds cumulative network interface counters.
type NetDevStat struct {
	Device    string
	RxBytes   float64
	RxPackets float64
	RxErrors  float64
	RxDrop    float64
	TxBytes   float64
	TxPackets float64
	TxErrors  float64
	TxDrop    float64
}

// FileFDStat holds allocated and maximum kernel file descriptors.
type FileFDStat struct {
	Allocated float64
	Maximum   float64
}

// UnameInfo holds host kernel/OS identity labels for node_uname_info.
type UnameInfo struct {
	Sysname  string
	Nodename string
	Release  string
	Version  string
	Machine  string
}

const userHZ = 100.0 // Standard Linux USER_HZ clock ticks per second

// ParseProcStat parses per-core lines (cpu0, cpu1, ...) from /proc/stat into seconds.
func ParseProcStat(r io.Reader) ([]CPUStat, error) {
	var stats []CPUStat
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "cpu") || strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		cpuLabel := strings.TrimPrefix(fields[0], "cpu")
		if _, err := strconv.Atoi(cpuLabel); err != nil {
			continue
		}
		parse := func(idx int) float64 {
			if idx >= len(fields) {
				return 0
			}
			v, err := strconv.ParseFloat(fields[idx], 64)
			if err != nil {
				return 0
			}
			return v / userHZ
		}
		stats = append(stats, CPUStat{
			CPU:     cpuLabel,
			User:    parse(1),
			Nice:    parse(2),
			System:  parse(3),
			Idle:    parse(4),
			IOWait:  parse(5),
			IRQ:     parse(6),
			SoftIRQ: parse(7),
			Steal:   parse(8),
		})
	}
	return stats, scanner.Err()
}

// ParseProcMeminfo parses /proc/meminfo kB values into bytes.
func ParseProcMeminfo(r io.Reader) (MemoryStat, error) {
	var mem MemoryStat
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		val, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}
		bytesVal := val
		if len(fields) >= 3 && strings.EqualFold(fields[2], "kB") {
			bytesVal = val * 1024.0
		}
		switch key {
		case "MemTotal":
			mem.MemTotal = bytesVal
		case "MemFree":
			mem.MemFree = bytesVal
		case "MemAvailable":
			mem.MemAvailable = bytesVal
		case "Buffers":
			mem.Buffers = bytesVal
		case "Cached":
			mem.Cached = bytesVal
		case "SwapTotal":
			mem.SwapTotal = bytesVal
		case "SwapFree":
			mem.SwapFree = bytesVal
		}
	}
	return mem, scanner.Err()
}

// ParseProcLoadavg parses /proc/loadavg.
func ParseProcLoadavg(r io.Reader) (LoadAvg, error) {
	data, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil {
		return LoadAvg{}, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return LoadAvg{}, fmt.Errorf("invalid loadavg format: %q", strings.TrimSpace(string(data)))
	}
	l1, err1 := strconv.ParseFloat(fields[0], 64)
	l5, err2 := strconv.ParseFloat(fields[1], 64)
	l15, err3 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return LoadAvg{}, fmt.Errorf("failed parsing loadavg values: %q", strings.TrimSpace(string(data)))
	}
	return LoadAvg{Load1: l1, Load5: l5, Load15: l15}, nil
}

// ParseProcNetDev parses /proc/net/dev per-interface counters.
func ParseProcNetDev(r io.Reader) ([]NetDevStat, error) {
	var devs []NetDevStat
	scanner := bufio.NewScanner(r)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		if lineNo <= 2 {
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		name := strings.TrimSpace(line[:colon])
		if name == "" {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) < 12 {
			continue
		}
		pf := func(idx int) float64 {
			v, err := strconv.ParseFloat(fields[idx], 64)
			if err != nil {
				return 0
			}
			return v
		}
		devs = append(devs, NetDevStat{
			Device:    name,
			RxBytes:   pf(0),
			RxPackets: pf(1),
			RxErrors:  pf(2),
			RxDrop:    pf(3),
			TxBytes:   pf(8),
			TxPackets: pf(9),
			TxErrors:  pf(10),
			TxDrop:    pf(11),
		})
	}
	return devs, scanner.Err()
}

// ParseProcDiskstats parses /proc/diskstats into per-device read/write counts and bytes.
func ParseProcDiskstats(r io.Reader) ([]DiskIOStat, error) {
	var disks []DiskIOStat
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 {
			continue
		}
		name := fields[2]
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "zram") {
			continue
		}
		pf := func(idx int) float64 {
			v, err := strconv.ParseFloat(fields[idx], 64)
			if err != nil {
				return 0
			}
			return v
		}
		disks = append(disks, DiskIOStat{
			Device:          name,
			ReadsCompleted:  pf(3),
			ReadBytes:       pf(5) * 512.0,
			WritesCompleted: pf(7),
			WrittenBytes:    pf(9) * 512.0,
		})
	}
	return disks, scanner.Err()
}

// ParseProcUptime parses host uptime in seconds from /proc/uptime.
func ParseProcUptime(r io.Reader) (float64, error) {
	data, err := io.ReadAll(io.LimitReader(r, 1024))
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 1 {
		return 0, fmt.Errorf("empty uptime")
	}
	return strconv.ParseFloat(fields[0], 64)
}

// ParseProcFileNR parses allocated and maximum file descriptors from /proc/sys/fs/file-nr.
func ParseProcFileNR(r io.Reader) (FileFDStat, error) {
	data, err := io.ReadAll(io.LimitReader(r, 1024))
	if err != nil {
		return FileFDStat{}, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return FileFDStat{}, fmt.Errorf("invalid file-nr format: %q", strings.TrimSpace(string(data)))
	}
	alloc, err1 := strconv.ParseFloat(fields[0], 64)
	maxFD, err2 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err2 != nil {
		return FileFDStat{}, fmt.Errorf("failed parsing file-nr: %q", strings.TrimSpace(string(data)))
	}
	return FileFDStat{Allocated: alloc, Maximum: maxFD}, nil
}

var ignoredFSTypes = map[string]struct{}{
	"proc": {}, "sysfs": {}, "tmpfs": {}, "devtmpfs": {}, "devpts": {},
	"cgroup": {}, "cgroup2": {}, "overlay": {}, "squashfs": {}, "autofs": {},
	"nsfs": {}, "tracefs": {}, "mqueue": {}, "hugetlbfs": {}, "fusectl": {},
	"pstore": {}, "bpf": {}, "debugfs": {}, "securityfs": {}, "configfs": {},
	"rpc_pipefs": {}, "ramfs": {}, "binfmt_misc": {}, "fuse.lxcfs": {},
}

// ParseProcMounts parses /proc/mounts and filters out pseudo/virtual filesystems.
func ParseProcMounts(r io.Reader) ([]MountEntry, error) {
	var mounts []MountEntry
	seen := make(map[string]struct{})
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		dev := fields[0]
		mp := unescapeMountField(fields[1])
		fsType := fields[2]
		if _, ignored := ignoredFSTypes[fsType]; ignored {
			continue
		}
		if strings.HasPrefix(mp, "/proc") || strings.HasPrefix(mp, "/sys") || strings.HasPrefix(mp, "/dev") {
			continue
		}
		key := dev + "|" + mp
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		mounts = append(mounts, MountEntry{
			Device:     dev,
			Mountpoint: mp,
			FSType:     fsType,
		})
	}
	return mounts, scanner.Err()
}

func unescapeMountField(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

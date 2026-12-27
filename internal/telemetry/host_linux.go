//go:build linux

package telemetry

import (
	"os"
	"runtime"
	"strings"
	"syscall"
)

func utsCharsToString[T ~int8 | ~uint8](arr []T) string {
	buf := make([]byte, 0, len(arr))
	for _, c := range arr {
		if c == 0 {
			break
		}
		buf = append(buf, byte(c))
	}
	return string(buf)
}

// CollectHostSnapshot gathers live host metrics from Linux /proc and statfs syscalls.
func CollectHostSnapshot() HostSnapshot {
	snap := HostSnapshot{
		NumCPU: runtime.NumCPU(),
	}

	if f, err := os.Open("/proc/stat"); err == nil {
		snap.CPUs, _ = ParseProcStat(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		snap.Memory, _ = ParseProcMeminfo(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/loadavg"); err == nil {
		snap.Load, _ = ParseProcLoadavg(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/net/dev"); err == nil {
		snap.Networks, _ = ParseProcNetDev(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/diskstats"); err == nil {
		snap.Disks, _ = ParseProcDiskstats(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/uptime"); err == nil {
		snap.UptimeSec, _ = ParseProcUptime(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/sys/fs/file-nr"); err == nil {
		snap.FileFD, _ = ParseProcFileNR(f)
		_ = f.Close()
	}

	if f, err := os.Open("/proc/mounts"); err == nil {
		mounts, mErr := ParseProcMounts(f)
		_ = f.Close()
		if mErr == nil {
			seenDev := make(map[string]struct{})
			for _, m := range mounts {
				if strings.HasPrefix(m.Device, "/") {
					if _, dup := seenDev[m.Device+"|"+m.Mountpoint]; dup {
						continue
					}
					seenDev[m.Device+"|"+m.Mountpoint] = struct{}{}
				}
				var st syscall.Statfs_t
				if err := syscall.Statfs(m.Mountpoint, &st); err != nil {
					continue
				}
				bsize := float64(st.Bsize)
				snap.Filesystems = append(snap.Filesystems, FilesystemStat{
					Device:     m.Device,
					Mountpoint: m.Mountpoint,
					FSType:     m.FSType,
					SizeBytes:  float64(st.Blocks) * bsize,
					FreeBytes:  float64(st.Bfree) * bsize,
					AvailBytes: float64(st.Bavail) * bsize,
				})
			}
		}
	}

	var uts syscall.Utsname
	if err := syscall.Uname(&uts); err == nil {
		snap.Uname = UnameInfo{
			Sysname:  utsCharsToString(uts.Sysname[:]),
			Nodename: utsCharsToString(uts.Nodename[:]),
			Release:  utsCharsToString(uts.Release[:]),
			Version:  utsCharsToString(uts.Version[:]),
			Machine:  utsCharsToString(uts.Machine[:]),
		}
	}
	if snap.Uname.Nodename == "" {
		snap.Uname.Nodename, _ = os.Hostname()
	}
	return snap
}

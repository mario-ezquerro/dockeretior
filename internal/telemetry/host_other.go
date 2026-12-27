//go:build !linux

package telemetry

import (
	"os"
	"runtime"
)

// CollectHostSnapshot returns basic host metadata on non-Linux platforms.
func CollectHostSnapshot() HostSnapshot {
	host, _ := os.Hostname()
	return HostSnapshot{
		NumCPU: runtime.NumCPU(),
		Uname: UnameInfo{
			Sysname:  runtime.GOOS,
			Nodename: host,
			Machine:  runtime.GOARCH,
		},
	}
}

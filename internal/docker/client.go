package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// Client wraps the official Docker engine client.
type Client struct {
	cli     *client.Client
	tracker *MetricsTracker
}

// detectDockerSocket looks for standard Docker sockets across Linux, macOS (Intel & Apple Silicon), Docker Desktop, OrbStack, and Colima.
func detectDockerSocket() string {
	if host := os.Getenv("DOCKER_HOST"); host != "" {
		return host
	}

	homeDir, _ := os.UserHomeDir()
	candidateSockets := []string{
		"/var/run/docker.sock",
	}

	if homeDir != "" {
		// macOS Docker Desktop socket
		candidateSockets = append(candidateSockets, filepath.Join(homeDir, ".docker", "run", "docker.sock"))
		// macOS OrbStack socket
		candidateSockets = append(candidateSockets, filepath.Join(homeDir, ".orbstack", "run", "docker.sock"))
		// macOS Colima socket
		candidateSockets = append(candidateSockets, filepath.Join(homeDir, ".colima", "default", "docker.sock"))
		// Linux rootless socket
		if runtime.GOOS == "linux" {
			uid := os.Getuid()
			candidateSockets = append(candidateSockets, fmt.Sprintf("/run/user/%d/docker.sock", uid))
		}
	}

	for _, sock := range candidateSockets {
		if fi, err := os.Stat(sock); err == nil && (fi.Mode()&os.ModeSocket != 0 || fi.Mode().IsRegular()) {
			// Test connectivity with a fast dial
			c, err := net.DialTimeout("unix", sock, 300*time.Millisecond)
			if err == nil {
				_ = c.Close()
				return "unix://" + sock
			}
		}
	}

	return ""
}

// NewClient initializes a new Docker client with multi-platform socket detection.
func NewClient() (*Client, error) {
	opts := []client.Opt{
		client.FromEnv,
		client.WithAPIVersionNegotiation(),
	}

	if customHost := detectDockerSocket(); customHost != "" && os.Getenv("DOCKER_HOST") == "" {
		opts = append(opts, client.WithHost(customHost))
	}

	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create docker client: %w", err)
	}

	// Quick health check / ping
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err = cli.Ping(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to ping docker daemon: %w", err)
	}

	return &Client{
		cli:     cli,
		tracker: NewMetricsTracker(),
	}, nil
}

// ListContainers returns containers (either running only or all if all is true).
func (c *Client) ListContainers(ctx context.Context, all bool) ([]types.Container, error) {
	return c.cli.ContainerList(ctx, container.ListOptions{All: all})
}

// RestartContainer restarts a container by its ID or name.
func (c *Client) RestartContainer(ctx context.Context, id string) error {
	stopTimeout := 10
	return c.cli.ContainerRestart(ctx, id, container.StopOptions{Timeout: &stopTimeout})
}

// StopContainer stops a running container.
func (c *Client) StopContainer(ctx context.Context, id string) error {
	stopTimeout := 10
	return c.cli.ContainerStop(ctx, id, container.StopOptions{Timeout: &stopTimeout})
}

// StartContainer starts a stopped container.
func (c *Client) StartContainer(ctx context.Context, id string) error {
	return c.cli.ContainerStart(ctx, id, container.StartOptions{})
}

// PauseContainer pauses processes in a running container.
func (c *Client) PauseContainer(ctx context.Context, id string) error {
	return c.cli.ContainerPause(ctx, id)
}

// UnpauseContainer resumes processes in a paused container.
func (c *Client) UnpauseContainer(ctx context.Context, id string) error {
	return c.cli.ContainerUnpause(ctx, id)
}

// RemoveContainer removes a container.
func (c *Client) RemoveContainer(ctx context.Context, id string, force bool) error {
	return c.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: force})
}

// InspectContainer returns full detailed JSON inspection struct.
func (c *Client) InspectContainer(ctx context.Context, id string) (types.ContainerJSON, error) {
	return c.cli.ContainerInspect(ctx, id)
}

// ListNetworks returns all networks configured in the Docker engine.
func (c *Client) ListNetworks(ctx context.Context) ([]types.NetworkResource, error) {
	return c.cli.NetworkList(ctx, types.NetworkListOptions{})
}

const maxExecOutputBytes = 256 << 10 // 256 KiB cap for non-interactive exec probes

// ExecCommand executes a non-interactive command inside a running container and returns its stdout.
func (c *Client) ExecCommand(ctx context.Context, id string, cmd []string) (string, error) {
	resp, err := c.cli.ContainerExecCreate(ctx, id, types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Tty:          false,
		Cmd:          cmd,
	})
	if err != nil {
		return "", err
	}

	hijack, err := c.cli.ContainerExecAttach(ctx, resp.ID, types.ExecStartCheck{Tty: false})
	if err != nil {
		return "", err
	}
	defer hijack.Close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			hijack.Close()
		case <-done:
		}
	}()

	var stdout, stderr bytes.Buffer
	limited := io.LimitReader(hijack.Reader, maxExecOutputBytes)
	_, copyErr := stdcopy.StdCopy(&stdout, &stderr, limited)
	if copyErr != nil && stdout.Len() == 0 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", copyErr
	}
	return stdout.String(), nil
}

// GetContainerLogs returns a stream of stdout/stderr logs for a given container.
func (c *Client) GetContainerLogs(ctx context.Context, id string, tail string) (io.ReadCloser, error) {
	opts := container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     false,
		Tail:       tail,
		Timestamps: true,
	}
	return c.cli.ContainerLogs(ctx, id, opts)
}

const maxLogBytes = 2 << 20 // 2 MiB cap to avoid unbounded memory usage

// DemultiplexLogs decodes Docker's stdout/stderr log stream (handling TTY vs multiplexed frames).
func DemultiplexLogs(r io.Reader, isTTY bool) (string, error) {
	limited := io.LimitReader(r, maxLogBytes)
	if isTTY {
		data, err := io.ReadAll(limited)
		if err != nil {
			return string(data), err
		}
		return string(data), nil
	}

	var buf bytes.Buffer
	if _, err := stdcopy.StdCopy(&buf, &buf, limited); err != nil {
		return buf.String(), err
	}
	return buf.String(), nil
}

// FetchContainerLogs fetches and demultiplexes the tail logs of a container.
func (c *Client) FetchContainerLogs(ctx context.Context, id string, tail string) (string, error) {
	inspectCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var isTTY bool
	if insp, err := c.InspectContainer(inspectCtx, id); err == nil && insp.Config != nil {
		isTTY = insp.Config.Tty
	}

	reader, err := c.GetContainerLogs(ctx, id, tail)
	if err != nil {
		return "", err
	}
	defer reader.Close()

	return DemultiplexLogs(reader, isTTY)
}

// ServerInfo returns system information from the Docker daemon.
func (c *Client) ServerInfo(ctx context.Context) (system.Info, error) {
	return c.cli.Info(ctx)
}

// DiskUsage returns Docker data usage (images, containers, volumes, build cache).
func (c *Client) DiskUsage(ctx context.Context) (types.DiskUsage, error) {
	return c.cli.DiskUsage(ctx, types.DiskUsageOptions{})
}

// PruneUnused removes dangling images and unused build cache, returning freed bytes and any errors.
// Volumes are intentionally excluded to avoid accidental data loss.
func (c *Client) PruneUnused(ctx context.Context) (uint64, error) {
	var totalFreed uint64
	var errs []error

	imgReport, err := c.cli.ImagesPrune(ctx, filters.NewArgs())
	if err != nil {
		errs = append(errs, fmt.Errorf("images prune: %w", err))
	} else {
		totalFreed += imgReport.SpaceReclaimed
	}

	cacheReport, err := c.cli.BuildCachePrune(ctx, types.BuildCachePruneOptions{})
	if err != nil {
		errs = append(errs, fmt.Errorf("build cache prune: %w", err))
	} else {
		totalFreed += cacheReport.SpaceReclaimed
	}

	return totalFreed, errors.Join(errs...)
}

// Close closes the underlying docker client transport.
func (c *Client) Close() error {
	if c.cli != nil {
		return c.cli.Close()
	}
	return nil
}

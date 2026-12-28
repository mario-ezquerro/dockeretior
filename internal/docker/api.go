package docker

import (
	"context"
	"io"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/system"
)

// API defines the contract used by AutoDoctor, TUI, and CLI to interact with Docker.
type API interface {
	ListContainers(ctx context.Context, all bool) ([]types.Container, error)
	RestartContainer(ctx context.Context, id string) error
	StopContainer(ctx context.Context, id string) error
	StartContainer(ctx context.Context, id string) error
	PauseContainer(ctx context.Context, id string) error
	UnpauseContainer(ctx context.Context, id string) error
	RemoveContainer(ctx context.Context, id string, force bool) error
	InspectContainer(ctx context.Context, id string) (types.ContainerJSON, error)
	ListNetworks(ctx context.Context) ([]types.NetworkResource, error)
	ExecCommand(ctx context.Context, id string, cmd []string) (string, error)
	GetContainerLogs(ctx context.Context, id string, tail string) (io.ReadCloser, error)
	FetchContainerLogs(ctx context.Context, id string, tail string) (string, error)
	FetchContainerMetrics(ctx context.Context, cInfo types.Container) (*ContainerMetrics, error)
	ServerInfo(ctx context.Context) (system.Info, error)
	DiskUsage(ctx context.Context) (types.DiskUsage, error)
	PruneUnused(ctx context.Context) (uint64, error)
	Close() error
}

var _ API = (*Client)(nil)

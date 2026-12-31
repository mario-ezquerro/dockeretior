package autodoctor

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/api/types/volume"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/history"
)

type fakeDockerAPI struct {
	serverInfo system.Info
	containers []types.Container
	inspects   map[string]types.ContainerJSON
	metrics    map[string]*docker.ContainerMetrics
	diskUsage  types.DiskUsage
	listErr    error
	diskErr    error
}

func (f *fakeDockerAPI) ListContainers(context.Context, bool) ([]types.Container, error) {
	return f.containers, f.listErr
}
func (f *fakeDockerAPI) RestartContainer(context.Context, string) error { return nil }
func (f *fakeDockerAPI) StopContainer(context.Context, string) error    { return nil }
func (f *fakeDockerAPI) StartContainer(context.Context, string) error   { return nil }
func (f *fakeDockerAPI) PauseContainer(context.Context, string) error   { return nil }
func (f *fakeDockerAPI) UnpauseContainer(context.Context, string) error { return nil }
func (f *fakeDockerAPI) RemoveContainer(context.Context, string, bool) error {
	return nil
}
func (f *fakeDockerAPI) InspectContainer(_ context.Context, id string) (types.ContainerJSON, error) {
	return f.inspects[id], nil
}
func (f *fakeDockerAPI) ListNetworks(context.Context) ([]types.NetworkResource, error) {
	return nil, nil
}
func (f *fakeDockerAPI) ExecCommand(context.Context, string, []string) (string, error) {
	return "", nil
}
func (f *fakeDockerAPI) GetContainerLogs(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (f *fakeDockerAPI) FetchContainerLogs(context.Context, string, string) (string, error) {
	return "", nil
}
func (f *fakeDockerAPI) FetchContainerMetrics(_ context.Context, c types.Container) (*docker.ContainerMetrics, error) {
	if m, ok := f.metrics[c.ID]; ok {
		return m, nil
	}
	return &docker.ContainerMetrics{ContainerID: c.ID}, nil
}
func (f *fakeDockerAPI) ServerInfo(context.Context) (system.Info, error) {
	return f.serverInfo, nil
}
func (f *fakeDockerAPI) DiskUsage(context.Context) (types.DiskUsage, error) {
	return f.diskUsage, f.diskErr
}
func (f *fakeDockerAPI) PruneUnused(context.Context) (uint64, error) { return 0, nil }
func (f *fakeDockerAPI) Close() error                                { return nil }

func TestComputeHealthScore(t *testing.T) {
	tests := []struct {
		name      string
		issues    []Issue
		wantScore int
		wantBadge string
	}{
		{"No issues", nil, 100, "🟢"},
		{"One warning", []Issue{{Severity: SeverityWarning}}, 95, "🟢"},
		{"Two criticals", []Issue{{Severity: SeverityCritical}, {Severity: SeverityCritical}}, 70, "🟡"},
		{"Three criticals", []Issue{{Severity: SeverityCritical}, {Severity: SeverityCritical}, {Severity: SeverityCritical}}, 55, "🔴"},
		{"Floor at zero", []Issue{
			{Severity: SeverityCritical}, {Severity: SeverityCritical}, {Severity: SeverityCritical}, {Severity: SeverityCritical},
			{Severity: SeverityCritical}, {Severity: SeverityCritical}, {Severity: SeverityCritical}, {Severity: SeverityCritical},
		}, 0, "🔴"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			score, _, badge := ComputeHealthScore(tt.issues)
			if score != tt.wantScore || badge != tt.wantBadge {
				t.Errorf("got (%d, %s), want (%d, %s)", score, badge, tt.wantScore, tt.wantBadge)
			}
		})
	}
}

func TestNilClientAudit(t *testing.T) {
	if _, err := RunAudit(context.Background(), nil); err == nil {
		t.Errorf("expected error when running audit with nil client")
	}
}

func TestAuditReportsContainerAndStorageQueryFailures(t *testing.T) {
	api := &fakeDockerAPI{
		listErr: errors.New("list unavailable"),
		diskErr: errors.New("disk unavailable"),
	}
	report, err := RunAuditWithOptions(context.Background(), api, AuditOptions{DisableHistory: true})
	if err != nil {
		t.Fatalf("RunAuditWithOptions failed: %v", err)
	}

	statuses := make(map[string]SubsystemStatus)
	for _, subsystem := range report.Subsystems {
		statuses[subsystem.Name] = subsystem
	}
	if statuses["Contenedores"].Status != SeverityCritical {
		t.Errorf("container status = %s, want CRITICAL", statuses["Contenedores"].Status)
	}
	if statuses["Almacenamiento"].Status != SeverityWarning {
		t.Errorf("storage status = %s, want WARNING", statuses["Almacenamiento"].Status)
	}
	if statuses["Almacenamiento"].Summary == "" {
		t.Error("expected storage failure summary")
	}
}

func TestRunAuditWithOptions(t *testing.T) {
	histPath := filepath.Join(t.TempDir(), "history.json")
	hs := history.LoadHistory(histPath)
	_ = hs.RecordSnapshot(history.Snapshot{
		Timestamp:   time.Now().Add(-15 * time.Minute),
		DockerBytes: 1024,
		Containers: map[string]history.ContainerSample{
			"pg": {ID: "pg1234567890", Name: "pg", MemoryBytes: 100 * 1024 * 1024, RestartCount: 0, State: "running"},
		},
	})

	fake := &fakeDockerAPI{
		serverInfo: system.Info{ServerVersion: "27.0.0", OperatingSystem: "Linux", NCPU: 4, MemTotal: 8 << 30},
		containers: []types.Container{
			{ID: "oom1234567890", Names: []string{"/oom-app"}, State: "exited"},
			{ID: "kill123456789", Names: []string{"/sigkill-app"}, State: "exited"},
			{ID: "priv123456789", Names: []string{"/priv-app"}, State: "running"},
			{ID: "pg1234567890", Names: []string{"/pg"}, State: "running", Ports: []types.Port{
				{IP: "0.0.0.0", PublicPort: 5432, PrivatePort: 5432},
				{IP: "::", PublicPort: 5432, PrivatePort: 5432}, // duplicate IPv6
			}},
		},
		inspects: map[string]types.ContainerJSON{
			"oom1234567890": {
				ContainerJSONBase: &types.ContainerJSONBase{
					State:      &types.ContainerState{Running: false, OOMKilled: true, ExitCode: 137},
					HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 512 << 20}},
				},
			},
			"kill123456789": {
				ContainerJSONBase: &types.ContainerJSONBase{
					State: &types.ContainerState{Running: false, OOMKilled: false, ExitCode: 137},
				},
			},
			"priv123456789": {
				ContainerJSONBase: &types.ContainerJSONBase{
					State:      &types.ContainerState{Running: true},
					HostConfig: &container.HostConfig{Privileged: true},
				},
			},
			"pg1234567890": {
				ContainerJSONBase: &types.ContainerJSONBase{
					State:      &types.ContainerState{Running: true},
					HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 0}},
				},
			},
		},
		metrics: map[string]*docker.ContainerMetrics{
			"pg1234567890": {ContainerID: "pg1234567890", MemUsage: 220 * 1024 * 1024, CPUPercent: 12.5},
		},
		diskUsage: types.DiskUsage{
			LayersSize: 6 << 30,
			Images: []*image.Summary{
				{ID: "img1", Size: 5 << 30, SharedSize: 2 << 30, Containers: 0, RepoTags: []string{"<none>:<none>"}},
				{ID: "img2", Size: 5 << 30, SharedSize: 2 << 30, Containers: 1, RepoTags: []string{"app:v1"}},
			},
			Volumes: []*volume.Volume{
				{Name: "vol1", UsageData: &volume.UsageData{Size: 1 << 30, RefCount: 0}},
			},
		},
	}

	rep, err := RunAuditWithOptions(context.Background(), fake, AuditOptions{HistoryPath: histPath})
	if err != nil {
		t.Fatalf("RunAuditWithOptions failed: %v", err)
	}

	// Verify OOM vs SIGKILL distinction
	var hasOOM, hasSIGKILL bool
	var pgPortIssues int
	var secSubsystem Severity
	for _, iss := range rep.Issues {
		if strings.HasPrefix(iss.ID, "oom_") && iss.Severity == SeverityCritical {
			hasOOM = true
		}
		if strings.HasPrefix(iss.ID, "sigkill_") && iss.Severity == SeverityWarning {
			hasSIGKILL = true
		}
		if strings.HasPrefix(iss.ID, "sec_port_pg1234567890_5432") {
			pgPortIssues++
		}
	}
	if !hasOOM || !hasSIGKILL {
		t.Errorf("expected both OOM critical and SIGKILL warning issues, got hasOOM=%v hasSIGKILL=%v", hasOOM, hasSIGKILL)
	}
	if pgPortIssues != 1 {
		t.Errorf("expected deduplicated single port issue for 0.0.0.0+::, got %d", pgPortIssues)
	}

	for _, sub := range rep.Subsystems {
		if sub.Name == "Seguridad" {
			secSubsystem = sub.Status
		}
	}
	if secSubsystem != SeverityCritical {
		t.Errorf("expected Security subsystem CRITICAL for privileged container, got %s", secSubsystem)
	}

	// Storage must deduct shared image size: (5-2) GiB unused image + 1 GiB volume = 4 GiB reclaimable
	wantReclaim := int64(4 << 30)
	if rep.Storage.TotalReclaimableBytes != wantReclaim {
		t.Errorf("expected reclaimable %d, got %d", wantReclaim, rep.Storage.TotalReclaimableBytes)
	}
	if rep.Storage.ImagesTotalBytes != int64(6<<30) {
		t.Errorf("expected LayersSize 6GiB, got %d", rep.Storage.ImagesTotalBytes)
	}

	// Verify REAL RAM snapshot recorded and trend detected (100MB -> 220MB = +120%)
	var foundRAMTrend bool
	for _, tr := range rep.Trends {
		if tr.Target == "pg" && tr.Metric == "Consumo de RAM" {
			foundRAMTrend = true
		}
	}
	if !foundRAMTrend {
		t.Errorf("expected real RAM creep trend for pg, got trends: %+v", rep.Trends)
	}
}

func TestRunAuditTelemetryNoAuthWarning(t *testing.T) {
	rep, err := RunAuditWithOptions(context.Background(), &fakeDockerAPI{}, AuditOptions{
		DisableHistory:       true,
		TelemetryExposedAddr: ":8080",
	})
	if err != nil {
		t.Fatalf("RunAuditWithOptions failed: %v", err)
	}
	var found bool
	for _, iss := range rep.Issues {
		if iss.ID == "sec_telemetry_no_auth" && iss.Category == CategorySecurity && iss.Severity == SeverityWarning {
			found = true
		}
	}
	if !found {
		t.Errorf("expected sec_telemetry_no_auth warning issue, got %+v", rep.Issues)
	}
}

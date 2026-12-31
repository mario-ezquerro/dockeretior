package telemetry

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/netmon"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

const (
	defaultListenAddr     = ":8080"
	defaultMetricsPath    = "/metrics"
	defaultScrapeInterval = 15 * time.Second
	defaultAuditInterval  = 60 * time.Second
	maxScrapeWorkers      = 8
)

// Config configures the OpenTelemetry + Prometheus exporter daemon.
type Config struct {
	ListenAddr     string
	MetricsPath    string
	OTLPEndpoint   string
	ScrapeInterval time.Duration
	AuditInterval  time.Duration
	Version        string
	WebConfigPath  string
	WebConfig      *WebConfig
}

func (c Config) withDefaults() Config {
	if c.ListenAddr == "" {
		c.ListenAddr = defaultListenAddr
	}
	if c.MetricsPath == "" {
		c.MetricsPath = defaultMetricsPath
	}
	if !strings.HasPrefix(c.MetricsPath, "/") {
		c.MetricsPath = "/" + c.MetricsPath
	}
	if c.ScrapeInterval <= 0 {
		c.ScrapeInterval = defaultScrapeInterval
	}
	if c.AuditInterval <= 0 {
		c.AuditInterval = defaultAuditInterval
	}
	if c.Version == "" {
		c.Version = "1.7.3"
	}
	return c
}

// ContainerTelemetry holds cached per-container metrics and inspection metadata.
type ContainerTelemetry struct {
	Metrics      *docker.ContainerMetrics
	NetSummary   netmon.QuickNetSummary
	RestartCount int
	OOMKilled    bool
	LastSeenUnix float64
}

// Exporter bridges host (/proc), Docker containers, and AutoDoctor diagnostics
// into OpenTelemetry instruments exposed for Prometheus scraping (and optional OTLP push).
type Exporter struct {
	cfg      Config
	cli      docker.API
	reg      *prometheus.Registry
	provider *sdkmetric.MeterProvider
	hostFn   func() HostSnapshot

	mu            sync.RWMutex
	containers    []ContainerTelemetry
	audit         *autodoctor.HealthReport
	lastScrapeSec float64
	dockerUp      float64
	lastAuditAt   time.Time
}

// NewExporter initializes OpenTelemetry instruments backed by a dedicated Prometheus registry.
func NewExporter(ctx context.Context, cfg Config, cli docker.API) (*Exporter, error) {
	return NewExporterWithHostFunc(ctx, cfg, cli, CollectHostSnapshot)
}

// NewExporterWithHostFunc allows injecting a custom host snapshot collector for deterministic testing.
func NewExporterWithHostFunc(ctx context.Context, cfg Config, cli docker.API, hostFn func() HostSnapshot) (*Exporter, error) {
	cfg = cfg.withDefaults()
	if hostFn == nil {
		hostFn = CollectHostSnapshot
	}

	reg := prometheus.NewRegistry()
	promExp, err := otelprom.New(
		otelprom.WithRegisterer(reg),
		otelprom.WithoutScopeInfo(),
	)
	if err != nil {
		return nil, fmt.Errorf("create otel prometheus exporter: %w", err)
	}

	hostname, _ := os.Hostname()
	res := resource.NewSchemaless(
		attribute.String("service.name", "dockeretior"),
		attribute.String("service.version", cfg.Version),
		attribute.String("host.name", hostname),
	)

	opts := []sdkmetric.Option{
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(promExp),
	}

	if cfg.OTLPEndpoint != "" {
		otlpExp, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(cfg.OTLPEndpoint))
		if err != nil {
			return nil, fmt.Errorf("create otlp http metric exporter: %w", err)
		}
		opts = append(opts, sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(otlpExp, sdkmetric.WithInterval(cfg.ScrapeInterval)),
		))
	}

	provider := sdkmetric.NewMeterProvider(opts...)
	e := &Exporter{
		cfg:      cfg,
		cli:      cli,
		reg:      reg,
		provider: provider,
		hostFn:   hostFn,
	}

	if err := e.registerInstruments(); err != nil {
		_ = provider.Shutdown(ctx)
		return nil, err
	}

	return e, nil
}

// Registry returns the dedicated Prometheus registry backing /metrics.
func (e *Exporter) Registry() *prometheus.Registry {
	return e.reg
}

// Config returns the resolved exporter configuration.
func (e *Exporter) Config() Config {
	return e.cfg
}

// RefreshNow collects container metrics (and AutoDoctor audit if due) into the cached snapshot.
func (e *Exporter) RefreshNow(ctx context.Context, forceAudit bool) {
	start := time.Now()
	if e.cli == nil {
		e.mu.Lock()
		e.dockerUp = 0
		e.lastScrapeSec = time.Since(start).Seconds()
		e.mu.Unlock()
		return
	}

	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	containers, err := e.cli.ListContainers(listCtx, true)
	cancel()
	if err != nil {
		e.mu.Lock()
		e.dockerUp = 0
		e.lastScrapeSec = time.Since(start).Seconds()
		e.mu.Unlock()
		return
	}

	results := make([]ContainerTelemetry, len(containers))
	sem := make(chan struct{}, maxScrapeWorkers)
	var wg sync.WaitGroup
	nowUnix := float64(time.Now().Unix())

	for i, c := range containers {
		wg.Add(1)
		go func(idx int, info types.Container) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			cCtx, cCancel := context.WithTimeout(ctx, 3*time.Second)
			m, _ := e.cli.FetchContainerMetrics(cCtx, info)
			insp, iErr := e.cli.InspectContainer(cCtx, info.ID)
			cCancel()

			if m == nil {
				name := "unnamed"
				if len(info.Names) > 0 {
					name = strings.TrimPrefix(info.Names[0], "/")
				}
				m = &docker.ContainerMetrics{
					ContainerID:    info.ID,
					Name:           name,
					Image:          info.Image,
					State:          info.State,
					Status:         info.Status,
					IsRunning:      strings.ToLower(info.State) == "running",
					ComposeProject: info.Labels["com.docker.compose.project"],
					ComposeService: info.Labels["com.docker.compose.service"],
				}
			}

			ct := ContainerTelemetry{
				Metrics:      m,
				LastSeenUnix: nowUnix,
			}
			if iErr == nil {
				ct.RestartCount = insp.RestartCount
				if insp.State != nil {
					ct.OOMKilled = insp.State.OOMKilled
					if insp.State.Running && insp.State.Pid > 0 {
						ct.NetSummary = netmon.QuickHostProcSummary(insp.State.Pid)
					}
				}
			}
			results[idx] = ct
		}(i, c)
	}
	wg.Wait()

	// Filter any empty slot if ctx cancelled mid-scrape
	clean := make([]ContainerTelemetry, 0, len(results))
	for _, ct := range results {
		if ct.Metrics != nil {
			clean = append(clean, ct)
		}
	}

	e.mu.RLock()
	needAudit := forceAudit || e.audit == nil || time.Since(e.lastAuditAt) >= e.cfg.AuditInterval
	e.mu.RUnlock()

	var auditRep *autodoctor.HealthReport
	if needAudit && ctx.Err() == nil {
		aCtx, aCancel := context.WithTimeout(ctx, 10*time.Second)
		auditOpts := autodoctor.AuditOptions{DisableHistory: true}
		if !e.cfg.WebConfig.HasBasicAuth() && IsNonLoopbackAddr(e.cfg.ListenAddr) {
			auditOpts.TelemetryExposedAddr = e.cfg.ListenAddr
		}
		if rep, aErr := autodoctor.RunAuditWithOptions(aCtx, e.cli, auditOpts); aErr == nil {
			auditRep = rep
		}
		aCancel()
	}

	e.mu.Lock()
	e.containers = clean
	e.dockerUp = 1
	if auditRep != nil {
		e.audit = auditRep
		e.lastAuditAt = time.Now()
	}
	e.lastScrapeSec = time.Since(start).Seconds()
	e.mu.Unlock()
}

// Start runs background collection until ctx is canceled.
func (e *Exporter) Start(ctx context.Context) {
	e.RefreshNow(ctx, true)

	ticker := time.NewTicker(e.cfg.ScrapeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.RefreshNow(ctx, false)
		}
	}
}

// Shutdown flushes and shuts down the OpenTelemetry MeterProvider.
func (e *Exporter) Shutdown(ctx context.Context) error {
	if e.provider != nil {
		return e.provider.Shutdown(ctx)
	}
	return nil
}

func (e *Exporter) registerInstruments() error {
	meter := e.provider.Meter("dockeretior")

	// Host metrics (node_exporter-compatible names; no WithUnit to avoid double suffixes)
	nodeCPU, err := meter.Float64ObservableCounter("node_cpu_seconds", metric.WithDescription("Seconds the CPUs spent in each mode."))
	if err != nil {
		return err
	}
	nodeLoad1, err := meter.Float64ObservableGauge("node_load1", metric.WithDescription("1m load average."))
	if err != nil {
		return err
	}
	nodeLoad5, err := meter.Float64ObservableGauge("node_load5", metric.WithDescription("5m load average."))
	if err != nil {
		return err
	}
	nodeLoad15, err := meter.Float64ObservableGauge("node_load15", metric.WithDescription("15m load average."))
	if err != nil {
		return err
	}
	nodeMemTotal, err := meter.Float64ObservableGauge("node_memory_MemTotal_bytes", metric.WithDescription("Memory information field MemTotal_bytes."))
	if err != nil {
		return err
	}
	nodeMemFree, err := meter.Float64ObservableGauge("node_memory_MemFree_bytes", metric.WithDescription("Memory information field MemFree_bytes."))
	if err != nil {
		return err
	}
	nodeMemAvail, err := meter.Float64ObservableGauge("node_memory_MemAvailable_bytes", metric.WithDescription("Memory information field MemAvailable_bytes."))
	if err != nil {
		return err
	}
	nodeMemBuffers, err := meter.Float64ObservableGauge("node_memory_Buffers_bytes", metric.WithDescription("Memory information field Buffers_bytes."))
	if err != nil {
		return err
	}
	nodeMemCached, err := meter.Float64ObservableGauge("node_memory_Cached_bytes", metric.WithDescription("Memory information field Cached_bytes."))
	if err != nil {
		return err
	}
	nodeSwapTotal, err := meter.Float64ObservableGauge("node_memory_SwapTotal_bytes", metric.WithDescription("Memory information field SwapTotal_bytes."))
	if err != nil {
		return err
	}
	nodeSwapFree, err := meter.Float64ObservableGauge("node_memory_SwapFree_bytes", metric.WithDescription("Memory information field SwapFree_bytes."))
	if err != nil {
		return err
	}
	nodeFSSize, err := meter.Float64ObservableGauge("node_filesystem_size_bytes", metric.WithDescription("Filesystem size in bytes."))
	if err != nil {
		return err
	}
	nodeFSFree, err := meter.Float64ObservableGauge("node_filesystem_free_bytes", metric.WithDescription("Filesystem free space in bytes."))
	if err != nil {
		return err
	}
	nodeFSAvail, err := meter.Float64ObservableGauge("node_filesystem_avail_bytes", metric.WithDescription("Filesystem space available to non-root users in bytes."))
	if err != nil {
		return err
	}
	nodeDiskReadBytes, err := meter.Float64ObservableCounter("node_disk_read_bytes", metric.WithDescription("Total number of bytes read successfully."))
	if err != nil {
		return err
	}
	nodeDiskWrittenBytes, err := meter.Float64ObservableCounter("node_disk_written_bytes", metric.WithDescription("Total number of bytes written successfully."))
	if err != nil {
		return err
	}
	nodeDiskReadsCompleted, err := meter.Float64ObservableCounter("node_disk_reads_completed", metric.WithDescription("Total number of reads completed successfully."))
	if err != nil {
		return err
	}
	nodeDiskWritesCompleted, err := meter.Float64ObservableCounter("node_disk_writes_completed", metric.WithDescription("Total number of writes completed successfully."))
	if err != nil {
		return err
	}
	nodeNetRxBytes, err := meter.Float64ObservableCounter("node_network_receive_bytes", metric.WithDescription("Network device bytes received."))
	if err != nil {
		return err
	}
	nodeNetTxBytes, err := meter.Float64ObservableCounter("node_network_transmit_bytes", metric.WithDescription("Network device bytes transmitted."))
	if err != nil {
		return err
	}
	nodeNetRxPkts, err := meter.Float64ObservableCounter("node_network_receive_packets", metric.WithDescription("Network device packets received."))
	if err != nil {
		return err
	}
	nodeNetTxPkts, err := meter.Float64ObservableCounter("node_network_transmit_packets", metric.WithDescription("Network device packets transmitted."))
	if err != nil {
		return err
	}
	nodeNetRxErrs, err := meter.Float64ObservableCounter("node_network_receive_errs", metric.WithDescription("Network device receive errors."))
	if err != nil {
		return err
	}
	nodeNetTxErrs, err := meter.Float64ObservableCounter("node_network_transmit_errs", metric.WithDescription("Network device transmit errors."))
	if err != nil {
		return err
	}
	nodeNetRxDrop, err := meter.Float64ObservableCounter("node_network_receive_drop", metric.WithDescription("Network device received packets dropped."))
	if err != nil {
		return err
	}
	nodeNetTxDrop, err := meter.Float64ObservableCounter("node_network_transmit_drop", metric.WithDescription("Network device transmitted packets dropped."))
	if err != nil {
		return err
	}
	nodeUptime, err := meter.Float64ObservableGauge("node_uptime_seconds", metric.WithDescription("Host uptime in seconds."))
	if err != nil {
		return err
	}
	nodeFDAlloc, err := meter.Float64ObservableGauge("node_filefd_allocated", metric.WithDescription("Allocated file descriptors."))
	if err != nil {
		return err
	}
	nodeFDMax, err := meter.Float64ObservableGauge("node_filefd_maximum", metric.WithDescription("Maximum file descriptors."))
	if err != nil {
		return err
	}
	nodeUname, err := meter.Float64ObservableGauge("node_uname_info", metric.WithDescription("Labeled system information as provided by uname."))
	if err != nil {
		return err
	}

	// Container metrics (cAdvisor-compatible names)
	cCPUSeconds, err := meter.Float64ObservableCounter("container_cpu_usage_seconds", metric.WithDescription("Cumulative CPU time consumed by container in seconds."))
	if err != nil {
		return err
	}
	cCPUPercent, err := meter.Float64ObservableGauge("container_cpu_usage_percent", metric.WithDescription("Instantaneous container CPU usage percentage."))
	if err != nil {
		return err
	}
	cMemUsage, err := meter.Float64ObservableGauge("container_memory_usage_bytes", metric.WithDescription("Current raw container memory usage in bytes."))
	if err != nil {
		return err
	}
	cMemWorkingSet, err := meter.Float64ObservableGauge("container_memory_working_set_bytes", metric.WithDescription("Current container memory working set (excluding inactive file cache) in bytes."))
	if err != nil {
		return err
	}
	cMemCache, err := meter.Float64ObservableGauge("container_memory_cache_bytes", metric.WithDescription("Container inactive page cache memory in bytes."))
	if err != nil {
		return err
	}
	cMemMax, err := meter.Float64ObservableGauge("container_memory_max_usage_bytes", metric.WithDescription("Maximum recorded container memory usage in bytes."))
	if err != nil {
		return err
	}
	cMemLimit, err := meter.Float64ObservableGauge("container_spec_memory_limit_bytes", metric.WithDescription("Configured container memory limit in bytes (0 if unlimited)."))
	if err != nil {
		return err
	}
	cNetRxBytes, err := meter.Float64ObservableCounter("container_network_receive_bytes", metric.WithDescription("Cumulative bytes received by container network interface."))
	if err != nil {
		return err
	}
	cNetTxBytes, err := meter.Float64ObservableCounter("container_network_transmit_bytes", metric.WithDescription("Cumulative bytes transmitted by container network interface."))
	if err != nil {
		return err
	}
	cNetRxPkts, err := meter.Float64ObservableCounter("container_network_receive_packets", metric.WithDescription("Cumulative packets received by container network interface."))
	if err != nil {
		return err
	}
	cNetTxPkts, err := meter.Float64ObservableCounter("container_network_transmit_packets", metric.WithDescription("Cumulative packets transmitted by container network interface."))
	if err != nil {
		return err
	}
	cNetRxErrs, err := meter.Float64ObservableCounter("container_network_receive_errors", metric.WithDescription("Cumulative receive errors on container network interface."))
	if err != nil {
		return err
	}
	cNetTxErrs, err := meter.Float64ObservableCounter("container_network_transmit_errors", metric.WithDescription("Cumulative transmit errors on container network interface."))
	if err != nil {
		return err
	}
	cNetRxDrop, err := meter.Float64ObservableCounter("container_network_receive_packets_dropped", metric.WithDescription("Cumulative received packets dropped by container network interface."))
	if err != nil {
		return err
	}
	cNetTxDrop, err := meter.Float64ObservableCounter("container_network_transmit_packets_dropped", metric.WithDescription("Cumulative transmitted packets dropped by container network interface."))
	if err != nil {
		return err
	}
	cNetSockets, err := meter.Int64ObservableGauge("container_network_sockets", metric.WithDescription("Active sockets inside container network namespace grouped by state."))
	if err != nil {
		return err
	}
	cNetExternal, err := meter.Int64ObservableGauge("container_network_external_connections", metric.WithDescription("Number of container sockets connected to external public IPs."))
	if err != nil {
		return err
	}
	cNetRetrans, err := meter.Float64ObservableCounter("container_network_tcp_retransmits", metric.WithDescription("Cumulative TCP retransmitted segments in container network namespace."))
	if err != nil {
		return err
	}
	cFSReads, err := meter.Float64ObservableCounter("container_fs_reads_bytes", metric.WithDescription("Cumulative block I/O bytes read by container."))
	if err != nil {
		return err
	}
	cFSWrites, err := meter.Float64ObservableCounter("container_fs_writes_bytes", metric.WithDescription("Cumulative block I/O bytes written by container."))
	if err != nil {
		return err
	}
	cProcs, err := meter.Float64ObservableGauge("container_processes", metric.WithDescription("Number of processes/PIDs running inside the container."))
	if err != nil {
		return err
	}
	cRunning, err := meter.Float64ObservableGauge("container_running", metric.WithDescription("1 if container is running, 0 otherwise."))
	if err != nil {
		return err
	}
	cOOMKilled, err := meter.Float64ObservableGauge("container_oom_killed", metric.WithDescription("1 if container was terminated by OOM Killer, 0 otherwise."))
	if err != nil {
		return err
	}
	cLastSeen, err := meter.Float64ObservableGauge("container_last_seen", metric.WithDescription("Last time container was observed (Unix timestamp)."))
	if err != nil {
		return err
	}
	cRestarts, err := meter.Float64ObservableCounter("container_restarts", metric.WithDescription("Total restart count reported by Docker for the container."))
	if err != nil {
		return err
	}

	// AutoDoctor & exporter self metrics
	dtUp, err := meter.Float64ObservableGauge("dockeretior_up", metric.WithDescription("1 if Docker daemon scrape succeeded, 0 otherwise."))
	if err != nil {
		return err
	}
	dtScrapeDur, err := meter.Float64ObservableGauge("dockeretior_scrape_duration_seconds", metric.WithDescription("Duration of the latest Docker telemetry collection cycle."))
	if err != nil {
		return err
	}
	dtScore, err := meter.Float64ObservableGauge("dockeretior_autodoctor_health_score", metric.WithDescription("Global AutoDoctor server health score (0-100)."))
	if err != nil {
		return err
	}
	dtIssues, err := meter.Int64ObservableGauge("dockeretior_autodoctor_issues", metric.WithDescription("Count of AutoDoctor issues grouped by severity and category."))
	if err != nil {
		return err
	}
	dtContainersCount, err := meter.Int64ObservableGauge("dockeretior_docker_containers", metric.WithDescription("Total Docker containers grouped by state."))
	if err != nil {
		return err
	}
	dtStorageBytes, err := meter.Int64ObservableGauge("dockeretior_docker_storage_bytes", metric.WithDescription("Docker storage usage in bytes by resource type."))
	if err != nil {
		return err
	}
	dtReclaimBytes, err := meter.Int64ObservableGauge("dockeretior_docker_reclaimable_bytes", metric.WithDescription("Docker reclaimable storage in bytes by resource type."))
	if err != nil {
		return err
	}

	_, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		// 1. Collect fresh lightweight host snapshot
		host := e.hostFn()
		for _, cpu := range host.CPUs {
			modes := []struct {
				mode string
				val  float64
			}{
				{"user", cpu.User},
				{"nice", cpu.Nice},
				{"system", cpu.System},
				{"idle", cpu.Idle},
				{"iowait", cpu.IOWait},
				{"irq", cpu.IRQ},
				{"softirq", cpu.SoftIRQ},
				{"steal", cpu.Steal},
			}
			for _, m := range modes {
				o.ObserveFloat64(nodeCPU, m.val, metric.WithAttributes(
					attribute.String("cpu", cpu.CPU),
					attribute.String("mode", m.mode),
				))
			}
		}

		o.ObserveFloat64(nodeLoad1, host.Load.Load1)
		o.ObserveFloat64(nodeLoad5, host.Load.Load5)
		o.ObserveFloat64(nodeLoad15, host.Load.Load15)

		o.ObserveFloat64(nodeMemTotal, host.Memory.MemTotal)
		o.ObserveFloat64(nodeMemFree, host.Memory.MemFree)
		o.ObserveFloat64(nodeMemAvail, host.Memory.MemAvailable)
		o.ObserveFloat64(nodeMemBuffers, host.Memory.Buffers)
		o.ObserveFloat64(nodeMemCached, host.Memory.Cached)
		o.ObserveFloat64(nodeSwapTotal, host.Memory.SwapTotal)
		o.ObserveFloat64(nodeSwapFree, host.Memory.SwapFree)

		for _, fs := range host.Filesystems {
			attrs := metric.WithAttributes(
				attribute.String("device", fs.Device),
				attribute.String("mountpoint", fs.Mountpoint),
				attribute.String("fstype", fs.FSType),
			)
			o.ObserveFloat64(nodeFSSize, fs.SizeBytes, attrs)
			o.ObserveFloat64(nodeFSFree, fs.FreeBytes, attrs)
			o.ObserveFloat64(nodeFSAvail, fs.AvailBytes, attrs)
		}

		for _, d := range host.Disks {
			attrs := metric.WithAttributes(attribute.String("device", d.Device))
			o.ObserveFloat64(nodeDiskReadBytes, d.ReadBytes, attrs)
			o.ObserveFloat64(nodeDiskWrittenBytes, d.WrittenBytes, attrs)
			o.ObserveFloat64(nodeDiskReadsCompleted, d.ReadsCompleted, attrs)
			o.ObserveFloat64(nodeDiskWritesCompleted, d.WritesCompleted, attrs)
		}

		for _, n := range host.Networks {
			attrs := metric.WithAttributes(attribute.String("device", n.Device))
			o.ObserveFloat64(nodeNetRxBytes, n.RxBytes, attrs)
			o.ObserveFloat64(nodeNetTxBytes, n.TxBytes, attrs)
			o.ObserveFloat64(nodeNetRxPkts, n.RxPackets, attrs)
			o.ObserveFloat64(nodeNetTxPkts, n.TxPackets, attrs)
			o.ObserveFloat64(nodeNetRxErrs, n.RxErrors, attrs)
			o.ObserveFloat64(nodeNetTxErrs, n.TxErrors, attrs)
			o.ObserveFloat64(nodeNetRxDrop, n.RxDrop, attrs)
			o.ObserveFloat64(nodeNetTxDrop, n.TxDrop, attrs)
		}

		o.ObserveFloat64(nodeUptime, host.UptimeSec)
		o.ObserveFloat64(nodeFDAlloc, host.FileFD.Allocated)
		o.ObserveFloat64(nodeFDMax, host.FileFD.Maximum)
		o.ObserveFloat64(nodeUname, 1, metric.WithAttributes(
			attribute.String("sysname", host.Uname.Sysname),
			attribute.String("nodename", host.Uname.Nodename),
			attribute.String("release", host.Uname.Release),
			attribute.String("version", host.Uname.Version),
			attribute.String("machine", host.Uname.Machine),
		))

		// 2. Emit cached container + AutoDoctor snapshots (zero scrape blocking)
		e.mu.RLock()
		containers := make([]ContainerTelemetry, len(e.containers))
		copy(containers, e.containers)
		audit := e.audit
		dockerUp := e.dockerUp
		scrapeSec := e.lastScrapeSec
		e.mu.RUnlock()

		o.ObserveFloat64(dtUp, dockerUp)
		o.ObserveFloat64(dtScrapeDur, scrapeSec)

		stateCounts := make(map[string]int64)
		for _, ct := range containers {
			m := ct.Metrics
			stateCounts[strings.ToLower(m.State)]++

			shortID := m.ContainerID
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			baseAttrs := []attribute.KeyValue{
				attribute.String("id", shortID),
				attribute.String("name", m.Name),
				attribute.String("image", m.Image),
				attribute.String("state", m.State),
				attribute.String("compose_project", m.ComposeProject),
				attribute.String("compose_service", m.ComposeService),
			}
			optBase := metric.WithAttributes(baseAttrs...)

			runningVal := 0.0
			if m.IsRunning {
				runningVal = 1.0
			}
			oomVal := 0.0
			if ct.OOMKilled {
				oomVal = 1.0
			}

			o.ObserveFloat64(cCPUSeconds, m.CPUTotalSeconds, optBase)
			o.ObserveFloat64(cCPUPercent, m.CPUPercent, optBase)
			o.ObserveFloat64(cMemUsage, float64(m.MemRawUsage), optBase)
			o.ObserveFloat64(cMemWorkingSet, float64(m.MemUsage), optBase)
			o.ObserveFloat64(cMemCache, float64(m.MemCache), optBase)
			o.ObserveFloat64(cMemMax, float64(m.MemMaxUsage), optBase)
			o.ObserveFloat64(cMemLimit, float64(m.MemLimit), optBase)
			o.ObserveFloat64(cFSReads, float64(m.BlkRead), optBase)
			o.ObserveFloat64(cFSWrites, float64(m.BlkWrite), optBase)
			o.ObserveFloat64(cProcs, float64(m.PIDs), optBase)
			o.ObserveFloat64(cRunning, runningVal, optBase)
			o.ObserveFloat64(cOOMKilled, oomVal, optBase)
			o.ObserveFloat64(cLastSeen, ct.LastSeenUnix, optBase)
			o.ObserveFloat64(cRestarts, float64(ct.RestartCount), optBase)

			if len(m.NetworkInterfaces) > 0 {
				ifNames := make([]string, 0, len(m.NetworkInterfaces))
				for ifName := range m.NetworkInterfaces {
					ifNames = append(ifNames, ifName)
				}
				sort.Strings(ifNames)
				for _, ifName := range ifNames {
					ni := m.NetworkInterfaces[ifName]
					netAttrs := metric.WithAttributes(append(append([]attribute.KeyValue{}, baseAttrs...), attribute.String("interface", ifName))...)
					o.ObserveFloat64(cNetRxBytes, float64(ni.RxBytes), netAttrs)
					o.ObserveFloat64(cNetTxBytes, float64(ni.TxBytes), netAttrs)
					o.ObserveFloat64(cNetRxPkts, float64(ni.RxPackets), netAttrs)
					o.ObserveFloat64(cNetTxPkts, float64(ni.TxPackets), netAttrs)
					o.ObserveFloat64(cNetRxErrs, float64(ni.RxErrors), netAttrs)
					o.ObserveFloat64(cNetTxErrs, float64(ni.TxErrors), netAttrs)
					o.ObserveFloat64(cNetRxDrop, float64(ni.RxDropped), netAttrs)
					o.ObserveFloat64(cNetTxDrop, float64(ni.TxDropped), netAttrs)
				}
			} else if m.NetRxBytes > 0 || m.NetTxBytes > 0 || m.NetRxErrors > 0 || m.NetTxErrors > 0 || m.NetRxDropped > 0 || m.NetTxDropped > 0 {
				netAttrs := metric.WithAttributes(append(append([]attribute.KeyValue{}, baseAttrs...), attribute.String("interface", "total"))...)
				o.ObserveFloat64(cNetRxBytes, float64(m.NetRxBytes), netAttrs)
				o.ObserveFloat64(cNetTxBytes, float64(m.NetTxBytes), netAttrs)
				o.ObserveFloat64(cNetRxPkts, float64(m.NetRxPackets), netAttrs)
				o.ObserveFloat64(cNetTxPkts, float64(m.NetTxPackets), netAttrs)
				o.ObserveFloat64(cNetRxErrs, float64(m.NetRxErrors), netAttrs)
				o.ObserveFloat64(cNetTxErrs, float64(m.NetTxErrors), netAttrs)
				o.ObserveFloat64(cNetRxDrop, float64(m.NetRxDropped), netAttrs)
				o.ObserveFloat64(cNetTxDrop, float64(m.NetTxDropped), netAttrs)
			}

			if ct.NetSummary.OK {
				for st, cnt := range ct.NetSummary.StateCounts {
					stAttrs := metric.WithAttributes(append(append([]attribute.KeyValue{}, baseAttrs...), attribute.String("state", st))...)
					o.ObserveInt64(cNetSockets, int64(cnt), stAttrs)
				}
				o.ObserveInt64(cNetExternal, int64(ct.NetSummary.ExternalCount), optBase)
				o.ObserveFloat64(cNetRetrans, float64(ct.NetSummary.TCPRetransSegs), optBase)
			}
		}

		for st, cnt := range stateCounts {
			o.ObserveInt64(dtContainersCount, cnt, metric.WithAttributes(attribute.String("state", st)))
		}

		if audit != nil {
			o.ObserveFloat64(dtScore, float64(audit.HealthScore))
			type issKey struct {
				sev string
				cat string
			}
			counts := make(map[issKey]int64)
			for _, iss := range audit.Issues {
				counts[issKey{sev: string(iss.Severity), cat: string(iss.Category)}]++
			}
			for k, cnt := range counts {
				o.ObserveInt64(dtIssues, cnt, metric.WithAttributes(
					attribute.String("severity", k.sev),
					attribute.String("category", k.cat),
				))
			}

			o.ObserveInt64(dtStorageBytes, max(int64(0), audit.Storage.ImagesTotalBytes), metric.WithAttributes(attribute.String("type", "images")))
			o.ObserveInt64(dtStorageBytes, max(int64(0), audit.Storage.VolumesTotalBytes), metric.WithAttributes(attribute.String("type", "volumes")))
			o.ObserveInt64(dtStorageBytes, max(int64(0), audit.Storage.BuildCacheTotal), metric.WithAttributes(attribute.String("type", "build_cache")))
			o.ObserveInt64(dtStorageBytes, max(int64(0), audit.Storage.TotalDockerBytes), metric.WithAttributes(attribute.String("type", "total")))

			o.ObserveInt64(dtReclaimBytes, max(int64(0), audit.Storage.ImagesReclaimable), metric.WithAttributes(attribute.String("type", "images")))
			o.ObserveInt64(dtReclaimBytes, max(int64(0), audit.Storage.VolumesReclaimable), metric.WithAttributes(attribute.String("type", "volumes")))
			o.ObserveInt64(dtReclaimBytes, max(int64(0), audit.Storage.BuildCacheReclaimable), metric.WithAttributes(attribute.String("type", "build_cache")))
			o.ObserveInt64(dtReclaimBytes, max(int64(0), audit.Storage.TotalReclaimableBytes), metric.WithAttributes(attribute.String("type", "total")))
		}

		return nil
	},
		nodeCPU, nodeLoad1, nodeLoad5, nodeLoad15,
		nodeMemTotal, nodeMemFree, nodeMemAvail, nodeMemBuffers, nodeMemCached, nodeSwapTotal, nodeSwapFree,
		nodeFSSize, nodeFSFree, nodeFSAvail,
		nodeDiskReadBytes, nodeDiskWrittenBytes, nodeDiskReadsCompleted, nodeDiskWritesCompleted,
		nodeNetRxBytes, nodeNetTxBytes, nodeNetRxPkts, nodeNetTxPkts, nodeNetRxErrs, nodeNetTxErrs, nodeNetRxDrop, nodeNetTxDrop,
		nodeUptime, nodeFDAlloc, nodeFDMax, nodeUname,
		cCPUSeconds, cCPUPercent, cMemUsage, cMemWorkingSet, cMemCache, cMemMax, cMemLimit,
		cNetRxBytes, cNetTxBytes, cNetRxPkts, cNetTxPkts, cNetRxErrs, cNetTxErrs, cNetRxDrop, cNetTxDrop,
		cNetSockets, cNetExternal, cNetRetrans, cFSReads, cFSWrites,
		cProcs, cRunning, cOOMKilled, cLastSeen, cRestarts,
		dtUp, dtScrapeDur, dtScore, dtIssues, dtContainersCount, dtStorageBytes, dtReclaimBytes,
	)

	return err
}

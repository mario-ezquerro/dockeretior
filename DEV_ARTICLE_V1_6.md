---
title: "Ditch cAdvisor & node_exporter: OpenTelemetry, Container Network Analysis & Resident SSH TUI in Dockeretior v1.6"
published: true
description: "Replace cAdvisor and node_exporter with one static Go binary: headless OpenTelemetry/Prometheus metrics on :8080, pure-Go /proc container network analysis, transparent SSH overlay, and built-in Notepad."
tags: docker, opentelemetry, prometheus, builtwithantigravity
cover_image: https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/banner.png
---

When you set up Prometheus monitoring on a Docker host, the textbook recipe always asks you to deploy **two extra containers**:

1. **`prometheus/node_exporter`** on `:9100` for host CPU, RAM, disk, and network metrics.
2. **`google/cadvisor`** on `:8080` for per-container metrics — bundled with a privileged runtime, broad host filesystem mounts, and an entire web UI you probably never open once Prometheus scrapes `/metrics`.

With **[Dockeretior v1.6.1](https://github.com/mario-ezquerro/dockeretior/releases/tag/v1.6.1)**, you no longer need either of those containers.

One **static Go binary** (`CGO_ENABLED=0`, zero GLIBC dependency) now replaces both exporters behind a single headless OpenTelemetry/Prometheus endpoint on `:8080/metrics` — **and** ships a resident SSH terminal overlay with deep `/proc`-based container network analysis, AutoDoctor diagnostics, Docker Compose topology, and a built-in Notepad editor.

---

## Stop Running Two Privileged Containers Just to Monitor Your Containers

Here is what changes when you swap the classic two-container monitoring stack for Dockeretior:

| Capability | Classic Stack (`cAdvisor` + `node_exporter`) | Dockeretior `v1.6.1` |
| :--- | :--- | :--- |
| **Extra containers running** | 2 (`cadvisor` + `node_exporter`) | **0 containers** (native `systemd` / `launchd` daemon) |
| **Scrape targets in Prometheus** | 2 (`:8080` + `:9100`) | **1** (`:8080/metrics`, plus `/healthz`) |
| **Web UI overhead** | Full cAdvisor HTML/JS UI served on `:8080` | **Headless only** — `/` returns plain text |
| **Telemetry pipeline** | Separate legacy exporters | Official **OpenTelemetry Go SDK** (Prometheus + optional OTLP push) |
| **Linux binary portability** | Container image required | Static `CGO_ENABLED=0` binary (zero `GLIBC` version errors on Rocky/RHEL/Alma) |
| **Container network inspection** | Basic byte/packet counters only | Full sockets, peers, SNMP, DNS, routes, port verification & diagnostics (`F8` / `--net`) |
| **Interactive SSH operations** | None | Resident floating TUI overlay + AutoDoctor + Compose DAG + **Notepad** |

---

## Headless OpenTelemetry + Prometheus Daemon on `:8080`

Dockeretior's daemon is built on the official **OpenTelemetry Go SDK** with a Prometheus exporter and optional OTLP HTTP push (`--otlp-endpoint http://127.0.0.1:4318/v1/metrics`) if you run an OpenTelemetry Collector.

It intentionally serves **no HTML and no web dashboard**:
- `GET /metrics` — Prometheus exposition format
- `GET /healthz` — liveness probe (`ok`)
- `GET /` — plain-text endpoint index

### Three Unified Metric Families

1. **Host metrics (`node_*`, `node_exporter`-compatible on Linux):**
   - `node_cpu_seconds_total`, `node_load1`, `node_load5`, `node_load15`
   - `node_memory_MemTotal_bytes`, `node_memory_MemFree_bytes`, `node_memory_MemAvailable_bytes`, `node_memory_Buffers_bytes`, `node_memory_Cached_bytes`, `node_memory_SwapTotal_bytes`, `node_memory_SwapFree_bytes`
   - `node_filesystem_size_bytes`, `node_filesystem_free_bytes`, `node_filesystem_avail_bytes`
   - `node_disk_read_bytes_total`, `node_disk_written_bytes_total`, `node_disk_reads_completed_total`, `node_disk_writes_completed_total`
   - `node_network_receive_bytes_total`, `node_network_transmit_bytes_total`, `node_network_receive_packets_total`, `node_network_transmit_packets_total`, `node_network_receive_errs_total`, `node_network_transmit_errs_total`, `node_network_receive_drop_total`, `node_network_transmit_drop_total`
   - `node_uptime_seconds`, `node_filefd_allocated`, `node_filefd_maximum`, `node_uname_info`

2. **Container metrics (`container_*`, `cAdvisor`-compatible + 7 new v1.6 network metrics):**
   - Common labels: `id`, `name`, `image`, `state`, `compose_project`, `compose_service`
   - `container_cpu_usage_seconds_total`, `container_cpu_usage_percent`
   - `container_memory_usage_bytes`, `container_memory_working_set_bytes`, `container_memory_cache_bytes`, `container_memory_max_usage_bytes`, `container_spec_memory_limit_bytes`
   - `container_fs_reads_bytes_total`, `container_fs_writes_bytes_total`
   - `container_processes`, `container_running`, `container_oom_killed`, `container_restarts_total`, `container_last_seen`
   - `container_network_receive_bytes_total`, `container_network_transmit_bytes_total`, `container_network_receive_packets_total`, `container_network_transmit_packets_total`
   - **New in v1.6:**
     - `container_network_receive_errors_total` / `container_network_transmit_errors_total`
     - `container_network_receive_packets_dropped_total` / `container_network_transmit_packets_dropped_total`
     - `container_network_sockets` (by TCP/UDP state — Linux `/proc/<pid>/net`)
     - `container_network_external_connections` (active sockets to public external IPs — Linux `/proc/<pid>/net`)
     - `container_network_tcp_retransmits_total` (per-container namespace retransmits — Linux `/proc/<pid>/net`)

3. **AutoDoctor & Docker Storage (`dockeretior_*`):**
   - `dockeretior_up`, `dockeretior_scrape_duration_seconds`
   - `dockeretior_autodoctor_health_score` (`0–100`)
   - `dockeretior_autodoctor_issues` (by `severity`, `category`)
   - `dockeretior_docker_containers`, `dockeretior_docker_storage_bytes`, `dockeretior_docker_reclaimable_bytes`

### Minimal `prometheus.yml`

```yaml
global:
  scrape_interval: 15s
  evaluation_interval: 15s

scrape_configs:
  - job_name: dockeretior
    metrics_path: /metrics
    scrape_interval: 15s
    static_configs:
      - targets:
          - "127.0.0.1:8080"
          # - "10.0.0.11:8080"
          # - "10.0.0.12:8080"
```

### Handy PromQL Queries

```promql
# Host CPU utilization (%)
100 - (avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)

# Host RAM utilization (%)
(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100

# Top 5 containers by CPU rate
topk(5, sum by (name) (rate(container_cpu_usage_seconds_total[5m])) * 100)

# TCP retransmits per second inside container network namespaces
sum by (name) (rate(container_network_tcp_retransmits_total[5m]))

# AutoDoctor health score per Docker host
dockeretior_autodoctor_health_score
```

### Smart Port Handling & Daemon Control

Port `8080` is often already taken on real servers, so Dockeretior handles conflicts cleanly:
- **Interactive & automatic fallback:** detects when `:8080` is busy and offers/selects a free port (`--auto-port`).
- **Explicit CLI flags:** `--port-telemetry 9090` (alias `--port-telemetri 9090` or `--metrics-addr :9090`), plus `--auto-port=false` when you want strict binding.
- **Persistent switch:** `dockeretior --daemon-ctl set-port 9090` updates the config and restarts the daemon.
- **Live controls inside the TUI:** `s` Start/Stop, `r` Restart, `e` Enable/Disable, `p` Port, `i` Install unit — or standard `systemctl` commands on Linux.

### Linux vs macOS Support (No Surprises)

- **Linux (`x86_64` / `aarch64`):** Full host `node_*` metrics from `/proc`, full container `container_*` + `/proc/<pid>/net` network metrics, and AutoDoctor — with **0 extra containers**.
- **macOS (Apple Silicon M1–M4 & Intel):** Automatically discovers **Docker Desktop**, **OrbStack**, and **Colima** sockets for full container and AutoDoctor metrics. Because Darwin has no `/proc`, host metrics expose `node_uname_info` only, and the daemon runs cleanly via `brew services` (`launchd`) or a local background process.

---

## Deep Container Network Analysis (`F8` / `w` & `dockeretior --net`)

Metrics tell you *that* a container's network is spiking or dropping packets. When you need to know *what it is actually talking to right now*, press **`F8`** (or **`w`** from the container list) or run `dockeretior --net [container]`.

### Pure-Go `/proc/<pid>/net` Inspection (Zero `docker exec` on Linux)

On Linux, Dockeretior reads each container's network namespace directly from the host in **sub-millisecond time**:

- `/proc/<pid>/net/{tcp,tcp6,udp,udp6,route,arp,snmp,dev}`
- `/proc/<pid>/root/etc/resolv.conf`
- Bounded `PID/comm` socket inode attribution

Because it reads from the host namespace, it requires **zero `docker exec`**, leaves no traces inside the container, and works cleanly even on minimal **`distroless`** or **`scratch`** images that don't ship `ss`, `netstat`, or `ip`.

On macOS, remote `DOCKER_HOST` targets, or hardened `hidepid=2` hosts, it falls back automatically to a single batched `exec` call. Meanwhile, Dockeretior automatically resolves peer IPs to **Docker container names**, `gw:<network>`, and `docker-dns`.

### Tab `[1]` — Connections & Sockets

Inspect `LISTEN`, `INBOUND`, `OUTBOUND`, and `UDP` sockets with live filtering (`f`), optional reverse DNS lookup (`d`), responsive `SERV/PROC` attribution (e.g., `PostgreSQL 14822/node`, `HTTPS 14822/node`), and clean neutral labels without hardcoded guesses on generic app ports like `3000` or `5000`.

![Container Network Analysis - Tab 1 Connections & Sockets](https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/screenshots/net_02_tab1_conexiones.png)

### Tab `[2]` — Interfaces, Live RX/TX Sparklines, Aggregated Peers & SNMP

Monitor per-interface RX/TX rates with live sparklines, compact `PKTS (RX/TX)` counters (such as `618.4k/394.2k` without truncation), aggregated peer traffic summaries, and kernel SNMP counters including TCP retransmits.

![Container Network Analysis - Tab 2 Live Traffic, Peers & SNMP](https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/screenshots/net_03_tab2_trafico_peers.png)

### Tab `[3]` — Docker Networks, Port Verification & DNS

Verify attached Docker bridge/overlay networks, check whether each published port is truly listening inside the container (`ok`, `loopback_only`, or `not_listening`), and inspect active DNS resolvers, routing tables, and ARP neighbors.

![Container Network Analysis - Tab 3 Docker Networks, Port Verification & DNS](https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/screenshots/net_04_tab3_redes_dns.png)

### Tab `[4]` — Automated Network Diagnostics

Get plain-language diagnostics flagging TCP retransmissions, interface errors/drops, `CLOSE_WAIT` / `TIME_WAIT` buildup, sensitive database ports exposed on `0.0.0.0`, and unexpected external egress connections.

![Container Network Analysis - Tab 4 Automated Diagnostics](https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/screenshots/net_05_tab4_diagnostico.png)

### CLI Mode (`dockeretior --net`)

Need a quick snapshot for scripts or incident logs without opening the TUI? Run `dockeretior --net` for a fleet summary or `dockeretior --net <name|id>` for a full per-container report:

![CLI mode dockeretior --net](https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/screenshots/net_06_cli_net.png)

---

## Resident SSH Overlay, Full State Resume & Built-in Notepad

Dockeretior v1.6 is designed to live unobtrusively inside your interactive SSH sessions via `/etc/profile.d/zz-dockeretior.sh` (or `dockeretior --ssh-enable`). It automatically skips `scp`, `sftp`, `rsync`, and non-interactive remote commands.

Press **`Ctrl + \`**, **`F12`**, or **`Ctrl + Alt + Space`** at any moment and a centered menu in a classic **16-color DOS palette** (`#0000AA`, `#00AAAA`, `#FFFF55`, double-line borders, and an `F1`–`F10` function bar) floats directly **over your live shell output** using an embedded VT100/ANSI screen mirror (`internal/vtscreen`):

![Dockeretior floating menu overlay on live SSH session](https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/assets/screenshots/net_01_menu_overlay.png)

- **Instant hide with full state resume:** pressing `Ctrl + \`, `F12`, or `Esc` returns cleanly to your shell with nothing erased — and Dockeretior keeps your exact view, scroll position, cursor, and open buffers in memory until you summon it again.
- **Built-in Notepad (`F3` or `dockeretior --notepad [file]`):** edit `docker-compose.yml`, `/etc/sysconfig/dockeretior`, or your persistent scratchpad (`~/.dockeretior/notepad.txt`) with an integrated file browser (`F3`), case-insensitive search (`F5`/`Ctrl+N`), go-to-line (`F7`), line copy/paste/duplicate/delete, and 50-level undo (`F9`/`Ctrl+Z`). Toggle back to your shell mid-edit without closing the document and pick up on the exact same line when you come back.

---

## Install in Seconds

### Fedora / RHEL / Rocky / AlmaLinux (`dnf`)

Static `CGO_ENABLED=0` binaries (no `GLIBC` mismatches), `systemd` unit, dual CLI alias (`dockeretior` and `dockereitor`), and automatic SSH integration:

```bash
sudo dnf config-manager --add-repo https://mario-ezquerro.github.io/dockeretior/rpm/dockeretior.repo
sudo dnf install dockereitor
sudo systemctl enable --now dockeretior.service
```

Already installed? Upgrade to `v1.6.1`:

```bash
sudo dnf clean all && sudo dnf upgrade dockereitor
```

### macOS (Apple Silicon M1–M4 & Intel)

Via **Homebrew**:

```bash
brew tap mario-ezquerro/dockeretior https://github.com/mario-ezquerro/dockeretior.git
brew install dockeretior
brew services start dockeretior
```

Or via the macOS-only one-line installer (it detects Linux/other OSes and exits cleanly without touching `dnf`/`systemd`):

```bash
curl -fsSL https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/install.sh | sh
```

### Quick Smoke Check

```bash
# 1. Verify headless telemetry endpoints
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/metrics | grep -E '^(node_|container_|dockeretior_)' | head -n 20

# 2. Run a live container network summary
dockeretior --net

# 3. Run with a custom telemetry port if 8080 is taken
dockeretior --daemon --port-telemetry 9090
```

---

## Links & Feedback

- **GitHub Repository:** [github.com/mario-ezquerro/dockeretior](https://github.com/mario-ezquerro/dockeretior)
- **Release `v1.6.1`:** [github.com/mario-ezquerro/dockeretior/releases/tag/v1.6.1](https://github.com/mario-ezquerro/dockeretior/releases/tag/v1.6.1)
- **Full OpenTelemetry & Prometheus Guide:** [docs/PROMETHEUS.md](https://github.com/mario-ezquerro/dockeretior/blob/main/docs/PROMETHEUS.md)

Built with **#builtwithantigravity** and tested daily on Rocky Linux (`x86_64`) and macOS Apple Silicon (`M3`).

*How are you monitoring Docker hosts today — still running `cAdvisor` + `node_exporter` sidecars, or moving everything to OpenTelemetry? Let me know in the comments!*

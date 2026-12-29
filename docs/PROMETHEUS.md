# Guía de OpenTelemetry y Prometheus en Dockeretior

Dockeretior unifica en **un único binario Go** (y sin interfaz web pesada) el papel de:

- **[`prometheus/node_exporter`](https://github.com/prometheus/node_exporter)**: métricas del host donde corre Docker (CPU por núcleo y modo, RAM, swap, load average, filesystems, disco I/O, red, uptime, FDs y `uname`).
- **[`google/cadvisor`](https://github.com/google/cadvisor)**: métricas de cada contenedor en el **mismo puerto (`:8080`) y ruta (`/metrics`)** que cAdvisor, pero **sin web UI** y construidas con el SDK oficial de **OpenTelemetry**.
- **AutoDoctor**: puntuación global de salud del servidor, conteo de incidentes por severidad/categoría y almacenamiento Docker total/recuperable.

Todo se sirve en formato estándar de exposición Prometheus desde `/metrics` (con `/healthz` para *liveness probes* y una guía en texto plano en `/`). Opcionalmente puedes activar **push OTLP HTTP** hacia un OpenTelemetry Collector.

---

## 1. Instalación con `dnf` (`dockeretior` / `dockereitor`)

El paquete RPM se publica como `dockeretior` e incluye el alias `Provides: dockereitor` y el enlace simbólico `/usr/bin/dockereitor -> dockeretior`.

### Desde el repositorio DNF (GitHub Pages)

```bash
# 1. Añadir repositorio
sudo dnf config-manager --add-repo https://mario-ezquerro.github.io/dockeretior/rpm/dockeretior.repo

# 2. Instalar (ambos nombres funcionan)
sudo dnf install dockereitor
# o bien:
sudo dnf install dockeretior
```

> **Nota:** en sistemas con `dnf5` (Fedora 41+), usa:
> `sudo dnf config-manager addrepo --from-repofile=https://mario-ezquerro.github.io/dockeretior/rpm/dockeretior.repo`

### Desde un RPM descargado de GitHub Releases

```bash
sudo dnf install ./dockeretior-1.7.1-1.x86_64.rpm
```

### Compilar el RPM localmente

```bash
go install github.com/goreleaser/nfpm/v2/cmd/nfpm@latest
make rpm
sudo dnf install ./dist/dockeretior-1.7.1-1.x86_64.rpm
```

---

## 2. Control del daemon (TUI, `systemctl` o CLI)

### Desde el Menú Principal de la TUI

Al ejecutar `dockeretior` (o `dockereitor`) se abre el **Menú Principal** con el panel **DAEMON OPENTELEMETRY** en vivo:

- `s`: Start / Stop del daemon
- `r`: Restart
- `e`: Enable / Disable (arranque automático)
- `i`: Instalar unidad systemd (si no estaba instalada por RPM)
- `o` o opción `2`: Abrir la consola completa del daemon (estado, `journalctl` / logs y vista previa en vivo de `/metrics`)

### Con `systemctl` (tras instalar con `dnf`)

```bash
sudo systemctl enable --now dockeretior.service
sudo systemctl status dockeretior.service
sudo systemctl restart dockeretior.service
sudo systemctl disable --now dockeretior.service
journalctl -u dockeretior.service -f
```

La configuración por defecto del servicio está en `/etc/sysconfig/dockeretior`:

```ini
DOCKERETIOR_METRICS_ADDR=:8080
DOCKERETIOR_SCRAPE_INTERVAL=15s
DOCKERETIOR_AUDIT_INTERVAL=60s
# Opcional: push OTLP HTTP hacia OpenTelemetry Collector
# DOCKERETIOR_OTLP_ENDPOINT=http://127.0.0.1:4318/v1/metrics
```

### Con la CLI (`--daemon-ctl` / `--daemon`)

```bash
dockeretior --daemon-ctl status
dockeretior --daemon-ctl enable
dockeretior --daemon-ctl start
dockeretior --daemon-ctl logs
dockeretior --daemon-ctl stop
dockeretior --daemon-ctl disable

# Ejecución directa en primer plano (útil en pruebas o contenedores)
dockeretior --daemon --metrics-addr :8080
```

> Si ejecutas Dockeretior en un entorno sin systemd (p. ej. un contenedor o macOS), gestiona automáticamente un proceso en segundo plano con archivo PID en `~/.dockeretior/daemon.pid` y logs en `~/.dockeretior/daemon.log`.

---

## 2.1. Soporte en macOS (Apple Silicon M1–M4 e Intel)

### Instalador rápido en 1 línea (`install.sh`, exclusivo para macOS)

> **Aviso de seguridad:** `install.sh` comprueba `uname -s` al principio. Si se ejecuta en Linux u otro sistema distinto de macOS (`Darwin`), **muestra un aviso y se detiene sin modificar nada** para evitar conflictos con `dnf`, RPM o `systemd`.

```bash
curl -fsSL https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/install.sh | sh
```

Detecta automáticamente `arm64` (M1/M2/M3/M4) o `x86_64` (Intel), verifica el checksum `SHA256SUMS.txt`, instala `dockeretior` (y el enlace `dockereitor`) en `/opt/homebrew/bin` o `/usr/local/bin` y limpia la cuarentena de Gatekeeper.

### Homebrew (`brew install`)

```bash
brew tap mario-ezquerro/dockeretior https://github.com/mario-ezquerro/dockeretior.git
brew install dockeretior   # o: brew install dockereitor

# Opcional: ejecutar el daemon OpenTelemetry (:8080/metrics) como servicio launchd
brew services start dockeretior
brew services stop dockeretior
```

### Sockets Docker detectados automáticamente en macOS

| Motor / Entorno | Socket detectado automáticamente |
| :--- | :--- |
| **Docker Desktop** | `~/.docker/run/docker.sock` |
| **OrbStack** | `~/.orbstack/run/docker.sock` |
| **Colima** | `~/.colima/default/docker.sock` |
| **Otro (Lima, Podman, SSH remoto)** | Variable de entorno `DOCKER_HOST` |
| **Linux estándar / rootless** | `/var/run/docker.sock` y `/run/user/$UID/docker.sock` |

### Diferencias de métricas y daemon: Linux vs macOS

| Componente | Linux | macOS (Apple Silicon / Intel) |
| :--- | :--- | :--- |
| **Contenedores (`container_*`, cAdvisor)** | Completo | Completo (vía socket Docker Desktop / OrbStack / Colima) |
| **AutoDoctor y disco (`dockeretior_*`)** | Completo | Completo |
| **Host (`node_*`, tipo `node_exporter`)** | Completo (`/proc/stat`, `meminfo`, `loadavg`, `net/dev`, `diskstats`, `statfs`, `file-nr`, `uptime`, `uname`) | Solo `node_uname_info` (`host_other.go`), ya que macOS/Darwin no expone `/proc` |
| **Daemon en segundo plano** | `systemd` (`dockeretior.service` sistema o `--user`) con fallback PID | Proceso local (`~/.dockeretior/daemon.pid` + `daemon.log`) o `brew services` (`launchd`) |
| **Contenedores extra ejecutados** | **Ninguno (0 contenedores)** | **Ninguno (0 contenedores)** |

---

## 3. Verificación rápida de los endpoints

```bash
curl -fsS http://127.0.0.1:8080/healthz
# ok

curl -fsS http://127.0.0.1:8080/metrics | grep -E '^(node_|container_|dockeretior_)' | head -n 40
```

El servidor **no sirve HTML ni interfaz gráfica web**: la ruta `/` devuelve únicamente un índice en texto plano con los endpoints disponibles (`/metrics` y `/healthz`).

---

## 4. Configuración de Prometheus

Copia [`deploy/prometheus/prometheus.yml`](../deploy/prometheus/prometheus.yml) y [`deploy/prometheus/alerts.yml`](../deploy/prometheus/alerts.yml):

```yaml
global:
  scrape_interval: 15s
  evaluation_interval: 15s

rule_files:
  - alerts.yml

scrape_configs:
  - job_name: dockeretior
    metrics_path: /metrics
    scrape_interval: 15s
    static_configs:
      - targets:
          - "127.0.0.1:8080"
          # Añade más nodos Docker si monitorizas varios hosts:
          # - "10.0.0.11:8080"
          # - "10.0.0.12:8080"
```

### Abrir el puerto en `firewalld` (Fedora/RHEL)

Si Prometheus está en otro servidor, permite el acceso solo desde tu red o IP de Prometheus:

```bash
sudo firewall-cmd --permanent --add-port=8080/tcp
sudo firewall-cmd --reload
```

*(O restringido con `--add-rich-rule='rule family="ipv4" source address="IP_PROMETHEUS/32" port protocol="tcp" port="8080" accept'`.)*

---

## 5. Catálogo de métricas expuestas

### Host (compatibles con `node_exporter`)

| Métrica | Tipo | Etiquetas | Descripción |
| :--- | :--- | :--- | :--- |
| `node_cpu_seconds_total` | Counter | `cpu`, `mode` | Tiempo acumulado de CPU por núcleo y modo |
| `node_load1`, `node_load5`, `node_load15` | Gauge | — | Carga media del sistema |
| `node_memory_MemTotal_bytes` | Gauge | — | RAM total |
| `node_memory_MemFree_bytes` | Gauge | — | RAM libre |
| `node_memory_MemAvailable_bytes` | Gauge | — | RAM disponible |
| `node_memory_Buffers_bytes` | Gauge | — | Buffers del kernel |
| `node_memory_Cached_bytes` | Gauge | — | Caché de páginas |
| `node_memory_SwapTotal_bytes` / `SwapFree_bytes` | Gauge | — | Swap total y libre |
| `node_filesystem_size_bytes` / `free_bytes` / `avail_bytes` | Gauge | `device`, `mountpoint`, `fstype` | Capacidad y espacio libre por sistema de archivos |
| `node_disk_read_bytes_total` / `written_bytes_total` | Counter | `device` | Bytes leídos y escritos en disco |
| `node_disk_reads_completed_total` / `writes_completed_total` | Counter | `device` | Operaciones I/O completadas |
| `node_network_receive_bytes_total` / `transmit_bytes_total` | Counter | `device` | Bytes RX/TX por interfaz |
| `node_network_receive_packets_total` / `transmit_packets_total` | Counter | `device` | Paquetes RX/TX |
| `node_network_receive_errs_total` / `transmit_errs_total` | Counter | `device` | Errores de red RX/TX |
| `node_network_receive_drop_total` / `transmit_drop_total` | Counter | `device` | Paquetes descartados RX/TX |
| `node_uptime_seconds` | Gauge | — | Tiempo encendido del host |
| `node_filefd_allocated` / `node_filefd_maximum` | Gauge | — | File descriptors usados / máximo |
| `node_uname_info` | Gauge | `sysname`, `nodename`, `release`, `version`, `machine` | Identidad del kernel y host |

### Contenedores (compatibles con `cAdvisor`)

Etiquetas comunes: `id`, `name`, `image`, `state`, `compose_project`, `compose_service`.

| Métrica | Tipo | Descripción |
| :--- | :--- | :--- |
| `container_cpu_usage_seconds_total` | Counter | Tiempo acumulado de CPU del contenedor |
| `container_cpu_usage_percent` | Gauge | Porcentaje instantáneo de CPU |
| `container_memory_usage_bytes` | Gauge | Memoria bruta usada |
| `container_memory_working_set_bytes` | Gauge | Working set (sin caché inactiva de archivos) |
| `container_memory_cache_bytes` | Gauge | Caché inactiva |
| `container_memory_max_usage_bytes` | Gauge | Pico histórico de memoria |
| `container_spec_memory_limit_bytes` | Gauge | Límite cgroup configurado (`0` = sin límite) |
| `container_network_receive_bytes_total` / `transmit_bytes_total` | Counter | Tráfico RX/TX (etiqueta extra `interface`) |
| `container_network_receive_packets_total` / `transmit_packets_total` | Counter | Paquetes RX/TX (etiqueta extra `interface`) |
| `container_network_receive_errors_total` / `transmit_errors_total` | Counter | Errores RX/TX por interfaz (`interface`) |
| `container_network_receive_packets_dropped_total` / `transmit_packets_dropped_total` | Counter | Paquetes descartados RX/TX por interfaz (`interface`) |
| `container_network_sockets` | Gauge | Sockets activos del contenedor por estado TCP/UDP (`state`; solo Linux `/proc/<pid>/net`) |
| `container_network_external_connections` | Gauge | Sockets activos conectados a IPs públicas externas (solo Linux `/proc/<pid>/net`) |
| `container_network_tcp_retransmits_total` | Counter | Segmentos TCP retransmitidos dentro del namespace del contenedor (solo Linux `/proc/<pid>/net`) |
| `container_fs_reads_bytes_total` / `writes_bytes_total` | Counter | Block I/O lectura/escritura |
| `container_processes` | Gauge | PIDs activos dentro del contenedor |
| `container_running` | Gauge | `1` si está en ejecución, `0` si no |
| `container_oom_killed` | Gauge | `1` si terminó por OOM Killer |
| `container_restarts_total` | Counter | Reinicios acumulados del contenedor |
| `container_last_seen` | Gauge | Última marca de tiempo Unix observada |

### AutoDoctor y estado del daemon

| Métrica | Tipo | Etiquetas | Descripción |
| :--- | :--- | :--- | :--- |
| `dockeretior_up` | Gauge | — | `1` si la última lectura del daemon Docker fue correcta |
| `dockeretior_scrape_duration_seconds` | Gauge | — | Duración del último ciclo de recolección Docker |
| `dockeretior_autodoctor_health_score` | Gauge | — | Score de salud global (0–100) |
| `dockeretior_autodoctor_issues` | Gauge | `severity`, `category` | Problemas detectados por severidad y categoría |
| `dockeretior_docker_containers` | Gauge | `state` | Contenedores por estado |
| `dockeretior_docker_storage_bytes` | Gauge | `type` (`images`, `volumes`, `build_cache`, `total`) | Uso de almacenamiento Docker |
| `dockeretior_docker_reclaimable_bytes` | Gauge | `type` | Almacenamiento Docker recuperable |

---

## 6. Consultas PromQL útiles

```promql
# % de uso de CPU del host
100 - (avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)

# % de memoria RAM usada en el host
(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100

# Top 5 contenedores por CPU (tasa sobre contador acumulado)
topk(5, sum by (name) (rate(container_cpu_usage_seconds_total[5m])) * 100)

# Memoria working set por contenedor (MB)
container_memory_working_set_bytes{state="running"} / 1024 / 1024

# Tráfico de red entrante por contenedor (bytes/s)
sum by (name) (rate(container_network_receive_bytes_total[5m]))

# Score de salud AutoDoctor por servidor
dockeretior_autodoctor_health_score
```

---

## 7. Envío push OTLP (opcional)

Si usas un **OpenTelemetry Collector**, puedes enviar las mismas métricas por OTLP HTTP manteniendo `/metrics` activo:

```bash
dockeretior --daemon \
  --metrics-addr :8080 \
  --otlp-endpoint http://127.0.0.1:4318/v1/metrics
```

---

## 8. Seguridad: Basic Auth (estilo `node_exporter`) y TLS/mTLS en `/etc/dockeretior.conf`

Las métricas y diagnósticos se configuran mediante **`/etc/dockeretior.conf`** (permisos **`0600`**, propietario `root:root`), usando exactamente el mismo esquema YAML que `web.config.yml` de `prometheus/node_exporter`.

- **Si `basic_auth_users` contiene al menos un usuario:** `/metrics` y `/` exigen HTTP Basic Auth (verificado con hash `bcrypt`; nunca contraseñas en claro). `/healthz` sigue respondiendo `200 OK` para sondas locales con la cabecera `X-Dockeretior-Auth: basic`.
- **Si está vacío, comentado o el fichero no existe:** `/metrics` no pide contraseña (y AutoDoctor emite una advertencia si escucha fuera de `127.0.0.1`).
- **Si se define `tls_server_config`:** el servidor pasa a HTTPS/TLS (1.2/1.3) con recarga automática al actualizar certificados y soporte opcional de **mTLS** (`client_ca_file`).

### Orden de búsqueda

1. `--web-config <ruta>` (alias: `--auth-config`)
2. `DOCKERETIOR_WEB_CONFIG` (alias: `DOCKERETIOR_CONF`)
3. `/etc/dockeretior.conf`
4. `~/.dockeretior/dockeretior.conf`

### Activación rápida por consola

```bash
# Crea/actualiza /etc/dockeretior.conf (chmod 600) con hash bcrypt y reinicia si estaba activo
sudo dockeretior --daemon-ctl set-auth prometheus

# Generar únicamente un hash bcrypt (útil para copiar a Ansible Vault o editar a mano)
dockeretior --daemon-ctl hash-password

# Eliminar un usuario
sudo dockeretior --daemon-ctl remove-auth prometheus
```

### Ejemplo de `/etc/dockeretior.conf`

```yaml
basic_auth_users:
  prometheus: "$2a$10$REEMPLAZA_CON_HASH_BCRYPT"

# Opcional: HTTPS / TLS y mTLS
# tls_server_config:
#   cert_file: /etc/dockeretior/tls.crt
#   key_file: /etc/dockeretior/tls.key
#   min_version: TLS12
#   # client_ca_file: /etc/dockeretior/ca.crt
#   # client_auth_type: RequireAndVerifyClientCert
```

### Configuración correspondiente en `prometheus.yml`

```yaml
scrape_configs:
  - job_name: dockeretior
    metrics_path: /metrics
    basic_auth:
      username: prometheus
      password_file: /etc/prometheus/secrets/dockeretior.pass
    # Descomenta si activaste tls_server_config:
    # scheme: https
    # tls_config:
    #   ca_file: /etc/prometheus/certs/dockeretior-ca.crt
    static_configs:
      - targets:
          - "10.0.0.11:8080"
          - "10.0.0.12:8080"
```

### Despliegue masivo con Ansible

Tienes un ejemplo completo y documentado (playbook idempotente, plantillas Jinja2, `dockeretior.conf.example`, `ansible-vault`, `firewalld` y ejemplo de `prometheus.yml`) en [`ansible/README.md`](../ansible/README.md).


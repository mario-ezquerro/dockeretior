# ⚓ Dockeretior

<div align="center">

[![Go Report Card](https://goreportcard.com/badge/github.com/mario-ezquerro/dockeretior)](https://goreportcard.com/report/github.com/mario-ezquerro/dockeretior)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/mario-ezquerro/dockeretior)](go.mod)
[![Platform](https://img.shields.io/badge/Platform-Linux%20%7C%20macOS-informational.svg)](https://github.com/mario-ezquerro/dockeretior)

<br/>

<img src="assets/banner.png" alt="Dockeretior #BuiltWithAntigravity Banner" width="100%" />

<br/>

**Supervisor residente SSH con menú flotante superpuesto sobre tu shell, editor Notepad integrado, AutoDoctor, Docker Compose visual y daemon OpenTelemetry/Prometheus.**

[Características](#-características) • [Capturas](#-capturas) • [Instalación](#-instalación) • [Uso y Atajos](#-uso-y-atajos) • [Notepad](#-editor-notepad-integrado) • [Integración SSH](#-integración-automática-por-ssh) • [Licencia](#-licencia)

</div>

---

## 💡 ¿Qué es Dockeretior v1.7?

**Dockeretior** (alias `dockereitor`) actúa por defecto como un **supervisor residente de pseudo-terminal (PTY)** en tus sesiones interactivas y conexiones **SSH** (`/etc/profile.d/zz-dockeretior.sh`).

Permanece **invisible** mientras trabajas con normalidad en tu shell (`bash` o `zsh`). Cuando pulsas la combinación mágica:

- **`Ctrl + \`** (la más fiable en SSH/macOS/Linux)
- **`F12`**
- **`Ctrl + Alt / Option + Espacio`**

Al instante se **superpone un menú flotante centrado directamente sobre el contenido real de tu shell** (sin borrar el fondo ni ocultar tus comandos previos), con paleta clásica DOS de **16 colores** (azul `#0000AA`, cian `#00AAAA`/`#55FFFF`, amarillo `#FFFF55`, marcos dobles `╔═╗║╚═╝` y barra inferior de teclas de función `F1`–`F10`).

Cuando ocultas el menú con **`Ctrl + \` / `F12`** (o con `Esc`/`F10` en el menú principal o contenedores), regresas de forma limpia e intacta a tu shell **y Dockeretior conserva el estado completo en memoria**: al volver a pulsar la combinación mágica continuarás exactamente en la misma pantalla, cursor, scroll o edición del **Notepad** donde estabas.

---

## ✨ Características

- 🖥️ **Menú flotante transparente y estética clásica DOS de 16 colores:**
  - En modo residente, el espejo VT100/ANSI embebido (`internal/vtscreen`) mantiene visible tu salida de shell alrededor de la ventana emergente centrada.
  - Paleta de 16 colores (`#0000AA`, `#00AAAA`, `#55FFFF`, `#FFFF55`, `#FFFFFF`, `#AA0000`), manejada con **`F1`–`F8`** y **`Esc`/`F10`**.
  - Resumen en vivo del daemon OpenTelemetry y controles rápidos (`s` Start/Stop, `r` Restart, `e` Enable/Disable, `p` Puerto, `i` Install).
- 🌐 **Análisis profundo de red por contenedor (`F8` / `w` o `dockeretior --net [contenedor]`):**
  - Inspección directa del namespace `/proc/<pid>/net` en Linux (sin ejecutar nada dentro del contenedor; con fallback automático `exec` para macOS, Docker remoto o `hidepid=2`).
  - **4 pestañas**: `[1]` Conexiones y sockets (`LISTEN`, `INBOUND`, `OUTBOUND`, `UDP`, filtro `f` y resolución PTR opcional `d`), `[2]` Interfaces, tasas RX/TX en vivo, sparklines, **Peers agregados** y contadores kernel SNMP, `[3]` Redes Docker, verificación real de puertos publicados (`ok` / `loopback_only` / `not_listening`), DNS, rutas y ARP, `[4]` Diagnóstico automático en español (retransmisiones TCP, drops/errores, `CLOSE_WAIT`, `TIME_WAIT`, puertos sensibles expuestos y destinos externos).
  - Resolución automática de IPs vecinas a nombres de contenedores Docker, `gw:<red>` y `docker-dns`, más atribución `PID/proceso` por inodo.
- 📝 **Editor de texto integrado `Notepad` (`F3` o `dockeretior --notepad [archivo]`):**
  - Bloc de notas persistente por defecto en `~/.dockeretior/notepad.txt` o edición directa de cualquier archivo de configuración / YAML (`F4`/`e` desde la vista Compose).
  - Si pulsas `Ctrl+\` / `F12` mientras editas, vuelves a la shell **sin cerrar Notepad** y retomas exactamente donde dejaste el cursor al regresar.
  - Barra clásica de funciones `F1`–`F10`, explorador de archivos integrado (`F3`), búsqueda insensible a mayúsculas (`F5`/`Ctrl+N`), ir a línea (`F7`), borrar/copiar/pegar/duplicar línea, deshacer (`F9`/`Ctrl+Z`), UTF-8 y aviso de cambios sin guardar.
- 🔒 **Residente por defecto en sesiones SSH:**
  - El paquete RPM instala `/etc/profile.d/zz-dockeretior.sh` para activar automáticamente el modo residente solo en sesiones SSH interactivas (nunca afecta a `scp`, `sftp`, `rsync` ni comandos `ssh host cmd`).
  - Control por usuario con `dockeretior --ssh-enable` y `dockeretior --ssh-disable`.
- 📡 **Daemon OpenTelemetry & Prometheus Headless (`:8080/metrics`, sin web UI):**
  - Unifica métricas de host (compatibles con [`node_exporter`](https://github.com/prometheus/node_exporter)), métricas de contenedores (compatibles con [`cAdvisor`](https://github.com/google/cadvisor), incluyendo errores, drops, sockets por estado, conexiones externas y retransmisiones TCP) y diagnósticos de AutoDoctor usando **OpenTelemetry**.
  - Expone `/metrics` y `/healthz` en `:8080` (sin HTML ni interfaz web), detecta si el puerto está ocupado y permite cambiarlo desde CLI (`--port-telemetri` / `--port-telemetry`), `--auto-port` o la TUI (`p`).
  - Seguridad compatible con `node_exporter` en `/etc/dockeretior.conf` (`0600`): **Basic Auth (`bcrypt`)** si hay usuarios definidos (si no, no pide clave) y **TLS/mTLS opcional**.
  - Guía completa en [docs/PROMETHEUS.md](docs/PROMETHEUS.md) y ejemplo de despliegue masivo en [ansible/README.md](ansible/README.md).
- 🐙 **Docker Compose Visual & Topología de Redes:**
  - Árbol topológico ASCII, matriz de dependencias `depends_on`, `up -d` / `down` y edición directa en **Notepad** con `F4`/`e`.
- 🩺 **AutoDoctor + Histórico + Alertas:**
  - Health Score `0-100`, detección de OOMKilled (Exit 137), puertos de BD expuestos, errores/drops de red, contenedores `--privileged`, limpieza segura (`c`), tendencias locales (`~/.dockeretior/metrics_history.json`) y alertas Slack/Discord/Telegram.

---

## 📸 Capturas

Capturas reales renderizadas desde `dockeretior v1.6.1` (paleta clásica DOS de 16 colores y modo residente sobre SSH):

### Menú flotante superpuesto sobre sesión SSH (`Ctrl+\` / `F12`)
![Menú flotante de Dockeretior sobre sesión SSH](assets/screenshots/net_01_menu_overlay.png)

### Análisis de Red (`F8` / `w`) — Pestaña `[1]` Conexiones y Sockets
![Análisis de red - Pestaña 1 Conexiones y Sockets](assets/screenshots/net_02_tab1_conexiones.png)

### Análisis de Red — Pestaña `[2]` Interfaces, Tráfico en vivo, Peers y SNMP
![Análisis de red - Pestaña 2 Interfaces, Tráfico, Peers y SNMP](assets/screenshots/net_03_tab2_trafico_peers.png)

### Análisis de Red — Pestaña `[3]` Redes Docker, Verificación de Puertos y DNS
![Análisis de red - Pestaña 3 Redes Docker, Puertos y DNS](assets/screenshots/net_04_tab3_redes_dns.png)

### Análisis de Red — Pestaña `[4]` Diagnóstico Automático
![Análisis de red - Pestaña 4 Diagnóstico Automático](assets/screenshots/net_05_tab4_diagnostico.png)

### Modo CLI (`dockeretior --net` y `dockeretior --net <contenedor>`)
![Salida CLI dockeretior --net](assets/screenshots/net_06_cli_net.png)

---

## ⌨️ Atajos de Teclado

### Activación y Persistencia del Supervisor Residente

| Combinación | Notas |
| :--- | :--- |
| <kbd>Ctrl</kbd> + <kbd>\\</kbd> | Recomendada en Linux y macOS por SSH (oculta y reanuda en la misma pantalla) |
| <kbd>F12</kbd> | Alternativa directa (en macOS puede requerir `Fn+F12`) |
| <kbd>Ctrl</kbd> + <kbd>Alt</kbd> + <kbd>Espacio</kbd> | Alternativa clásica según terminal |
| <kbd>Ctrl</kbd> + <kbd>]</kbd> o <kbd>Ctrl</kbd> + <kbd>Espacio</kbd> | Triggers alternativos |
| <kbd>Esc</kbd> / <kbd>F10</kbd> | Ocultar menú/contenedores y **seguir residente** (conserva estado en memoria) |
| <kbd>F9</kbd> / <kbd>x</kbd> / <kbd>Ctrl</kbd> + <kbd>Q</kbd> | **Salir y quitar de residente** (devuelve a shell limpia sin cerrar SSH) |

### Menú Principal

| Tecla | Atajo Alt. | Acción |
| :--- | :--- | :--- |
| <kbd>F1</kbd> | <kbd>?</kbd> | Ayuda y atajos |
| <kbd>F2</kbd> | <kbd>1</kbd> | Panel de Contenedores & Métricas |
| <kbd>F3</kbd> | <kbd>2</kbd> / <kbd>n</kbd> | **Notepad** (editor de ficheros integrado) |
| <kbd>F4</kbd> | <kbd>3</kbd> / <kbd>o</kbd> | Daemon OpenTelemetry (`:8080/metrics`) |
| <kbd>F5</kbd> | <kbd>4</kbd> / <kbd>a</kbd> | AutoDoctor (diagnóstico inteligente) |
| <kbd>F6</kbd> | <kbd>5</kbd> / <kbd>c</kbd> | Docker Compose & Topología |
| <kbd>F7</kbd> | <kbd>6</kbd> / <kbd>d</kbd> | Información Docker Daemon & Host |
| <kbd>F8</kbd> | <kbd>7</kbd> / <kbd>w</kbd> | **Análisis de Red** (conexiones, tráfico, peers, puertos, DNS) |
| <kbd>F9</kbd> | <kbd>x</kbd> / <kbd>Ctrl+Q</kbd> | **Salir y Quitar Residente** (vuelve a shell limpia sin cortar SSH) |
| <kbd>F10</kbd> | <kbd>Esc</kbd> / <kbd>q</kbd> | **Ocultar (Seguir Residente)** (reanuda donde lo dejaste) |
| <kbd>s</kbd> / <kbd>r</kbd> / <kbd>e</kbd> / <kbd>p</kbd> / <kbd>i</kbd> | | Control rápido daemon OTel (Start/Stop, Restart, Enable, Puerto, Install) |

### Panel de Contenedores (`F2`)

| Tecla | Atajo Alt. | Acción |
| :--- | :--- | :--- |
| <kbd>F1</kbd> | <kbd>?</kbd> / <kbd>1</kbd> | Ayuda |
| <kbd>F2</kbd> | <kbd>f</kbd> / <kbd>2</kbd> | Filtro: *Solo activos* / *Todos* |
| <kbd>F3</kbd> | <kbd>l</kbd> / <kbd>3</kbd> | Logs en vivo (con scroll) |
| <kbd>F4</kbd> | <kbd>e</kbd> / <kbd>4</kbd> | Exec: shell interactiva (`bash`/`sh`) |
| <kbd>F5</kbd> | <kbd>r</kbd> / <kbd>5</kbd> | Restart contenedor |
| <kbd>F6</kbd> | <kbd>s</kbd> / <kbd>6</kbd> | Stop / Start contenedor |
| <kbd>F7</kbd> | <kbd>p</kbd> / <kbd>7</kbd> | Pausar / Reanudar |
| <kbd>F8</kbd> | <kbd>x</kbd> / <kbd>8</kbd> | Borrar contenedor (`y` confirmar, `f` forzar) |
| <kbd>F9</kbd> | <kbd>i</kbd> / <kbd>9</kbd> | Inspect JSON (con scroll) |
| <kbd>Esc</kbd> | <kbd>m</kbd> | **Volver al Menú Principal** |
| <kbd>F10</kbd> | <kbd>q</kbd> | Ocultar / Volver a la shell (reanuda aquí) |
| <kbd>w</kbd> / <kbd>n</kbd> / <kbd>a</kbd> / <kbd>c</kbd> / <kbd>o</kbd> / <kbd>d</kbd> | | Análisis de Red / Notepad / AutoDoctor / Compose / Daemon OTel / Info |

---

## 📝 Editor Notepad Integrado

Abre **Notepad** con `F3` desde el menú principal, `n` desde Contenedores, `F4`/`e` sobre cualquier archivo YAML en Compose, o directamente desde la terminal:

```bash
dockeretior --notepad
dockeretior --notepad /etc/sysconfig/dockeretior
```

| Tecla | Atajo Alt. | Acción |
| :--- | :--- | :--- |
| <kbd>F1</kbd> | | Ayuda del editor |
| <kbd>F2</kbd> | <kbd>Ctrl+S</kbd> | Guardar archivo |
| <kbd>F3</kbd> | <kbd>Ctrl+O</kbd> | Abrir archivo (explorador de archivos; <kbd>Tab</kbd> alterna ruta/lista) |
| <kbd>F4</kbd> | | Nuevo documento vacío |
| <kbd>F5</kbd> | <kbd>Ctrl+F</kbd> | Buscar texto (<kbd>Ctrl+N</kbd> repetir búsqueda) |
| <kbd>F6</kbd> | | Guardar como... |
| <kbd>F7</kbd> | <kbd>Ctrl+G</kbd> | Ir a número de línea |
| <kbd>F8</kbd> | <kbd>Ctrl+Y</kbd> | Borrar línea actual (y copiarla al portapapeles) |
| <kbd>F9</kbd> | <kbd>Ctrl+Z</kbd> | Deshacer último cambio (hasta 50 niveles) |
| <kbd>Ctrl+C</kbd> / <kbd>Ctrl+V</kbd> / <kbd>Ctrl+D</kbd> | | Copiar línea / Pegar / Duplicar línea |
| <kbd>Ctrl+\\</kbd> / <kbd>F12</kbd> | | Volver a la shell **sin cerrar Notepad** (continúas al regresar) |
| <kbd>F10</kbd> | <kbd>Esc</kbd> | Cerrar Notepad (pregunta si hay cambios sin guardar) |

> Dentro de Notepad, <kbd>Ctrl+C</kbd> copia la línea actual; usa <kbd>Ctrl+Q</kbd> si deseas cerrar por completo el supervisor.

---

## 🛠️ Requisitos

- **Sistema Operativo:** Linux (`x86_64` / `aarch64`, binarios estáticos sin dependencia de `GLIBC`) o macOS (Apple Silicon M1–M4 e Intel).
- **Go:** Versión `1.26` o superior (para compilar desde código fuente).
- **Docker Engine:** Socket accesible (`/var/run/docker.sock`, o Docker Desktop / OrbStack / Colima en macOS).

---

## 🚀 Instalación

### Opción 1: Fedora / RHEL / Rocky / AlmaLinux (`dnf install`)

El paquete RPM instala los binarios estáticos `dockeretior` y `dockereitor`, el servicio `systemd` (`dockeretior.service`) y el hook SSH automático (`/etc/profile.d/zz-dockeretior.sh`):

```bash
sudo dnf config-manager --add-repo https://mario-ezquerro.github.io/dockeretior/rpm/dockeretior.repo
sudo dnf install dockereitor   # o: sudo dnf install dockeretior
sudo systemctl enable --now dockeretior.service
```

Para actualizar desde una versión anterior:

```bash
sudo dnf clean all && sudo dnf upgrade dockereitor
```

### Opción 2: macOS (Apple Silicon M1/M2/M3/M4 e Intel)

**Instalador rápido en 1 línea (exclusivo para macOS):**
> Si se ejecuta en Linux u otro SO, `install.sh` avisa y **se detiene sin hacer cambios** para evitar conflictos con `dnf`/RPM/`systemd`.

```bash
curl -fsSL https://raw.githubusercontent.com/mario-ezquerro/dockeretior/main/install.sh | sh
```

**O con Homebrew:**
```bash
brew tap mario-ezquerro/dockeretior https://github.com/mario-ezquerro/dockeretior.git
brew install dockeretior   # o: brew install dockereitor
brew services start dockeretior
```

### Opción 3: Binario precompilado manual (macOS M3 / Linux Intel)

```bash
# macOS Apple Silicon (M1 / M2 / M3 / M4)
curl -LO https://github.com/mario-ezquerro/dockeretior/releases/download/v1.7.2/dockeretior-darwin-arm64.tar.gz
tar -xzf dockeretior-darwin-arm64.tar.gz
sudo install -m 755 dockeretior-darwin-arm64 /usr/local/bin/dockeretior
sudo ln -sf /usr/local/bin/dockeretior /usr/local/bin/dockereitor
# En macOS, si Gatekeeper bloquea la ejecución:
# sudo xattr -d com.apple.quarantine /usr/local/bin/dockeretior

# Linux Intel (x86_64 / amd64 - estático sin GLIBC)
curl -LO https://github.com/mario-ezquerro/dockeretior/releases/download/v1.7.2/dockeretior-linux-amd64.tar.gz
tar -xzf dockeretior-linux-amd64.tar.gz
sudo install -m 755 dockeretior-linux-amd64 /usr/local/bin/dockeretior
sudo ln -sf /usr/local/bin/dockeretior /usr/local/bin/dockereitor
```

### Opción 4: Compilar desde código fuente

```bash
git clone https://github.com/mario-ezquerro/dockeretior.git
cd dockeretior
make build
sudo make install
```

---

## 🌐 Integración Automática por SSH

1. **Instalación por RPM (`dnf install dockereitor`):**
   Se instala `/etc/profile.d/zz-dockeretior.sh`. En cuanto reconectes por SSH de forma interactiva, Dockeretior arranca **residente automáticamente** en segundo plano y responde a `Ctrl+\`, `F12` o `Ctrl+Alt+Espacio`.
   - No se ejecuta en `scp`, `sftp`, `rsync` ni comandos remotos no interactivos (`ssh host comando`).
   - Desactivar para tu usuario: `dockeretior --ssh-disable` (o `export DOCKERETIOR_DISABLE=1`).
   - Reactivar para tu usuario: `dockeretior --ssh-enable`.

2. **Instalación manual o macOS:**
   Ejecuta:
   ```bash
   dockeretior --ssh-enable
   ```
   Añade un bloque gestionado automáticamente a `~/.zprofile`, `~/.bash_profile` o `~/.bashrc`.

3. **Abrir la interfaz directamente (sin lanzar otro supervisor):**
   ```bash
   dockeretior --tui          # Menú principal directo
   dockeretior --containers   # Panel de contenedores directo
   dockeretior --notepad      # Editor Notepad directo (o con ruta de archivo)
   ```

---

## 💻 Comandos CLI Útiles

```bash
dockeretior --help                                     # Ayuda completa en español
dockeretior --net                                      # Resumen de red de contenedores activos
dockeretior --net nginx                                # Análisis profundo de red (sockets, peers, DNS, rutas)
dockeretior --doctor                                   # Auditoría AutoDoctor en consola
dockeretior --compose                                  # Topología ASCII del compose local
dockeretior --test-alert                               # Probar Webhook / Telegram
dockeretior --debug-keys                               # Ver los bytes exactos enviados por tu teclado
dockeretior --daemon-ctl status                        # Estado del daemon OpenTelemetry (:8080/metrics)
dockeretior --daemon-ctl set-port 9090                 # Cambia puerto persistente y reinicia daemon
sudo dockeretior --daemon-ctl set-auth prometheus      # Configura Basic Auth (bcrypt) en /etc/dockeretior.conf
dockeretior --daemon-ctl hash-password                 # Genera hash bcrypt (útil para Ansible Vault)
sudo dockeretior --daemon-ctl remove-auth prometheus   # Elimina un usuario de /etc/dockeretior.conf
dockeretior --daemon --port-telemetri 9090             # Alias: --port-telemetry 9090 o --metrics-addr :9090
dockeretior --daemon --web-config /etc/dockeretior.conf --port-telemetry 8080 --auto-port=false
```

> Si el puerto por defecto (`:8080`, cAdvisor) ya está ocupado por otro servicio, Dockeretior detecta el conflicto automáticamente (vía cabecera `X-Dockeretior-Version`), pregunta qué puerto libre usar en terminales interactivos o cambia de forma automática en modo `--daemon`/systemd (`--auto-port=true`). En la TUI puedes cambiar el puerto en cualquier momento pulsando **`p`**.

---

## 📄 Licencia

Este proyecto está bajo la Licencia **MIT**. Consulta el archivo [LICENSE](LICENSE) para más detalles.

Copyright (c) 2026 **Mario Ezquerro Saenz**

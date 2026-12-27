# ⚓ Dockeretior

<div align="center">

[![Go Report Card](https://goreportcard.com/badge/github.com/mario-ezquerro/dockeretior)](https://goreportcard.com/report/github.com/mario-ezquerro/dockeretior)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/mario-ezquerro/dockeretior)](go.mod)
[![Platform](https://img.shields.io/badge/Platform-Linux%20%7C%20macOS-informational.svg)](https://github.com/mario-ezquerro/dockeretior)

<br/>

<img src="assets/banner.png" alt="Dockeretior #BuiltWithAntigravity Banner" width="100%" />

<br/>

**Supervisor interactivo y residente de pseudo-terminal (PTY) para Docker y Docker Compose con diagnóstico inteligente AutoDoctor.**

[Características](#-características) • [Instalación](#-instalación) • [Uso y Atajos](#-uso-y-atajos) • [Integración SSH](#-integración-permanente-por-ssh) • [Licencia](#-licencia)

</div>

---

## 💡 ¿Qué es Dockeretior?

**Dockeretior** actúa como un proxy transparente de pseudo-terminal (PTY) entre tu conexión de terminal (o sesión remota por **SSH**) y tu shell habitual (`bash` o `zsh`).

Permanece **completamente latente e invisible** en segundo plano mientras trabajas normalmente en la línea de comandos. Cuando necesitas inspeccionar contenedores, depurar un servicio caído o revisar tus proyectos Compose, basta con pulsar:

$$\boxed{\text{Ctrl}} + \boxed{\text{Alt / Option}} + \boxed{\text{Espacio}}$$

Al instante, la shell actual se **congela en segundo plano** sin interrumpir ningún proceso, se conmuta al búfer alternativo del terminal (`\x1b[?1049h`), y se despliega una interfaz gráfica en terminal (TUI) de alto rendimiento construida con [Bubble Tea](https://github.com/charmbracelet/bubbletea), [Lip Gloss](https://github.com/charmbracelet/lipgloss) y el SDK oficial de Docker.

Al terminar o volver a pulsar la combinación, la pantalla vuelve de forma **100% limpia e intacta** al comando o cursor donde estabas.

---

- 📡 **Daemon OpenTelemetry & Prometheus Headless (`:8080/metrics`, sin web UI):**
  - Unifica métricas de host (compatibles con [`node_exporter`](https://github.com/prometheus/node_exporter)), métricas de contenedores (compatibles con [`cAdvisor`](https://github.com/google/cadvisor)) y diagnósticos de AutoDoctor usando **OpenTelemetry**.
  - Expone `/metrics` y `/healthz` en el mismo puerto `8080` de cAdvisor (sin HTML ni interfaz web), y admite envío push opcional por **OTLP HTTP** (`--otlp-endpoint`).
  - Guía completa de integración, alertas y PromQL en [docs/PROMETHEUS.md](docs/PROMETHEUS.md).
- 🎛️ **Menú Principal TUI con Control de Daemons (`systemctl`):**
  - Al abrir `dockeretior` (o `dockereitor`) entras en un menú inicial con el estado en vivo del daemon OpenTelemetry y acciones rápidas: `start`, `stop`, `restart`, `enable`, `disable`, `install` unidad systemd, logs (`journalctl`) y vista previa de `/metrics`.
  - Funciona tanto con `systemd` (sistema o `--user`) como con proceso en segundo plano (`~/.dockeretior/daemon.pid`).
- 🐙 **Docker Compose Visual & Topología de Redes:**
  - **Árbol Topológico en Terminal:** Representación jerárquica con conectores ASCII de niveles de infraestructura: *Ingress/Frontend* ──▶ *Lógica/APIs* ──▶ *Bases de Datos/Caché*.
  - **Matriz de Enlaces:** Visualiza qué servicio depende de cuál (`depends_on`), puertos mapeados, volúmenes montados y redes internas.
  - **Modo CLI (`--compose`):** Genera e imprime el diagrama topológico del stack Compose local en consola.
- 📈 **Histórico Local & Detección de Deriva:**
  - Base de datos ligera embebida (`~/.dockeretior/metrics_history.json`) para registrar evolución de métricas.
  - Detecta fugas y anomalías: *"PostgreSQL aumentó un 35% de RAM respecto al histórico"* o picos repentinos de reinicios.
- 🚨 **Sistema de Alertas Integrado (Slack / Discord / Telegram):**
  - Notificaciones inmediatas ante incidentes críticos (Exit 137 OOM, loops de reinicios, discos >90%).
  - Configurable en `~/.dockeretior/alerts.json` y verificable con `--test-alert`.
- 🩺 **AutoDoctor (Diagnóstico Inteligente del Servidor):**
  - **Health Score (0 - 100):** Indicador de salud global (`🟢 Excelente`, `🟡 Precaución`, `🔴 Crítico`) en la cabecera del panel.
  - **Diagnóstico de Causa Raíz:** En lugar de solo mostrar errores, AutoDoctor cruza exit codes, inspección de contenedores, cgroups de memoria (Exit 137 OOM Killer), scripts faltantes (Exit 126/127), bucles continuos de reinicio y healthchecks fallidos.
  - **Auditoría de Almacenamiento:** Detecta espacio ocupado en imágenes dangling/sin uso, volúmenes huérfanos y caché de construcción, permitiendo limpiar de forma segura imágenes dangling y caché con 1 tecla (<kbd>c</kbd>) sin borrar volúmenes.
  - **Auditoría de Seguridad Rápida:** Detecta contenedores en modo privilegiado (`--privileged`), sockets montados (`/var/run/docker.sock`) y puertos de bases de datos sensibles (Postgres, MySQL, Redis, MongoDB) expuestos públicamente en `0.0.0.0`.
  - **Top 3 Acciones Prioritarias:** Responde a la pregunta clave: *"¿Cuáles son los problemas que debo atender primero y exactamente cómo solucionarlos?"*.
  - **Modo CLI Rápido (`--doctor`):** Ejecutable directamente en scripts o terminal remota sin abrir la interfaz interactiva.
- 🖥️ **Panel Interactivo por Defecto:** Desde el menú principal (o directo con `dockeretior --containers`) se despliega el dashboard split-view con todos los contenedores en ejecución.
- 📐 **Diseño en Pantalla Dividida (*Split View*):**
  - **Margen Izquierdo:** Tabla interactiva de contenedores con indicadores de estado en color, nombres, imágenes, puertos e IDs.
  - **Margen Derecho (Ventanas ASCII):** Paneles delimitados por caracteres ASCII / rayitas que muestran en tiempo real las métricas del contenedor seleccionado:
    1. **Carga de CPU:** Porcentaje de uso, núcleos activos, barra de carga `[████░░░░]` y gráfico histórico de tendencia (*sparkline*).
    2. **Carga de Memoria:** Memoria usada vs límite del host, porcentaje, barra gráfica, caché inactiva y pico máximo.
    3. **Carga de Red (I/O):** Tráfico RX (entrante) y TX (saliente) con conteo de paquetes y flujo visual.
    4. **Resto de Usos y Estado:** Disco Block I/O (lectura/escritura), PIDs de procesos en kernel, IP y red Docker, estado y tiempo activo (*uptime*).
- ⌨️ **Banda de Menú Inferior (Teclas de Función F1 - F10):**
  - **F1 Ayuda:** Ventana emergente con todos los atajos y funciones.
  - **F2 Listar / Filtrar:** Alterna entre mostrar solo contenedores activos (*running*) o todos (activos, detenidos y pausados).
  - **F3 Logs:** Visor de registros en vivo con refresco en caliente.
  - **F4 Exec:** Abre una shell interactiva dentro del contenedor (`/bin/bash` o `/bin/sh`) y vuelve limpiamente al salir (`exit`).
  - **F5 Restart:** Reinicia el contenedor seleccionado.
  - **F6 Stop / Start:** Detiene o inicia el contenedor según su estado actual.
  - **F7 Pausar / Reanudar:** Pausa o reanuda los procesos del contenedor.
  - **F8 Borrar:** Cuadro de diálogo de confirmación para eliminar el contenedor, con soporte de borrado forzado (`f`).
  - **F9 Inspect:** Inspección detallada en JSON formateado.
  - **F10 Salir:** Cierra Dockeretior limpiamente y restaura tu terminal (en modo `--supervisor` vuelve a la shell; usa `Ctrl+Q` para cerrar también el supervisor).
- ⚡ **Modo Supervisor PTY (*Hot-Toggle* opcional):** Disponible con la bandera `--supervisor` o `-s` para ejecutarse en segundo plano en sesiones SSH permanentes.

---

## ⌨️ Tabla de Atajos de Teclado

| Tecla de Función | Atajo Alternativo | Acción |
| :--- | :--- | :--- |
| <kbd>F1</kbd> | <kbd>?</kbd> o <kbd>1</kbd> | **Ayuda:** Ver ventana emergente con la guía de teclas |
| <kbd>F2</kbd> | <kbd>f</kbd> o <kbd>2</kbd> | **Listar / Filtrar:** Alternar entre *Solo activos* y *Todos los contenedores* |
| <kbd>F3</kbd> | <kbd>l</kbd> o <kbd>3</kbd> | **Logs:** Abrir visor de registros en vivo (con scroll) |
| <kbd>F4</kbd> | <kbd>e</kbd> o <kbd>4</kbd> | **Exec:** Entrar al contenedor con terminal interactiva (`bash`/`sh`) |
| <kbd>F5</kbd> | <kbd>r</kbd> o <kbd>5</kbd> | **Restart:** Reiniciar contenedor seleccionado |
| <kbd>F6</kbd> | <kbd>s</kbd> o <kbd>6</kbd> | **Stop / Start:** Detener contenedor activo o iniciar contenedor detenido |
| <kbd>F7</kbd> | <kbd>p</kbd> o <kbd>7</kbd> | **Pausar / Reanudar:** Pausar o reanudar procesos del contenedor |
| <kbd>F8</kbd> | <kbd>x</kbd> o <kbd>8</kbd> | **Borrar:** Eliminar contenedor (con confirmación `y` o forzar con `f`) |
| <kbd>F9</kbd> | <kbd>i</kbd> o <kbd>9</kbd> | **Inspect:** Inspeccionar configuración completa en JSON (con scroll) |
| <kbd>F10</kbd> | <kbd>q</kbd>, <kbd>0</kbd> o <kbd>Esc</kbd> | **Salir / Ocultar:** Cerrar TUI (en `--supervisor` regresa a la shell) |
| <kbd>Ctrl+Q</kbd> | <kbd>Ctrl+C</kbd> | **Salir completo:** Finalizar también el supervisor PTY |
| <kbd>a</kbd> / <kbd>A</kbd> | | **AutoDoctor:** Diagnóstico de salud, causas raíz y recomendaciones |
| <kbd>c</kbd> | | **Compose / Limpiar:** Compose en panel principal o limpieza segura en AutoDoctor |
| <kbd>d</kbd> | | **Daemon Info:** Ver información del motor Docker |
| <kbd>o</kbd> | | **Daemon OTel:** Consola del daemon OpenTelemetry/Prometheus (`:8080/metrics`) |
| <kbd>m</kbd> | | **Menú Principal:** Volver al menú inicial y control rápido `systemctl` |
| <kbd>t</kbd> / <kbd>Tab</kbd> | | **Topología:** Alternar mapa topológico visual y explorador en vista Compose |
| <kbd>↑</kbd> / <kbd>↓</kbd> | <kbd>k</kbd> / <kbd>j</kbd> | **Navegación:** Desplazar cursor o hacer scroll |

---

## 🛠️ Requisitos

- **Sistema Operativo:** Linux o macOS.
- **Go:** Versión `1.26` o superior (para compilar desde código fuente; coincide con `go.mod`).
- **Docker Engine:** Socket de Docker accesible (`/var/run/docker.sock`).
- Permisos adecuados en el socket (`sudo usermod -aG docker $USER`).

---

## 🚀 Instalación

### Opción 1: Fedora / RHEL / Rocky / AlmaLinux (`dnf install`)

El paquete RPM incluye el alias `Provides: dockereitor` y el comando `/usr/bin/dockereitor`, además de la unidad `systemd` (`dockeretior.service`):

```bash
sudo dnf config-manager --add-repo https://mario-ezquerro.github.io/dockeretior/rpm/dockeretior.repo
sudo dnf install dockereitor   # o: sudo dnf install dockeretior
sudo systemctl enable --now dockeretior.service
```

Ver configuración de Prometheus, alertas y OTLP en [docs/PROMETHEUS.md](docs/PROMETHEUS.md).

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
# Opcional: daemon OpenTelemetry (:8080/metrics) vía launchd
brew services start dockeretior
```

Detecta automáticamente **Docker Desktop**, **OrbStack**, **Colima** y `DOCKER_HOST`. Consulta [docs/PROMETHEUS.md](docs/PROMETHEUS.md) para ver las diferencias de métricas de host entre Linux y macOS.

### Opción 3: Binario precompilado manual (macOS M3 / Linux Intel)

```bash
# macOS Apple Silicon (M1 / M2 / M3 / M4)
curl -LO https://github.com/mario-ezquerro/dockeretior/releases/download/v1.4.0/dockeretior-darwin-arm64.tar.gz
tar -xzf dockeretior-darwin-arm64.tar.gz
sudo install -m 755 dockeretior-darwin-arm64 /usr/local/bin/dockeretior
sudo ln -sf /usr/local/bin/dockeretior /usr/local/bin/dockereitor
# En macOS, si Gatekeeper bloquea la ejecución:
# sudo xattr -d com.apple.quarantine /usr/local/bin/dockeretior

# Linux Intel (x86_64 / amd64)
curl -LO https://github.com/mario-ezquerro/dockeretior/releases/download/v1.4.0/dockeretior-linux-amd64.tar.gz
tar -xzf dockeretior-linux-amd64.tar.gz
sudo install -m 755 dockeretior-linux-amd64 /usr/local/bin/dockeretior
sudo ln -sf /usr/local/bin/dockeretior /usr/local/bin/dockereitor
```

### Opción 4: Compilar desde código fuente

```bash
# 1. Clonar el repositorio
git clone https://github.com/mario-ezquerro/dockeretior.git
cd dockeretior

# 2. Compilar binario
make build

# 3. Instalar en el sistema (/usr/local/bin)
sudo make install
```

### Opción 5: Vía `go install`

```bash
go install github.com/mario-ezquerro/dockeretior/cmd/dockeretior@latest
```

---

## 💻 Modo de Uso

### 1. Menú Principal y Panel de Control (Por defecto)
Simplemente escribe en tu terminal o sesión SSH:

```bash
dockeretior      # o: dockereitor
# O directo al panel de contenedores:
dockeretior --containers
```

Desde el **Menú Principal** puedes controlar el **Daemon OpenTelemetry/Prometheus** (`start`/`stop`/`restart`/`enable`/`disable`/`install`), abrir el dashboard de contenedores, **AutoDoctor**, **Docker Compose** o ver la info del Docker Engine.

### 2. Comandos CLI Directos (Sin entrar a la TUI)
Dockeretior también funciona como una utilidad rápida de diagnóstico y automatización para scripts, cron o terminal:

```bash
# Diagnóstico de salud y recomendaciones del servidor
dockeretior --doctor

# Visualizar mapa topológico de dependencias del compose.yml actual
dockeretior --compose

# Probar envío de alertas a Webhook (Slack/Discord) o Telegram
dockeretior --test-alert

# Controlar el daemon OpenTelemetry/Prometheus (:8080/metrics)
dockeretior --daemon-ctl status
dockeretior --daemon-ctl enable
dockeretior --daemon-ctl start
dockeretior --daemon-ctl logs

# Ejecutar el servidor OpenTelemetry/Prometheus en primer plano
dockeretior --daemon --metrics-addr :8080
```

### 3. Modo Supervisor Latente en Segundo Plano (*Hot-Toggle*)
Si deseas que Dockeretior permanezca invisible en segundo plano dentro de tu shell y se active únicamente al pulsar la combinación de teclas (`Ctrl+\` o `Ctrl+Alt+Espacio`):

```bash
dockeretior --supervisor
```

---

## 🌐 Integración Permanente por SSH

Para que **Dockeretior** esté disponible como supervisor transparente en cada una de tus sesiones remotas SSH:

Añade las siguientes líneas al final de tu archivo `~/.zprofile`, `~/.bash_profile` o `~/.bashrc`:

```bash
if [ -z "$DOCKERETIOR_ACTIVE" ] && [ -t 1 ]; then
    export DOCKERETIOR_ACTIVE=1
    exec /usr/local/bin/dockeretior --supervisor
fi
```

Al conectar por SSH a tu servidor, tu shell funcionará con total normalidad y podrás abrir Dockeretior al instante con `Ctrl + \` o `Ctrl + Alt + Espacio`. También podrás ejecutar `dockeretior` en cualquier momento para abrir el panel directamente.

---

## 🤝 Contribuciones

Las contribuciones, issues y pull requests son bienvenidas. Si tienes ideas para nuevos atajos, métricas o integraciones, ¡abre un issue en GitHub!

1. Haz un Fork del proyecto.
2. Crea tu rama de características (`git checkout -b feat/nueva-funcionalidad`).
3. Confirma tus cambios (`git commit -m 'feat: añadir soporte para métricas avanzadas'`).
4. Haz push a la rama (`git push origin feat/nueva-funcionalidad`).
5. Abre un Pull Request.

---

## 📄 Licencia

Este proyecto está bajo la Licencia **MIT**. Consulta el archivo [LICENSE](LICENSE) para más detalles.

Copyright (c) 2026 **Mario Ezquerro Saenz**

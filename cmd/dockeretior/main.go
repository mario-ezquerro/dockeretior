package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/creack/pty"
	"github.com/docker/docker/api/types"
	"github.com/mario-ezquerro/dockeretior/internal/alerts"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/compose"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/netmon"
	"github.com/mario-ezquerro/dockeretior/internal/telemetry"
	"github.com/mario-ezquerro/dockeretior/internal/tui"
	"github.com/mario-ezquerro/dockeretior/internal/vtscreen"
	"golang.org/x/term"
)

const appVersion = "1.7.2"

const (
	sshBlockStart = "# >>> dockeretior ssh >>>"
	sshBlockEnd   = "# <<< dockeretior ssh <<<"
)

// Supported hotkey trigger sequences
var (
	seqCtrlAltSpace1 = []byte{0x1b, 0x00}
	seqCtrlAltSpace2 = []byte{0x1b, 0x20}
	seqCtrlAltSpace3 = []byte{0x1b, 0xc2, 0xa0}
	seqCtrlSpace     = []byte{0x00}
	seqCtrlBackslash = []byte{0x1c}
	seqCtrlBracket   = []byte{0x1d}
	seqF12Standard   = []byte{0x1b, '[', '2', '4', '~'}
)

func isTriggerSequence(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	if bytes.Equal(b, seqCtrlBackslash) || bytes.Equal(b, seqCtrlSpace) || bytes.Equal(b, seqCtrlBracket) {
		return true
	}
	if len(b) >= 2 && (bytes.Equal(b[:2], seqCtrlAltSpace1) || bytes.Equal(b[:2], seqCtrlAltSpace2)) {
		return true
	}
	if len(b) >= 3 && bytes.Equal(b[:3], seqCtrlAltSpace3) {
		return true
	}
	return bytes.Equal(b, seqF12Standard)
}

// resolveRunMode determines whether dockeretior starts as resident supervisor, direct TUI, or Notepad.
func resolveRunMode(supervisorFlag, tuiFlag, containersFlag, notepadFlag, alreadyActive, isTTY bool) string {
	if notepadFlag {
		return "notepad"
	}
	if tuiFlag || containersFlag {
		return "tui"
	}
	if supervisorFlag {
		return "supervisor"
	}
	if !alreadyActive && isTTY {
		return "supervisor"
	}
	return "tui"
}

// resolveTelemetryAddr applies flag & env precedence and normalizes bare ports or host:port addresses.
// Precedence: --port-telemetry > --port-telemetri > --metrics-addr > DOCKERETIOR_TELEMETRY_PORT > DOCKERETIOR_METRICS_ADDR > ":8080".
func resolveTelemetryAddr(portTelemetry, portTelemetri, metricsAddr, envPort, envAddr string) (addr string, explicit bool, err error) {
	switch {
	case strings.TrimSpace(portTelemetry) != "":
		norm, nErr := telemetry.NormalizeListenAddr(portTelemetry)
		return norm, true, nErr
	case strings.TrimSpace(portTelemetri) != "":
		norm, nErr := telemetry.NormalizeListenAddr(portTelemetri)
		return norm, true, nErr
	case strings.TrimSpace(metricsAddr) != "":
		norm, nErr := telemetry.NormalizeListenAddr(metricsAddr)
		return norm, true, nErr
	case strings.TrimSpace(envPort) != "":
		norm, nErr := telemetry.NormalizeListenAddr(envPort)
		return norm, false, nErr
	case strings.TrimSpace(envAddr) != "":
		norm, nErr := telemetry.NormalizeListenAddr(envAddr)
		return norm, false, nErr
	default:
		return ":8080", false, nil
	}
}

func parseBoolEnv(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "si", "sí", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// promptPortFallback interactively asks the user whether to switch to suggestedAddr or enter a custom port.
func promptPortFallback(in io.Reader, out io.Writer, occupiedAddr, suggestedAddr string) (string, bool) {
	reader := bufio.NewReader(in)
	sugLabel := suggestedAddr
	if p := telemetry.ExtractPort(suggestedAddr); p > 0 {
		sugLabel = fmt.Sprintf("%d", p)
	}
	fmt.Fprintf(out, "\n⚠️  El puerto de telemetría %s ya está ocupado por otro proceso.\n", occupiedAddr)

	for attempt := 0; attempt < 5; attempt++ {
		fmt.Fprintf(out, "¿Cambiar al puerto libre %s? [S/n] o escribe otro puerto (ej: 9090): ", sugLabel)
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", false
		}
		ans := strings.TrimSpace(strings.ToLower(line))
		switch ans {
		case "", "s", "si", "sí", "y", "yes":
			return suggestedAddr, true
		case "n", "no", "q", "quit":
			return "", false
		default:
			norm, nErr := telemetry.NormalizeListenAddr(ans)
			if nErr != nil {
				fmt.Fprintf(out, "❌ %v\n", nErr)
				continue
			}
			return norm, true
		}
	}
	return "", false
}

// chanReader provides a non-blocking, deadlock-free io.Reader fed by keyboard chunks.
type chanReader struct {
	ch        chan []byte
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	buf       []byte
}

func newChanReader(bufferSize int) *chanReader {
	if bufferSize <= 0 {
		bufferSize = 64
	}
	return &chanReader{
		ch:   make(chan []byte, bufferSize),
		done: make(chan struct{}),
	}
}

func (r *chanReader) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)

	select {
	case <-r.done:
		return 0, io.ErrClosedPipe
	default:
	}

	select {
	case r.ch <- cp:
		return len(b), nil
	case <-r.done:
		return 0, io.ErrClosedPipe
	default:
		return len(b), nil
	}
}

func (r *chanReader) Close() error {
	r.closeOnce.Do(func() {
		close(r.done)
	})
	return nil
}

func (r *chanReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	if len(r.buf) > 0 {
		n := copy(p, r.buf)
		r.buf = r.buf[n:]
		r.mu.Unlock()
		return n, nil
	}
	r.mu.Unlock()

	select {
	case data := <-r.ch:
		n := copy(p, data)
		if n < len(data) {
			r.mu.Lock()
			r.buf = append(r.buf, data[n:]...)
			r.mu.Unlock()
		}
		return n, nil
	case <-r.done:
		select {
		case data := <-r.ch:
			n := copy(p, data)
			if n < len(data) {
				r.mu.Lock()
				r.buf = append(r.buf, data[n:]...)
				r.mu.Unlock()
			}
			return n, nil
		default:
			return 0, io.EOF
		}
	}
}

type Supervisor struct {
	ptmx         *os.File
	inMenu       bool
	mu           sync.Mutex
	tuiProgram   *tea.Program
	tuiInput     *chanReader
	tuiDone      chan struct{}
	savedModel   *tui.AppModel
	screen       *vtscreen.Screen
	dockerAPI    docker.API
	daemonCtl    daemon.Controller
	cmd          *exec.Cmd
	done         chan struct{}
	stopOnce     sync.Once
	exitMsg      string
	quitResident bool
	lastChildCwd string
}

type supervisorResult struct {
	exitMsg      string
	exitCode     int
	quitResident bool
	lastCwd      string
}

// buildCleanShellEnv strips DOCKERETIOR_ACTIVE and DOCKERETIOR_DISABLE and sets DOCKERETIOR_DISABLE=1
// so handing off to an interactive shell after quitting resident mode never re-launches dockeretior.
func buildCleanShellEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "DOCKERETIOR_ACTIVE=") || strings.HasPrefix(kv, "DOCKERETIOR_DISABLE=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "DOCKERETIOR_DISABLE=1")
}

func (s *Supervisor) requestShutdown(msg string) {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		if msg != "" {
			s.exitMsg = msg
		}
		s.mu.Unlock()
		close(s.done)
	})
}

func findComposeFile(entries []compose.FileEntry) string {
	priority := []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}
	for _, want := range priority {
		for _, e := range entries {
			if !e.IsDir && e.IsCompose && filepath.Base(e.Path) == want {
				return e.Path
			}
		}
	}
	for _, e := range entries {
		if !e.IsDir && e.IsCompose {
			return e.Path
		}
	}
	return ""
}

func sshMarkerPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("no se pudo determinar el directorio HOME")
	}
	return filepath.Join(home, ".dockeretior_disabled"), nil
}

func sshProfileSnippet() string {
	binPath, err := os.Executable()
	if err != nil || binPath == "" {
		binPath = "/usr/local/bin/dockeretior"
	}
	return fmt.Sprintf(`%s
if [ -z "${DOCKERETIOR_ACTIVE:-}" ] && [ -z "${DOCKERETIOR_DISABLE:-}" ] && [ ! -f "${HOME:-}/.dockeretior_disabled" ]; then
    case "$-" in
        *i*)
            if [ -n "${SSH_TTY:-}${SSH_CONNECTION:-}" ] && [ -t 0 ] && [ -t 1 ] && [ "${TERM:-dumb}" != "dumb" ] && [ -x %q ]; then
                exec %q --supervisor --login-shell
            fi
            ;;
    esac
fi
%s
`, sshBlockStart, binPath, binPath, sshBlockEnd)
}

func chooseUserProfileFile(home string) string {
	shell := filepath.Base(os.Getenv("SHELL"))
	if shell == "zsh" {
		return filepath.Join(home, ".zprofile")
	}
	bashProfile := filepath.Join(home, ".bash_profile")
	if _, err := os.Stat(bashProfile); err == nil {
		return bashProfile
	}
	return filepath.Join(home, ".bashrc")
}

func stripSSHBlock(content string) (string, bool) {
	startIdx := strings.Index(content, sshBlockStart)
	if startIdx < 0 {
		return content, false
	}
	endIdx := strings.Index(content[startIdx:], sshBlockEnd)
	if endIdx < 0 {
		return content, false
	}
	endPos := startIdx + endIdx + len(sshBlockEnd)
	if endPos < len(content) && content[endPos] == '\n' {
		endPos++
	}
	before := content[:startIdx]
	after := content[endPos:]
	return strings.TrimRight(before, "\n") + "\n" + strings.TrimLeft(after, "\n"), true
}

func runSSHEnable() error {
	marker, err := sshMarkerPath()
	if err != nil {
		return err
	}
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		return err
	}

	if _, err := os.Stat("/etc/profile.d/zz-dockeretior.sh"); err == nil {
		fmt.Println("✔ Auto-residente SSH activado (usando /etc/profile.d/zz-dockeretior.sh).")
		fmt.Println("  En tu próxima sesión SSH interactiva, Dockeretior quedará residente automáticamente.")
		fmt.Println("  Teclas: [Ctrl+\\] / [F12] / [Ctrl+Alt+Espacio]")
		return nil
	}

	home := filepath.Dir(marker)
	profilePath := chooseUserProfileFile(home)
	existingBytes, _ := os.ReadFile(profilePath)
	existing := string(existingBytes)
	if strings.Contains(existing, sshBlockStart) {
		fmt.Printf("✔ Auto-residente SSH ya estaba configurado en %s.\n", profilePath)
		return nil
	}

	var b strings.Builder
	b.WriteString(existing)
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		b.WriteByte('\n')
	}
	if len(existing) > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(sshProfileSnippet())

	if err := os.WriteFile(profilePath, []byte(b.String()), 0644); err != nil {
		return fmt.Errorf("no se pudo escribir %s: %w", profilePath, err)
	}
	fmt.Printf("✔ Auto-residente SSH activado en %s.\n", profilePath)
	fmt.Println("  Reconecta por SSH y pulsa [Ctrl+\\] / [F12] / [Ctrl+Alt+Espacio] para abrir el menú.")
	return nil
}

func runSSHDisable() error {
	marker, err := sshMarkerPath()
	if err != nil {
		return err
	}
	if err := os.WriteFile(marker, []byte("disabled\n"), 0644); err != nil {
		return err
	}

	home := filepath.Dir(marker)
	for _, name := range []string{".bash_profile", ".bashrc", ".zprofile", ".zshrc"} {
		p := filepath.Join(home, name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if updated, changed := stripSSHBlock(string(data)); changed {
			_ = os.WriteFile(p, []byte(updated), 0644)
			fmt.Printf("✔ Bloque SSH eliminado de %s.\n", p)
		}
	}
	fmt.Printf("✔ Auto-residente SSH desactivado para tu usuario (%s).\n", marker)
	fmt.Println("  Puedes reactivarlo cuando quieras con: dockeretior --ssh-enable")
	return nil
}

func printHelpUsage() {
	out := flag.CommandLine.Output()
	fmt.Fprintf(out, `dockeretior v%s (alias: dockereitor)
Supervisor residente SSH con menú flotante sobre tu shell, editor Notepad integrado,
AutoDoctor, Docker Compose visual y daemon OpenTelemetry/Prometheus headless.

USO:
  dockeretior [opciones] [archivo]

MODOS DE INTERFAZ:
  --supervisor, -s          Fuerza modo supervisor PTY residente (activo por defecto en TTY)
  --tui, -t                 Abre directamente la TUI sin supervisor PTY
  --containers              Abre la TUI directamente en el panel de contenedores
  --notepad, -n [archivo]   Abre directamente el editor Notepad integrado
  --login-shell             Inicia la shell interna del supervisor como login shell (-l)
  --ssh-enable              Activa inicio residente automático en sesiones SSH del usuario
  --ssh-disable             Desactiva inicio residente automático en sesiones SSH del usuario

TELEMETRÍA OPENTELEMETRY / PROMETHEUS (sin web UI):
  --daemon                  Ejecuta el exportador OpenTelemetry/Prometheus en primer plano
  --port-telemetry <puerto> Puerto o dirección HTTP (ej: 8080, 9090, 127.0.0.1:9090)
  --port-telemetri <puerto> Alias de --port-telemetry
  --metrics-addr <addr>     Dirección HTTP de escucha (por defecto: :8080 / cAdvisor)
  --web-config <ruta>       Fichero YAML de seguridad estilo node_exporter
                            (por defecto: /etc/dockeretior.conf o ~/.dockeretior/dockeretior.conf)
  --auto-port               Si el puerto está ocupado, cambia a otro libre (default: true;
                            en terminal interactivo pregunta primero)
  --otlp-endpoint <url>     Endpoint OTLP HTTP opcional para push de métricas
  --scrape-interval <dur>   Intervalo de muestreo de contenedores (default: 15s)
  --audit-interval <dur>    Intervalo de auditoría AutoDoctor (default: 60s)
  --daemon-ctl <acción>     Control del daemon:
                            start|stop|restart|enable|disable|status|install|uninstall|logs|
                            set-port|set-auth|remove-auth|hash-password

DIAGNÓSTICO Y UTILIDADES:
  --doctor                  Ejecuta AutoDoctor y muestra el informe de salud en consola
  --net [contenedor]        Analiza conexiones, tráfico, puertos, DNS y anomalías de red
  --compose [ruta]          Muestra el mapa topológico ASCII de Docker Compose
  --test-alert              Envía una alerta de prueba a Webhook / Telegram
  --debug-keys              Muestra los bytes exactos enviados por el teclado
  --version                 Muestra la versión de dockeretior
  --help, -h                Muestra esta ayuda

VARIABLES DE ENTORNO:
  DOCKERETIOR_TELEMETRY_PORT  Puerto por defecto (ej: 9090)
  DOCKERETIOR_METRICS_ADDR    Dirección por defecto (ej: :8080)
  DOCKERETIOR_WEB_CONFIG      Ruta a dockeretior.conf (alias: DOCKERETIOR_CONF)
  DOCKERETIOR_AUTO_PORT       true/false para fallback automático si el puerto está ocupado
  DOCKERETIOR_OTLP_ENDPOINT   URL push OTLP HTTP opcional
  DOCKERETIOR_DISABLE=1       Desactiva el auto-arranque residente en la sesión actual

EJEMPLOS:
  dockeretior                                     # Residente SSH/PTY (Ctrl+\, F12, Ctrl+Alt+Espacio)
  dockeretior --tui                               # Menú principal directo
  dockeretior --net                               # Tabla de red de contenedores activos
  dockeretior --net nginx                         # Análisis profundo de red de un contenedor
  dockeretior --notepad /etc/docker/daemon.json   # Editar fichero con Notepad
  dockeretior --daemon --port-telemetri 9090      # Exportador OTel/Prometheus en :9090/metrics
  dockeretior --daemon --port-telemetry 8080 --auto-port=false
  dockeretior --daemon-ctl set-port 9090          # Cambia puerto persistente y reinicia daemon
  sudo dockeretior --daemon-ctl set-auth prometheus   # Configura Basic Auth (bcrypt) en /etc/dockeretior.conf
  dockeretior --daemon-ctl hash-password          # Genera hash bcrypt para /etc/dockeretior.conf o Ansible
`, appVersion)
}

func main() {
	supervisorFlag := flag.Bool("supervisor", false, "Fuerza modo supervisor PTY residente en segundo plano (Hot-Toggle)")
	flag.BoolVar(supervisorFlag, "s", false, "Alias de --supervisor")
	tuiFlag := flag.Bool("tui", false, "Abre directamente la interfaz TUI sin supervisor PTY")
	flag.BoolVar(tuiFlag, "t", false, "Alias de --tui")
	containersFlag := flag.Bool("containers", false, "Abre la TUI directamente en el panel de contenedores")
	notepadFlag := flag.Bool("notepad", false, "Abre directamente el editor Notepad integrado (ruta de archivo opcional)")
	flag.BoolVar(notepadFlag, "n", false, "Alias de --notepad")
	loginShellFlag := flag.Bool("login-shell", false, "Inicia la shell interna del supervisor como login shell (-l)")
	sshEnableFlag := flag.Bool("ssh-enable", false, "Activa el inicio residente automático en sesiones SSH para el usuario actual")
	sshDisableFlag := flag.Bool("ssh-disable", false, "Desactiva el inicio residente automático en sesiones SSH para el usuario actual")
	debugKeys := flag.Bool("debug-keys", false, "Modo diagnóstico: muestra los bytes exactos enviados por el teclado")
	doctorFlag := flag.Bool("doctor", false, "Ejecuta AutoDoctor y muestra el informe de salud del servidor en consola")
	netFlag := flag.Bool("net", false, "Analiza la actividad y funciones de red de los contenedores (nombre/ID opcional)")
	flag.BoolVar(netFlag, "network", false, "Alias de --net")
	composeFlag := flag.Bool("compose", false, "Analiza y muestra el mapa topológico del archivo Compose local (o ruta indicada)")
	testAlertFlag := flag.Bool("test-alert", false, "Envía una notificación de prueba a los webhooks/Telegram configurados")
	daemonFlag := flag.Bool("daemon", false, "Ejecuta el servidor OpenTelemetry/Prometheus en primer plano (puerto cAdvisor :8080, sin web UI)")
	daemonCtlFlag := flag.String("daemon-ctl", "", "Control del daemon: start|stop|restart|enable|disable|status|install|uninstall|logs|set-port|set-auth|remove-auth|hash-password")
	portTelemetryFlag := flag.String("port-telemetry", "", "Puerto o dirección HTTP para telemetría (ej: 8080, 9090, 127.0.0.1:9090)")
	portTelemetriFlag := flag.String("port-telemetri", "", "Alias de --port-telemetry")
	metricsAddrFlag := flag.String("metrics-addr", "", "Dirección de escucha del endpoint OpenTelemetry/Prometheus (por defecto :8080)")
	webConfigFlag := flag.String("web-config", envOrDefault("DOCKERETIOR_WEB_CONFIG", os.Getenv("DOCKERETIOR_CONF")), "Ruta al fichero YAML de seguridad (Basic Auth bcrypt y TLS) estilo node_exporter")
	flag.StringVar(webConfigFlag, "auth-config", envOrDefault("DOCKERETIOR_WEB_CONFIG", os.Getenv("DOCKERETIOR_CONF")), "Alias de --web-config")
	autoPortFlag := flag.Bool("auto-port", true, "Si el puerto está ocupado, cambia automáticamente a otro puerto libre")
	otlpEndpointFlag := flag.String("otlp-endpoint", os.Getenv("DOCKERETIOR_OTLP_ENDPOINT"), "Endpoint OTLP HTTP opcional para enviar métricas push")
	scrapeIntervalFlag := flag.String("scrape-interval", envOrDefault("DOCKERETIOR_SCRAPE_INTERVAL", "15s"), "Intervalo de muestreo de contenedores para OpenTelemetry")
	auditIntervalFlag := flag.String("audit-interval", envOrDefault("DOCKERETIOR_AUDIT_INTERVAL", "60s"), "Intervalo de auditoría AutoDoctor para OpenTelemetry")
	versionFlag := flag.Bool("version", false, "Muestra la versión de dockeretior")
	flag.Usage = printHelpUsage
	flag.Parse()

	autoPortExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "auto-port" {
			autoPortExplicit = true
		}
	})
	effectiveAutoPort := *autoPortFlag
	if !autoPortExplicit {
		effectiveAutoPort = parseBoolEnv("DOCKERETIOR_AUTO_PORT", true)
	}

	if *versionFlag {
		fmt.Printf("dockeretior v%s (TUI Residente, Notepad, AutoDoctor, Compose & OpenTelemetry Exporter)\n", appVersion)
		return
	}

	listenAddr, explicitAddr, err := resolveTelemetryAddr(
		*portTelemetryFlag,
		*portTelemetriFlag,
		*metricsAddrFlag,
		os.Getenv("DOCKERETIOR_TELEMETRY_PORT"),
		os.Getenv("DOCKERETIOR_METRICS_ADDR"),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
	overrideAddr := ""
	if explicitAddr {
		overrideAddr = listenAddr
	}

	if *sshEnableFlag {
		if err := runSSHEnable(); err != nil {
			fmt.Fprintf(os.Stderr, "❌ %v\n", err)
			os.Exit(1)
		}
		return
	}
	if *sshDisableFlag {
		if err := runSSHDisable(); err != nil {
			fmt.Fprintf(os.Stderr, "❌ %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *debugKeys {
		runDebugKeys()
		return
	}

	isTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))

	if *daemonCtlFlag != "" {
		arg0 := ""
		if flag.NArg() > 0 {
			arg0 = flag.Arg(0)
		}
		if err := runDaemonCtl(*daemonCtlFlag, overrideAddr, listenAddr, arg0, *webConfigFlag, explicitAddr, effectiveAutoPort, autoPortExplicit, isTTY); err != nil {
			fmt.Fprintf(os.Stderr, "❌ %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *testAlertFlag {
		cfg := alerts.LoadAlertConfig("")
		fmt.Printf("Configuración de alertas (~/.dockeretior/alerts.json):\n")
		fmt.Printf(" • Servidor : %s\n", cfg.ServerName)
		fmt.Printf(" • Webhook  : %s\n", cfg.WebhookURL)
		fmt.Printf(" • Telegram : Bot=%t, ChatID=%s\n", cfg.TelegramBotToken != "", cfg.TelegramChatID)
		if cfg.WebhookURL == "" && (cfg.TelegramBotToken == "" || cfg.TelegramChatID == "") {
			fmt.Println("⚠️  No hay ningún Webhook ni bot de Telegram completo configurado en ~/.dockeretior/alerts.json.")
			fmt.Println("   Edita el archivo y define \"webhook_url\" o \"telegram_bot_token\" + \"telegram_chat_id\".")
			return
		}
		payload := alerts.AlertPayload{
			ServerName:     cfg.ServerName,
			Title:          "Prueba de Notificación Dockeretior",
			Target:         "Docker Host",
			Severity:       autodoctor.SeverityInfo,
			RootCause:      "Comprobación manual de conectividad de alertas.",
			Recommendation: "Las notificaciones automáticas están operativas.",
			Timestamp:      time.Now(),
		}
		testCfg := cfg
		testCfg.Enabled = true
		if err := alerts.DispatchAlert(context.Background(), testCfg, payload); err != nil {
			fmt.Printf("❌ Error enviando alerta: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("✔ Alerta de prueba enviada con éxito.")
		return
	}

	if *composeFlag {
		var foundPath string
		if flag.NArg() > 0 {
			foundPath = flag.Arg(0)
		} else {
			cwd, _ := os.Getwd()
			entries, err := compose.ScanDirectory(cwd)
			if err != nil {
				fmt.Printf("❌ Error explorando directorio: %v\n", err)
				os.Exit(1)
			}
			foundPath = findComposeFile(entries)
		}
		if foundPath == "" {
			fmt.Println("⚠️  No se encontró ningún archivo Compose (.yml / .yaml) en el directorio actual.")
			os.Exit(1)
		}
		stack, err := compose.ParseComposeStack(foundPath)
		if err != nil {
			fmt.Printf("❌ Error al procesar archivo compose: %v\n", err)
			os.Exit(1)
		}
		graph := compose.BuildTopologyGraph(stack)
		fmt.Print(compose.RenderTopologyASCII(stack, graph, 90))
		return
	}

	// Notepad can open directly even without Docker socket
	notepadFile := ""
	if *notepadFlag && flag.NArg() > 0 {
		notepadFile = flag.Arg(0)
	}

	alreadyActive := os.Getenv("DOCKERETIOR_ACTIVE") != ""
	mode := resolveRunMode(*supervisorFlag, *tuiFlag, *containersFlag, *notepadFlag, alreadyActive, isTTY)

	var dockerAPI docker.API
	if mode != "notepad" {
		dockerCli, err := docker.NewClient()
		if err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  Aviso: Docker socket no detectado (%v). Ejecutando en modo desconectado.\n", err)
		} else if dockerCli != nil {
			dockerAPI = dockerCli
			defer func() {
				_ = dockerCli.Close()
			}()
		}
	}

	if *daemonFlag {
		scrapeDur, err := time.ParseDuration(*scrapeIntervalFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  scrape-interval inválido (%s), usando 15s.\n", *scrapeIntervalFlag)
			scrapeDur = 15 * time.Second
		}
		auditDur, err := time.ParseDuration(*auditIntervalFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  audit-interval inválido (%s), usando 60s.\n", *auditIntervalFlag)
			auditDur = 60 * time.Second
		}

		webCfg, err := telemetry.LoadWebConfig(*webConfigFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ %v\n", err)
			os.Exit(1)
		}

		ln, actualAddr, fellBack, bindErr := bindTelemetryListener(listenAddr, effectiveAutoPort, autoPortExplicit, isTTY)
		if bindErr != nil {
			fmt.Fprintf(os.Stderr, "❌ %v\n", bindErr)
			os.Exit(1)
		}
		if fellBack {
			fmt.Printf("⚠️  Puerto %s ocupado; usando puerto libre %s.\n", listenAddr, actualAddr)
		}

		writtenAddrs := daemon.WriteRuntimeAddr(actualAddr)
		defer daemon.ClearRuntimeAddr(writtenAddrs...)

		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		cfg := telemetry.Config{
			ListenAddr:     actualAddr,
			MetricsPath:    "/metrics",
			OTLPEndpoint:   *otlpEndpointFlag,
			ScrapeInterval: scrapeDur,
			AuditInterval:  auditDur,
			Version:        appVersion,
			WebConfigPath:  webCfg.SourcePath(),
			WebConfig:      webCfg,
		}
		exp, err := telemetry.NewExporter(ctx, cfg, dockerAPI)
		if err != nil {
			_ = ln.Close()
			fmt.Fprintf(os.Stderr, "❌ Error iniciando exportador OpenTelemetry: %v\n", err)
			os.Exit(1)
		}
		srv, err := telemetry.NewServerWithWebConfig(exp, webCfg)
		if err != nil {
			_ = ln.Close()
			fmt.Fprintf(os.Stderr, "❌ Error configurando seguridad HTTP/TLS: %v\n", err)
			os.Exit(1)
		}
		scheme := "http"
		if srv.TLSEnabled() {
			scheme = "https"
		}
		fmt.Printf("dockeretior daemon v%s escuchando en %s (%s, endpoints: /metrics, /healthz; scrape=%s, audit=%s)\n",
			appVersion, actualAddr, strings.ToUpper(scheme), cfg.ScrapeInterval, cfg.AuditInterval)
		if webCfg.HasBasicAuth() {
			fmt.Printf("Seguridad: Basic Auth (bcrypt) ACTIVO (%d usuario(s)) desde %s\n", webCfg.UserCount(), webCfg.SourcePath())
		} else {
			fmt.Printf("⚠️  Seguridad: Basic Auth DESACTIVADO (sin usuarios en /etc/dockeretior.conf). Usa 'sudo dockeretior --daemon-ctl set-auth prometheus' para activarlo.\n")
		}
		if warn := webCfg.PermissionsWarning(); warn != "" {
			fmt.Printf("⚠️  %s\n", warn)
		}
		if srv.TLSEnabled() {
			if webCfg.HasMTLS() {
				fmt.Printf("Seguridad: HTTPS/TLS + mTLS ACTIVO (%s)\n", webCfg.TLSServerConfig.CertFile)
			} else {
				fmt.Printf("Seguridad: HTTPS/TLS ACTIVO (%s)\n", webCfg.TLSServerConfig.CertFile)
			}
		}
		if cfg.OTLPEndpoint != "" {
			fmt.Printf("OTLP HTTP push habilitado -> %s\n", cfg.OTLPEndpoint)
		}
		if err := srv.Serve(ctx, ln); err != nil {
			fmt.Fprintf(os.Stderr, "❌ Error en daemon OpenTelemetry: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("dockeretior daemon detenido limpiamente.")
		return
	}

	if *netFlag {
		if dockerAPI == nil {
			fmt.Println("❌ Error: No se puede conectar al socket de Docker.")
			os.Exit(1)
		}
		selector := ""
		if flag.NArg() > 0 {
			selector = flag.Arg(0)
		}
		if err := runNetworkCLI(context.Background(), dockerAPI, selector); err != nil {
			fmt.Fprintf(os.Stderr, "❌ %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *doctorFlag {
		if dockerAPI == nil {
			fmt.Println("❌ Error: No se puede conectar al socket de Docker.")
			os.Exit(1)
		}
		auditOpts := autodoctor.AuditOptions{}
		stCtx, stCancel := context.WithTimeout(context.Background(), 2*time.Second)
		st := daemon.NewSystemManagerWithAddr(overrideAddr).Status(stCtx)
		stCancel()
		if st.Active && !st.AuthEnabled && telemetry.IsNonLoopbackAddr(st.ListenAddr) {
			auditOpts.TelemetryExposedAddr = st.ListenAddr
		}
		rep, err := autodoctor.RunAuditWithOptions(context.Background(), dockerAPI, auditOpts)
		if err != nil {
			fmt.Printf("❌ Error ejecutando diagnóstico: %v\n", err)
			os.Exit(1)
		}
		printDoctorCLIReport(rep)

		cfg := alerts.LoadAlertConfig("")
		if cfg.Enabled {
			sent, alertErr := alerts.DispatchReport(context.Background(), cfg, rep, "", 30*time.Minute)
			if alertErr != nil {
				fmt.Fprintf(os.Stderr, "⚠️  Error enviando alertas: %v\n", alertErr)
			} else if sent > 0 {
				fmt.Printf("🚨 Se enviaron %d alerta(s) crítica(s).\n", sent)
			}
		}
		return
	}

	daemonCtl := daemon.NewSystemManagerWithAddr(overrideAddr)

	if mode == "notepad" || mode == "tui" {
		cwd, _ := os.Getwd()
		p := tea.NewProgram(tui.NewAppWithOptions(dockerAPI, cwd, tui.AppOptions{
			StartInContainers: *containersFlag,
			StartInNotepad:    mode == "notepad",
			NotepadFile:       notepadFile,
			DaemonController:  daemonCtl,
		}), tea.WithAltScreen())
		if _, err := p.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "Error ejecutando TUI: %v\n", err)
			os.Exit(1)
		}
		return
	}

	res := runSupervisor(dockerAPI, daemonCtl, *loginShellFlag)
	if res.exitMsg != "" {
		os.Stdout.WriteString(res.exitMsg)
	}
	if res.quitResident && *loginShellFlag {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/bash"
		}
		shellBin, lookErr := exec.LookPath(shell)
		if lookErr != nil {
			shellBin = shell
		}
		if res.lastCwd != "" {
			_ = os.Chdir(res.lastCwd)
		}
		if execErr := syscall.Exec(shellBin, []string{shellBin}, buildCleanShellEnv(os.Environ())); execErr != nil {
			fmt.Fprintf(os.Stderr, "❌ No se pudo abrir la shell limpia (%s): %v\n", shellBin, execErr)
			os.Exit(1)
		}
	}
	if res.exitCode != 0 {
		os.Exit(res.exitCode)
	}
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func bindTelemetryListener(listenAddr string, autoPort, autoPortExplicit, isTTY bool) (net.Listener, string, bool, error) {
	ln, actual, fellBack, err := telemetry.ListenWithFallback(listenAddr, false, 100)
	if err == nil {
		return ln, actual, fellBack, nil
	}
	var inUse *telemetry.PortInUseError
	if !errors.As(err, &inUse) {
		return nil, "", false, err
	}
	if !autoPort {
		return nil, "", false, fmt.Errorf("puerto %s ocupado (usa --port-telemetri %s o --auto-port=true)", inUse.RequestedAddr, fmt.Sprintf("%d", telemetry.ExtractPort(inUse.SuggestedAddr)))
	}
	if isTTY && !autoPortExplicit {
		target := inUse.RequestedAddr
		suggested := inUse.SuggestedAddr
		for {
			chosen, ok := promptPortFallback(os.Stdin, os.Stdout, target, suggested)
			if !ok {
				return nil, "", false, fmt.Errorf("inicio cancelado: el puerto %s está ocupado", inUse.RequestedAddr)
			}
			ln2, actual2, _, err2 := telemetry.ListenWithFallback(chosen, false, 100)
			if err2 == nil {
				return ln2, actual2, actual2 != listenAddr, nil
			}
			var inUse2 *telemetry.PortInUseError
			if errors.As(err2, &inUse2) {
				target = inUse2.RequestedAddr
				suggested = inUse2.SuggestedAddr
				continue
			}
			return nil, "", false, err2
		}
	}
	return telemetry.ListenWithFallback(listenAddr, true, 100)
}

func targetWebConfigPath(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if os.Geteuid() == 0 {
		return telemetry.SystemWebConfigPath
	}
	return telemetry.UserWebConfigPath()
}

func readPasswordForAuth(in *os.File, out io.Writer, isTTY bool, allowGenerate bool) (password string, generated bool, err error) {
	if isTTY {
		if allowGenerate {
			fmt.Fprint(out, "Contraseña (Enter para generar una aleatoria segura): ")
		} else {
			fmt.Fprint(out, "Contraseña: ")
		}
		pwBytes, rErr := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(out)
		if rErr != nil {
			return "", false, rErr
		}
		pw := string(pwBytes)
		if pw == "" {
			if !allowGenerate {
				return "", false, fmt.Errorf("la contraseña no puede estar vacía")
			}
			gen, gErr := telemetry.GenerateRandomPassword(24)
			return gen, true, gErr
		}
		fmt.Fprint(out, "Repite la contraseña: ")
		pw2Bytes, rErr := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(out)
		if rErr != nil {
			return "", false, rErr
		}
		if string(pw2Bytes) != pw {
			return "", false, fmt.Errorf("las contraseñas no coinciden")
		}
		return pw, false, nil
	}

	reader := bufio.NewReader(in)
	line, rErr := reader.ReadString('\n')
	if rErr != nil && !errors.Is(rErr, io.EOF) {
		return "", false, rErr
	}
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		if !allowGenerate {
			return "", false, fmt.Errorf("entrada vacía por stdin")
		}
		gen, gErr := telemetry.GenerateRandomPassword(24)
		return gen, true, gErr
	}
	return pw, false, nil
}

func runDaemonCtl(action, overrideAddr, listenAddr, arg0, webConfigPath string, explicitAddr, autoPort, autoPortExplicit, isTTY bool) error {
	switch action {
	case "hash-password":
		pw, _, err := readPasswordForAuth(os.Stdin, os.Stderr, isTTY, false)
		if err != nil {
			return err
		}
		hash, err := telemetry.HashPassword(pw)
		if err != nil {
			return err
		}
		fmt.Println(hash)
		return nil

	case "set-auth":
		username := strings.TrimSpace(arg0)
		if username == "" {
			username = "prometheus"
		}
		targetPath := targetWebConfigPath(webConfigPath)
		pw, generated, err := readPasswordForAuth(os.Stdin, os.Stderr, isTTY, true)
		if err != nil {
			return err
		}
		hash, err := telemetry.HashPassword(pw)
		if err != nil {
			return err
		}
		if err := telemetry.UpsertBasicAuthUser(targetPath, username, hash); err != nil {
			return fmt.Errorf("no se pudo escribir %s: %w", targetPath, err)
		}
		fmt.Printf("✔ Basic Auth (bcrypt) configurado para usuario %q en %s (permisos 0600).\n", username, targetPath)
		if generated {
			fmt.Printf("🔑 Contraseña generada (guárdala ahora, no se volverá a mostrar): %s\n", pw)
		}

		ctl := daemon.NewSystemManagerWithAddr(overrideAddr)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if ctl.Status(ctx).Active {
			if msg, rErr := ctl.Restart(ctx); rErr != nil {
				fmt.Fprintf(os.Stderr, "⚠️  Configuración guardada, pero no se pudo reiniciar el daemon: %v\n", rErr)
			} else if msg != "" {
				fmt.Println(msg)
			}
		}

		fmt.Printf(`
Bloque listo para prometheus.yml:
  scrape_configs:
    - job_name: dockeretior
      metrics_path: /metrics
      basic_auth:
        username: %s
        password_file: /etc/prometheus/secrets/dockeretior.pass
      static_configs:
        - targets: ["<IP_SERVIDOR>:%d"]
`, username, max(1, telemetry.ExtractPort(listenAddr)))
		return nil

	case "remove-auth":
		username := strings.TrimSpace(arg0)
		if username == "" {
			return fmt.Errorf("indica el usuario a eliminar (ej: sudo dockeretior --daemon-ctl remove-auth prometheus)")
		}
		targetPath := targetWebConfigPath(webConfigPath)
		removed, err := telemetry.RemoveBasicAuthUser(targetPath, username)
		if err != nil {
			return fmt.Errorf("no se pudo actualizar %s: %w", targetPath, err)
		}
		if !removed {
			fmt.Printf("ℹ️  El usuario %q no existía en %s.\n", username, targetPath)
			return nil
		}
		fmt.Printf("✔ Usuario %q eliminado de %s.\n", username, targetPath)
		ctl := daemon.NewSystemManagerWithAddr(overrideAddr)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if ctl.Status(ctx).Active {
			if msg, rErr := ctl.Restart(ctx); rErr != nil {
				fmt.Fprintf(os.Stderr, "⚠️  Configuración guardada, pero no se pudo reiniciar el daemon: %v\n", rErr)
			} else if msg != "" {
				fmt.Println(msg)
			}
		}
		return nil
	}

	ctl := daemon.NewSystemManagerWithAddr(overrideAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if action == "set-port" {
		target := arg0
		if target == "" && explicitAddr {
			target = listenAddr
		}
		if target == "" {
			return fmt.Errorf("indica el puerto o dirección (ej: dockeretior --daemon-ctl set-port 9090)")
		}
		msg, err := ctl.SetListenAddr(ctx, target)
		if msg != "" {
			fmt.Println(msg)
		}
		return err
	}

	if explicitAddr && (action == "start" || action == "restart" || action == "install") {
		if msg, err := ctl.SetListenAddr(ctx, listenAddr); err != nil {
			return err
		} else if msg != "" {
			fmt.Println(msg)
		}
	}

	if action == "start" {
		st := ctl.Status(ctx)
		if !st.Active && st.PortOccupied {
			if !autoPort {
				return fmt.Errorf("puerto %s ocupado (libre: %s). Usa --port-telemetri %d o --auto-port=true",
					st.ListenAddr, st.SuggestedAddr, telemetry.ExtractPort(st.SuggestedAddr))
			}
			chosen := st.SuggestedAddr
			if isTTY && !autoPortExplicit {
				var ok bool
				chosen, ok = promptPortFallback(os.Stdin, os.Stdout, st.ListenAddr, st.SuggestedAddr)
				if !ok {
					return fmt.Errorf("inicio cancelado: puerto %s ocupado", st.ListenAddr)
				}
			} else {
				fmt.Printf("⚠️  Puerto %s ocupado; cambiando automáticamente a %s.\n", st.ListenAddr, chosen)
			}
			if msg, err := ctl.SetListenAddr(ctx, chosen); err != nil {
				return err
			} else if msg != "" {
				fmt.Println(msg)
			}
		}
	}

	var (
		msg string
		err error
	)
	switch action {
	case "status":
		st := ctl.Status(ctx)
		tlsLabel := "HTTP (sin TLS)"
		if st.TLSEnabled {
			tlsLabel = "HTTPS/TLS"
		}
		fmt.Printf("Backend    : %s\n", st.Backend)
		fmt.Printf("Unidad     : %s (instalada: %t)\n", st.UnitPath, st.UnitInstalled)
		fmt.Printf("Estado     : %s (PID %d)\n", st.ActiveState, st.PID)
		fmt.Printf("Arranque   : %s\n", st.EnabledState)
		fmt.Printf("Puerto     : %s (configurado: %s)\n", st.ListenAddr, st.ConfiguredAddr)
		if st.PortOccupied {
			fmt.Printf("Conflicto  : ocupado por otro proceso (libre sugerido: %s)\n", st.SuggestedAddr)
		}
		fmt.Printf("Endpoint   : %s (healthz OK: %t)\n", st.MetricsURL, st.HealthOK)
		fmt.Printf("Seguridad  : %s │ %s │ %s\n", st.AuthNote, tlsLabel, st.WebConfigPath)
		fmt.Printf("Resumen    : %s\n", st.Summary)
		if st.RawStatus != "" {
			fmt.Printf("\n%s\n", st.RawStatus)
		}
		return nil
	case "start":
		msg, err = ctl.Start(ctx)
	case "stop":
		msg, err = ctl.Stop(ctx)
	case "restart":
		msg, err = ctl.Restart(ctx)
	case "enable":
		msg, err = ctl.Enable(ctx)
	case "disable":
		msg, err = ctl.Disable(ctx)
	case "install":
		msg, err = ctl.Install(ctx)
	case "uninstall":
		msg, err = ctl.Uninstall(ctx)
	case "logs":
		msg, err = ctl.Logs(ctx, 80)
	default:
		return fmt.Errorf("acción desconocida %q (usa: start|stop|restart|enable|disable|status|install|uninstall|logs|set-port|set-auth|remove-auth|hash-password)", action)
	}
	if msg != "" {
		fmt.Println(msg)
	}
	return err
}

func runSupervisor(dockerAPI docker.API, daemonCtl daemon.Controller, loginShell bool) supervisorResult {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}

	var args []string
	if loginShell {
		args = append(args, "-l")
	}
	cmd := exec.Command(shell, args...)
	cmd.Env = append(os.Environ(), "DOCKERETIOR_ACTIVE=1")

	ptmx, err := pty.Start(cmd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error al iniciar pseudo-terminal (PTY): %v\n", err)
		return supervisorResult{exitCode: 1}
	}
	defer ptmx.Close()

	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error configurando modo raw en terminal: %v\n", err)
		return supervisorResult{exitCode: 1}
	}
	defer func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }()

	initW, initH, sizeErr := term.GetSize(int(os.Stdout.Fd()))
	if sizeErr != nil || initW <= 0 || initH <= 0 {
		initW, initH = 80, 24
	}

	sup := &Supervisor{
		ptmx:      ptmx,
		screen:    vtscreen.New(initW, initH),
		dockerAPI: dockerAPI,
		daemonCtl: daemonCtl,
		cmd:       cmd,
		done:      make(chan struct{}),
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGWINCH)
	defer signal.Stop(sigChan)
	go func() {
		for {
			select {
			case <-sup.done:
				return
			case _, ok := <-sigChan:
				if !ok {
					return
				}
				_ = pty.InheritSize(os.Stdin, ptmx)
				if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 && h > 0 {
					sup.screen.Resize(w, h)
					sup.mu.Lock()
					inMenu := sup.inMenu
					p := sup.tuiProgram
					sup.mu.Unlock()
					if inMenu && p != nil {
						p.Send(tea.WindowSizeMsg{Width: w, Height: h})
					}
				}
			}
		}
	}()
	sigChan <- syscall.SIGWINCH

	// Startup banner (also recorded in screen mirror so initial overlay preserves it)
	welcomeBanner := fmt.Sprintf(
		"\r\n\x1b[1;33;44m ╔══ DOCKERETIOR v%s RESIDENTE ══╗ \x1b[0m\r\n"+
			"\x1b[1;30;46m Hotkey: [Ctrl+\\] / [F12] / [Ctrl+Alt+Espacio] \x1b[0m "+
			"\x1b[36mOcultar (residente): Esc/F10/Hotkey │ Quitar residente: F9/Ctrl+Q\x1b[0m\r\n",
		appVersion,
	)
	_, _ = sup.screen.Write([]byte(welcomeBanner))
	os.Stdout.WriteString(welcomeBanner)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if err != nil {
				sup.requestShutdown("")
				return
			}
			// Always mirror live PTY output so the backdrop stays fresh across toggles.
			_, _ = sup.screen.Write(buf[:n])
			sup.mu.Lock()
			inMenu := sup.inMenu
			sup.mu.Unlock()
			if !inMenu {
				_, _ = os.Stdout.Write(buf[:n])
			}
		}
	}()

	inputCh := make(chan []byte, 32)
	go func() {
		defer close(inputCh)
		buf := make([]byte, 256)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			cp := make([]byte, n)
			copy(cp, buf[:n])
			select {
			case inputCh <- cp:
			case <-sup.done:
				return
			}
		}
	}()

loop:
	for {
		select {
		case <-sup.done:
			break loop
		case chunk, ok := <-inputCh:
			if !ok {
				break loop
			}
			if isTriggerSequence(chunk) {
				sup.toggle()
				continue
			}

			sup.mu.Lock()
			inMenu := sup.inMenu
			tuiIn := sup.tuiInput
			sup.mu.Unlock()

			if inMenu {
				if tuiIn != nil {
					_, _ = tuiIn.Write(chunk)
				}
			} else {
				if _, err := ptmx.Write(chunk); err != nil {
					sup.requestShutdown("")
					break loop
				}
			}
		}
	}

	sup.mu.Lock()
	wasInMenu := sup.inMenu
	p := sup.tuiProgram
	tuiIn := sup.tuiInput
	tuiDone := sup.tuiDone
	exitMsg := sup.exitMsg
	quitRes := sup.quitResident
	lastCwd := sup.lastChildCwd
	sup.inMenu = false
	sup.tuiProgram = nil
	sup.tuiInput = nil
	sup.tuiDone = nil
	sup.mu.Unlock()

	if wasInMenu {
		if p != nil {
			p.Quit()
		}
		if tuiIn != nil {
			_ = tuiIn.Close()
		}
		if tuiDone != nil {
			select {
			case <-tuiDone:
			case <-time.After(500 * time.Millisecond):
			}
		}
		os.Stdout.WriteString("\x1b[0m\x1b[?25h\x1b[?1049l")
	}

	_ = ptmx.Close()
	if quitRes && cmd.Process != nil {
		waitDone := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(waitDone)
		}()
		select {
		case <-waitDone:
		case <-time.After(500 * time.Millisecond):
			_ = cmd.Process.Kill()
			<-waitDone
		}
	} else {
		_ = cmd.Wait()
	}
	return supervisorResult{
		exitMsg:      exitMsg,
		exitCode:     0,
		quitResident: quitRes,
		lastCwd:      lastCwd,
	}
}

func (s *Supervisor) toggle() {
	s.mu.Lock()
	if !s.inMenu {
		s.inMenu = true

		pid := 0
		if s.cmd != nil && s.cmd.Process != nil {
			pid = s.cmd.Process.Pid
		}
		currentDir := compose.GetProcessCwd(pid)
		w, h, sizeErr := term.GetSize(int(os.Stdout.Fd()))
		if sizeErr != nil || w <= 0 || h <= 0 {
			w, h = 80, 24
		}
		s.screen.Resize(w, h)
		bgSnap := s.screen.Snapshot()

		var initialModel tui.AppModel
		if s.savedModel != nil {
			initialModel = s.savedModel.ResumeForOverlay(currentDir, bgSnap, w, h)
		} else {
			initialModel = tui.NewAppWithOptions(s.dockerAPI, currentDir, tui.AppOptions{
				SupervisorMode:   true,
				DaemonController: s.daemonCtl,
				Background:       bgSnap,
			})
		}

		os.Stdout.WriteString("\x1b[?1049h\x1b[H")

		reader := newChanReader(64)
		done := make(chan struct{})
		p := tea.NewProgram(
			initialModel,
			tea.WithInput(reader),
			tea.WithOutput(os.Stdout),
		)
		s.tuiInput = reader
		s.tuiProgram = p
		s.tuiDone = done
		s.mu.Unlock()

		go func(prog *tea.Program, width, height int) {
			time.Sleep(20 * time.Millisecond)
			prog.Send(tea.WindowSizeMsg{Width: width, Height: height})
		}(p, w, h)

		go func(prog *tea.Program, inp *chanReader, d chan struct{}) {
			defer close(d)
			finalModel, _ := prog.Run()
			_ = inp.Close()

			appModel, ok := finalModel.(tui.AppModel)

			s.mu.Lock()
			if ok {
				saved := appModel
				s.savedModel = &saved
			}
			if s.tuiProgram == prog {
				if s.inMenu {
					s.inMenu = false
				}
				s.tuiProgram = nil
				s.tuiInput = nil
				s.tuiDone = nil
			}
			os.Stdout.WriteString("\x1b[0m\x1b[?25h\x1b[?1049l")
			s.mu.Unlock()

			if ok && appModel.ShouldExitSupervisor() {
				pid := 0
				if s.cmd != nil && s.cmd.Process != nil {
					pid = s.cmd.Process.Pid
				}
				cwd := compose.GetProcessCwd(pid)
				s.mu.Lock()
				s.quitResident = true
				s.lastChildCwd = cwd
				s.mu.Unlock()

				_ = s.ptmx.Close()
				if s.cmd != nil && s.cmd.Process != nil {
					_ = s.cmd.Process.Signal(syscall.SIGHUP)
					_ = s.cmd.Process.Signal(syscall.SIGTERM)
				}
				s.requestShutdown("\r\n\x1b[32m✔ Dockeretior quitado de residente (shell limpia sin supervisor).\x1b[0m\r\n\x1b[36m  Para volver a activarlo manualmente ejecuta: dockeretior\x1b[0m\r\n")
			}
		}(p, reader, done)
		return
	}

	s.inMenu = false
	p := s.tuiProgram
	inp := s.tuiInput
	done := s.tuiDone
	s.tuiProgram = nil
	s.tuiInput = nil
	s.tuiDone = nil
	s.mu.Unlock()

	// Call Quit() first so Bubble Tea exits cleanly via QuitMsg and returns finalModel to save state.
	if p != nil {
		p.Quit()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}
	if inp != nil {
		_ = inp.Close()
	}
	os.Stdout.WriteString("\x1b[0m\x1b[?25h\x1b[?1049l")
}

func runDebugKeys() {
	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Printf("Error modo raw: %v\n", err)
		return
	}
	defer func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }()

	fmt.Print("\r\n=== MODO DIAGNÓSTICO DE TECLADO DOCKERETIOR ===\r\n")
	fmt.Print("Pulsa cualquier tecla o combinación para ver los bytes que recibe el terminal.\r\n")
	fmt.Print("Pulsa 'Ctrl+C' o 'q' para salir.\r\n\r\n")

	buf := make([]byte, 128)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			break
		}

		chunk := buf[:n]
		if len(chunk) == 1 && (chunk[0] == 0x03 || chunk[0] == 'q') {
			fmt.Print("\r\nSaliendo del modo diagnóstico...\r\n")
			break
		}

		hexStr := ""
		for _, b := range chunk {
			hexStr += fmt.Sprintf("0x%02x ", b)
		}

		matched := "No coincide con trigger"
		if isTriggerSequence(chunk) {
			matched = "\x1b[32m¡COINCIDE CON ACTIVACIÓN DOCKERETIOR!\x1b[0m"
		}

		fmt.Printf("\rBytes: %d | Hex: [ %s] | %s\r\n", n, hexStr, matched)
	}
}

func printDoctorCLIReport(rep *autodoctor.HealthReport) {
	fmt.Println("================================================================================")
	fmt.Printf("🩺 AUTODOCTOR - INFORME DE SALUD DEL SERVIDOR\n")
	fmt.Println("================================================================================")
	fmt.Printf("Salud Global : %d/100 %s %s\n", rep.HealthScore, rep.HealthBadge, rep.HealthLabel)
	fmt.Printf("Contenedores : %d en ejecución, %d detenidos (%d en total)\n", rep.ContainersRunning, rep.ContainersStopped, rep.ContainersTotal)
	fmt.Printf("Generado     : %s\n", rep.GeneratedAt.Format("2006-01-02 15:04:05"))
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println("ESTADO DE SUBSISTEMAS:")
	for _, sub := range rep.Subsystems {
		icon := "🟢"
		if sub.Status == autodoctor.SeverityCritical {
			icon = "🔴"
		} else if sub.Status == autodoctor.SeverityWarning {
			icon = "🟡"
		}
		fmt.Printf("  %s %-15s : %s\n", icon, sub.Name, sub.Summary)
	}
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println("ACCIONES PRIORITARIAS RECOMENDADAS (TOP 3):")
	if len(rep.TopActions) == 0 {
		fmt.Println("  🎉 ¡Sin problemas detectados! El entorno Docker funciona de forma óptima.")
	} else {
		for i, act := range rep.TopActions {
			badge := "🔴 CRÍTICO"
			if act.Severity == autodoctor.SeverityWarning {
				badge = "🟡 ALERTA"
			} else if act.Severity == autodoctor.SeverityInfo {
				badge = "ℹ️ INFO"
			}
			fmt.Printf("  %d. [%s] %s (%s)\n", i+1, badge, act.Title, act.Target)
			fmt.Printf("     ↳ Por qué : %s\n", act.RootCause)
			fmt.Printf("     ↳ Solución: %s\n", act.Recommendation)
			if act.RemediationCommand != "" {
				fmt.Printf("     ↳ Comando : %s\n", act.RemediationCommand)
			}
		}
	}
	if len(rep.Trends) > 0 {
		fmt.Println("--------------------------------------------------------------------------------")
		fmt.Println("DERIVA Y TENDENCIAS HISTÓRICAS:")
		for _, tr := range rep.Trends {
			icon := "📈"
			if tr.IsWarning {
				icon = "⚠️"
			}
			fmt.Printf("  %s %s (%s): %s\n", icon, tr.Target, tr.Metric, tr.ChangeText)
		}
	}
	if rep.Storage.TotalReclaimableBytes > 0 {
		fmt.Println("--------------------------------------------------------------------------------")
		fmt.Printf("💡 ESPACIO RECUPERABLE: %s acumulados en imágenes sin usar, volúmenes huérfanos y caché de Docker.\n",
			docker.FormatBytes(uint64(max(int64(0), rep.Storage.TotalReclaimableBytes))))
		fmt.Printf("   Para liberar imágenes dangling y caché de forma segura: dockeretior --tui (pulsa 'a' y luego 'c')\n")
		fmt.Printf("   o por consola: docker image prune && docker builder prune\n")
	}
	fmt.Println("================================================================================")
}

func runNetworkCLI(ctx context.Context, cli docker.API, selector string) error {
	all, err := cli.ListContainers(ctx, true)
	if err != nil {
		return fmt.Errorf("error listando contenedores: %w", err)
	}
	analyzer := netmon.NewAnalyzer()

	if strings.TrimSpace(selector) != "" {
		target, found := findContainerBySelector(all, selector)
		if !found {
			return fmt.Errorf("no se encontró ningún contenedor que coincida con %q", selector)
		}
		rep, aErr := analyzer.AnalyzeContainer(ctx, cli, target, all, true)
		if aErr != nil {
			return aErr
		}
		fmt.Print(netmon.RenderCLIReport(rep))
		return nil
	}

	var running []types.Container
	for _, c := range all {
		if strings.EqualFold(c.State, "running") {
			running = append(running, c)
		}
	}
	targets := running
	if len(targets) == 0 {
		targets = all
	}
	reports := make([]*netmon.Report, 0, len(targets))
	for _, c := range targets {
		if rep, aErr := analyzer.AnalyzeContainer(ctx, cli, c, all, false); aErr == nil {
			reports = append(reports, rep)
		}
	}
	fmt.Print(netmon.RenderCLISummaryTable(reports))
	fmt.Println("\nUsa: dockeretior --net <nombre-o-id> para el análisis detallado de un contenedor.")
	return nil
}

func findContainerBySelector(containers []types.Container, selector string) (types.Container, bool) {
	sel := strings.TrimSpace(strings.TrimPrefix(selector, "/"))
	selLower := strings.ToLower(sel)

	// 1. Exact name match
	for _, c := range containers {
		for _, n := range c.Names {
			if strings.TrimPrefix(n, "/") == sel {
				return c, true
			}
		}
	}
	// 2. Exact ID or ID prefix (>=3 chars)
	for _, c := range containers {
		if c.ID == sel || (len(sel) >= 3 && strings.HasPrefix(strings.ToLower(c.ID), selLower)) {
			return c, true
		}
	}
	// 3. Case-insensitive substring on name
	for _, c := range containers {
		for _, n := range c.Names {
			if strings.Contains(strings.ToLower(strings.TrimPrefix(n, "/")), selLower) {
				return c, true
			}
		}
	}
	return types.Container{}, false
}

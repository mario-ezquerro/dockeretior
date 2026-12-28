package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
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
	"github.com/mario-ezquerro/dockeretior/internal/alerts"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/compose"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/telemetry"
	"github.com/mario-ezquerro/dockeretior/internal/tui"
	"golang.org/x/term"
)

const appVersion = "1.5.0"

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
	ptmx       *os.File
	inMenu     bool
	mu         sync.Mutex
	tuiProgram *tea.Program
	tuiInput   *chanReader
	tuiDone    chan struct{}
	notepad    *tui.NotepadModel
	dockerAPI  docker.API
	cmd        *exec.Cmd
	done       chan struct{}
	stopOnce   sync.Once
	exitMsg    string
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

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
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
	composeFlag := flag.Bool("compose", false, "Analiza y muestra el mapa topológico del archivo Compose local (o ruta indicada)")
	testAlertFlag := flag.Bool("test-alert", false, "Envía una notificación de prueba a los webhooks/Telegram configurados")
	daemonFlag := flag.Bool("daemon", false, "Ejecuta el servidor OpenTelemetry/Prometheus en primer plano (puerto cAdvisor :8080, sin web UI)")
	daemonCtlFlag := flag.String("daemon-ctl", "", "Control del daemon: start|stop|restart|enable|disable|status|install|uninstall|logs")
	metricsAddrFlag := flag.String("metrics-addr", envOrDefault("DOCKERETIOR_METRICS_ADDR", ":8080"), "Dirección de escucha del endpoint OpenTelemetry/Prometheus")
	otlpEndpointFlag := flag.String("otlp-endpoint", envOrDefault("DOCKERETIOR_OTLP_ENDPOINT", ""), "Endpoint OTLP HTTP opcional para enviar métricas push (ej: http://127.0.0.1:4318/v1/metrics)")
	scrapeIntervalFlag := flag.String("scrape-interval", envOrDefault("DOCKERETIOR_SCRAPE_INTERVAL", "15s"), "Intervalo de muestreo de contenedores para OpenTelemetry")
	auditIntervalFlag := flag.String("audit-interval", envOrDefault("DOCKERETIOR_AUDIT_INTERVAL", "60s"), "Intervalo de auditoría AutoDoctor para OpenTelemetry")
	versionFlag := flag.Bool("version", false, "Muestra la versión de dockeretior")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("dockeretior v%s (SideKick/Norton TUI, Notepad, AutoDoctor, Compose & OpenTelemetry Exporter)\n", appVersion)
		return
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

	if *daemonCtlFlag != "" {
		if err := runDaemonCtl(*daemonCtlFlag); err != nil {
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
	isTTY := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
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
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		cfg := telemetry.Config{
			ListenAddr:     *metricsAddrFlag,
			MetricsPath:    "/metrics",
			OTLPEndpoint:   *otlpEndpointFlag,
			ScrapeInterval: scrapeDur,
			AuditInterval:  auditDur,
			Version:        appVersion,
		}
		exp, err := telemetry.NewExporter(ctx, cfg, dockerAPI)
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ Error iniciando exportador OpenTelemetry: %v\n", err)
			os.Exit(1)
		}
		srv := telemetry.NewServer(exp)
		fmt.Printf("dockeretior daemon v%s escuchando en %s (endpoints: /metrics, /healthz; scrape=%s, audit=%s)\n",
			appVersion, cfg.ListenAddr, cfg.ScrapeInterval, cfg.AuditInterval)
		if cfg.OTLPEndpoint != "" {
			fmt.Printf("OTLP HTTP push habilitado -> %s\n", cfg.OTLPEndpoint)
		}
		if err := srv.Run(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "❌ Error en daemon OpenTelemetry: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("dockeretior daemon detenido limpiamente.")
		return
	}

	if *doctorFlag {
		if dockerAPI == nil {
			fmt.Println("❌ Error: No se puede conectar al socket de Docker.")
			os.Exit(1)
		}
		rep, err := autodoctor.RunAudit(context.Background(), dockerAPI)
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

	if mode == "notepad" || mode == "tui" {
		cwd, _ := os.Getwd()
		p := tea.NewProgram(tui.NewAppWithOptions(dockerAPI, cwd, tui.AppOptions{
			StartInContainers: *containersFlag,
			StartInNotepad:    mode == "notepad",
			NotepadFile:       notepadFile,
		}), tea.WithAltScreen())
		if _, err := p.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "Error ejecutando TUI: %v\n", err)
			os.Exit(1)
		}
		return
	}

	exitMsg, exitCode := runSupervisor(dockerAPI, *loginShellFlag)
	if exitMsg != "" {
		os.Stdout.WriteString(exitMsg)
	}
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}

func runDaemonCtl(action string) error {
	ctl := daemon.NewSystemManager()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var (
		msg string
		err error
	)
	switch action {
	case "status":
		st := ctl.Status(ctx)
		fmt.Printf("Backend  : %s\n", st.Backend)
		fmt.Printf("Unidad   : %s (instalada: %t)\n", st.UnitPath, st.UnitInstalled)
		fmt.Printf("Estado   : %s (PID %d)\n", st.ActiveState, st.PID)
		fmt.Printf("Arranque : %s\n", st.EnabledState)
		fmt.Printf("Endpoint : %s (healthz OK: %t)\n", st.MetricsURL, st.HealthOK)
		fmt.Printf("Resumen  : %s\n", st.Summary)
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
		return fmt.Errorf("acción desconocida %q (usa: start|stop|restart|enable|disable|status|install|uninstall|logs)", action)
	}
	if msg != "" {
		fmt.Println(msg)
	}
	return err
}

func runSupervisor(dockerAPI docker.API, loginShell bool) (string, int) {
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
		return "", 1
	}
	defer ptmx.Close()

	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error configurando modo raw en terminal: %v\n", err)
		return "", 1
	}
	defer func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }()

	sup := &Supervisor{
		ptmx:      ptmx,
		dockerAPI: dockerAPI,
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
				if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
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

	// Retro Norton Commander / Borland SideKick startup banner
	welcomeBanner := fmt.Sprintf(
		"\r\n\x1b[1;33;44m ╔══ DOCKERETIOR v%s RESIDENTE (SIDEKICK / NORTON) ══╗ \x1b[0m\r\n"+
			"\x1b[1;30;46m Hotkey: [Ctrl+\\] / [F12] / [Ctrl+Alt+Espacio] \x1b[0m "+
			"\x1b[36mVolver: Esc/F10 │ Cerrar todo: Ctrl+Q o 'exit'\x1b[0m\r\n",
		appVersion,
	)
	os.Stdout.WriteString(welcomeBanner)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if err != nil {
				sup.requestShutdown("")
				return
			}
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
	sup.inMenu = false
	sup.tuiProgram = nil
	sup.tuiInput = nil
	sup.tuiDone = nil
	sup.mu.Unlock()

	if wasInMenu {
		if tuiIn != nil {
			_ = tuiIn.Close()
		}
		if p != nil {
			p.Quit()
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
	_ = cmd.Wait()
	return exitMsg, 0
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
		sharedNP := s.notepad

		os.Stdout.WriteString("\x1b[?1049h\x1b[H")

		reader := newChanReader(64)
		done := make(chan struct{})
		p := tea.NewProgram(
			tui.NewAppWithOptions(s.dockerAPI, currentDir, tui.AppOptions{
				SupervisorMode: true,
				SharedNotepad:  sharedNP,
			}),
			tea.WithInput(reader),
			tea.WithOutput(os.Stdout),
		)
		s.tuiInput = reader
		s.tuiProgram = p
		s.tuiDone = done
		s.mu.Unlock()

		if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			go func(prog *tea.Program, width, height int) {
				time.Sleep(20 * time.Millisecond)
				prog.Send(tea.WindowSizeMsg{Width: width, Height: height})
			}(p, w, h)
		}

		go func(prog *tea.Program, inp *chanReader, d chan struct{}) {
			defer close(d)
			finalModel, _ := prog.Run()
			_ = inp.Close()

			appModel, ok := finalModel.(tui.AppModel)

			s.mu.Lock()
			if ok && appModel.Notepad() != nil {
				s.notepad = appModel.Notepad()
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
				_ = s.ptmx.Close()
				if s.cmd != nil && s.cmd.Process != nil {
					_ = s.cmd.Process.Kill()
				}
				s.requestShutdown("\r\n\x1b[32m✔ Dockeretior finalizado con éxito.\x1b[0m\r\n")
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

	if inp != nil {
		_ = inp.Close()
	}
	if p != nil {
		p.Quit()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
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

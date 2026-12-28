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

const appVersion = "1.4.1"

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

func main() {
	supervisorFlag := flag.Bool("supervisor", false, "Inicia como supervisor PTY latente en segundo plano (Hot-Toggle)")
	flag.BoolVar(supervisorFlag, "s", false, "Alias de --supervisor")
	_ = flag.Bool("tui", true, "Lanza directamente la interfaz TUI (activo por defecto)")
	containersFlag := flag.Bool("containers", false, "Abre la TUI directamente en el panel de contenedores en lugar del menú principal")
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
		fmt.Printf("dockeretior v%s (Docker TUI, AutoDoctor, Compose Topology & OpenTelemetry Exporter)\n", appVersion)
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

	dockerCli, err := docker.NewClient()
	var dockerAPI docker.API
	if err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  Aviso: Docker socket no detectado (%v). Ejecutando en modo desconectado.\n", err)
	} else if dockerCli != nil {
		dockerAPI = dockerCli
		defer func() {
			_ = dockerCli.Close()
		}()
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

	if !*supervisorFlag {
		cwd, _ := os.Getwd()
		p := tea.NewProgram(tui.NewAppWithOptions(dockerAPI, cwd, tui.AppOptions{
			StartInContainers: *containersFlag,
		}), tea.WithAltScreen())
		if _, err := p.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "Error ejecutando TUI: %v\n", err)
			os.Exit(1)
		}
		return
	}

	exitMsg, exitCode := runSupervisor(dockerAPI)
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

func runSupervisor(dockerAPI docker.API) (string, int) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}

	cmd := exec.Command(shell)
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

	welcomeBanner := "\r\n\x1b[38;5;99m⚓ Dockeretior Supervisor activo\x1b[0m \x1b[90m(Toggle: [Ctrl+\\] / [F12] | Volver: q/Esc | Salir todo: 'exit' o Ctrl+Q)\x1b[0m\r\n"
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
	exitMsg := sup.exitMsg
	sup.inMenu = false
	sup.tuiProgram = nil
	sup.tuiInput = nil
	sup.mu.Unlock()

	if wasInMenu {
		if tuiIn != nil {
			_ = tuiIn.Close()
		}
		if p != nil {
			p.Quit()
		}
		os.Stdout.WriteString("\x1b[?1049l")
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

		os.Stdout.WriteString("\x1b[?1049h\x1b[H")

		reader := newChanReader(64)
		p := tea.NewProgram(
			tui.NewAppWithMode(s.dockerAPI, currentDir, true),
			tea.WithInput(reader),
			tea.WithOutput(os.Stdout),
		)
		s.tuiInput = reader
		s.tuiProgram = p
		s.mu.Unlock()

		if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			go func(prog *tea.Program, width, height int) {
				time.Sleep(20 * time.Millisecond)
				prog.Send(tea.WindowSizeMsg{Width: width, Height: height})
			}(p, w, h)
		}

		go func(prog *tea.Program, inp *chanReader) {
			finalModel, _ := prog.Run()
			_ = inp.Close()

			s.mu.Lock()
			if s.tuiProgram == prog {
				if s.inMenu {
					s.inMenu = false
					os.Stdout.WriteString("\x1b[?1049l")
				}
				s.tuiProgram = nil
				s.tuiInput = nil
			}
			s.mu.Unlock()

			if appModel, ok := finalModel.(tui.AppModel); ok && appModel.ShouldExitSupervisor() {
				_ = s.ptmx.Close()
				if s.cmd != nil && s.cmd.Process != nil {
					_ = s.cmd.Process.Kill()
				}
				s.requestShutdown("\r\n\x1b[32m✔ Dockeretior finalizado con éxito.\x1b[0m\r\n")
			}
		}(p, reader)
		return
	}

	s.inMenu = false
	p := s.tuiProgram
	inp := s.tuiInput
	s.tuiProgram = nil
	s.tuiInput = nil
	s.mu.Unlock()

	if inp != nil {
		_ = inp.Close()
	}
	if p != nil {
		p.Quit()
	}
	os.Stdout.WriteString("\x1b[?1049l")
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
		fmt.Printf("   Para liberar imágenes dangling y caché de forma segura: dockeretior (pulsa 'a' y luego 'c')\n")
		fmt.Printf("   o por consola: docker image prune && docker builder prune\n")
	}
	fmt.Println("================================================================================")
}

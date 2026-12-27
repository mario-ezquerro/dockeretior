package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mattn/go-runewidth"
)

type mainMenuItem struct {
	Key   string
	Label string
	Desc  string
}

var mainMenuItems = []mainMenuItem{
	{Key: "1", Label: "Contenedores & Métricas", Desc: "Dashboard split-view en tiempo real (F1-F10)"},
	{Key: "2", Label: "Daemon OpenTelemetry", Desc: "Control systemctl / Prometheus en :8080/metrics"},
	{Key: "3", Label: "AutoDoctor", Desc: "Score de salud, causas raíz y limpieza segura"},
	{Key: "4", Label: "Docker Compose", Desc: "Explorador YAML y mapa topológico ASCII"},
	{Key: "5", Label: "Info Docker Daemon", Desc: "Versión, kernel, recursos e imágenes del host"},
	{Key: "6", Label: "Salir", Desc: "Cerrar Dockeretior (o volver a la shell)"},
}

func renderMainMenuView(
	cursor int,
	ds daemon.Status,
	daemonBusy bool,
	healthReport *autodoctor.HealthReport,
	containerCount int,
	dockerErr error,
	statusMsg string,
	width int,
	height int,
) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}

	// 1. Header
	headerLeft := HeaderTitleStyle.Render(" ⚓ DOCKERETIOR ") +
		lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#0F172A")).Background(lipgloss.Color("#38BDF8")).Render(" v1.4 ")

	var otelBadge string
	if ds.Active && ds.HealthOK {
		otelBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#10B981")).Render(fmt.Sprintf(" ● OTel %s ", ds.ListenAddr))
	} else if ds.Active {
		otelBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F59E0B")).Render(fmt.Sprintf(" ▲ OTel %s ", ds.ListenAddr))
	} else {
		otelBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#94A3B8")).Render(" ■ OTel Off ")
	}

	healthBadge := ""
	if healthReport != nil {
		healthBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8")).Render(fmt.Sprintf(" %s %d/100 ", healthReport.HealthBadge, healthReport.HealthScore))
	}

	headerRight := healthBadge + otelBadge
	pad := width - runewidth.StringWidth(stripANSI(headerLeft)) - runewidth.StringWidth(stripANSI(headerRight))
	headerLine := headerLeft
	if pad > 0 {
		headerLine += strings.Repeat(" ", pad) + headerRight
	} else {
		headerLine += " " + headerRight
	}
	headerLine = padOrTruncate(headerLine, width)

	// 2. Footer & optional status bar
	overhead := 2 // header + footer
	if statusMsg != "" {
		overhead = 3
	}
	availLines := height - overhead
	if availLines < 12 {
		availLines = 12
	}

	// Split layout widths
	rightWidth := 38
	if width >= 110 {
		rightWidth = 44
	} else if width < 85 {
		rightWidth = 34
	}
	leftWidth := width - rightWidth - 2
	if leftWidth < 28 {
		leftWidth = 28
		rightWidth = width - leftWidth - 2
		if rightWidth < 24 {
			rightWidth = 24
		}
	}

	// Left Pane: Interactive main menu box
	var menuLines []string
	if dockerErr != nil {
		menuLines = append(menuLines, lipgloss.NewStyle().Foreground(WarningColor).Render("⚠ Docker offline (Compose y Daemon disponibles)"))
		menuLines = append(menuLines, "")
	} else {
		menuLines = append(menuLines, DimStyle.Render(fmt.Sprintf("Docker conectado • %d contenedor(es) detectados", containerCount)))
		menuLines = append(menuLines, "")
	}

	for i, item := range mainMenuItems {
		keyBadge := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#A5B4FC")).Render("[" + item.Key + "]")
		if i == cursor {
			prefix := SelectedRowStyle.Render("▶ ")
			label := lipgloss.NewStyle().Bold(true).Foreground(TextLight).Background(lipgloss.Color("#1E1B4B")).Render(item.Label)
			menuLines = append(menuLines, prefix+keyBadge+" "+label)
		} else {
			menuLines = append(menuLines, "  "+keyBadge+" "+NormalRowStyle.Render(item.Label))
		}
		if availLines >= 18 {
			menuLines = append(menuLines, "      "+DimStyle.Render(item.Desc))
		}
	}

	leftBox := DrawASCIIBox("MENÚ PRINCIPAL", menuLines, leftWidth, availLines, lipgloss.Color("#38BDF8"), PrimaryColor)
	leftSplit := strings.Split(leftBox, "\n")

	// Right Pane: Quick OpenTelemetry / systemctl Daemon Control box
	activeText := StatusStoppedStyle.Render("■ inactive")
	if ds.Active && ds.HealthOK {
		activeText = StatusRunningStyle.Render("● active (healthy)")
	} else if ds.Active {
		activeText = StatusPausedStyle.Render("▲ " + ds.ActiveState)
	}
	if daemonBusy {
		activeText = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8")).Render("⚡ ejecutando...")
	}

	enabledText := DimStyle.Render("disabled")
	if ds.Enabled {
		enabledText = StatusRunningStyle.Render(ds.EnabledState)
	} else if ds.EnabledState != "" {
		enabledText = DimStyle.Render(ds.EnabledState)
	}

	pidStr := "-"
	if ds.PID > 0 {
		pidStr = fmt.Sprintf("%d", ds.PID)
	}
	addr := ds.ListenAddr
	if addr == "" {
		addr = ":8080"
	}
	metricsURL := ds.MetricsURL
	if metricsURL == "" {
		metricsURL = "http://127.0.0.1:8080/metrics"
	}
	backend := string(ds.Backend)
	if backend == "" {
		backend = "detectando..."
	}

	startStopLabel := "[s] Start daemon"
	if ds.Active {
		startStopLabel = "[s] Stop daemon"
	}
	enableLabel := "[e] Enable (auto)"
	if ds.Enabled {
		enableLabel = "[e] Disable (auto)"
	}

	daemonLines := []string{
		"Modo     : " + NormalRowStyle.Render(backend),
		"Estado   : " + activeText,
		"Arranque : " + enabledText,
		"PID      : " + NormalRowStyle.Render(pidStr),
		"Puerto   : " + NormalRowStyle.Render(addr),
		"Endpoint : " + lipgloss.NewStyle().Foreground(lipgloss.Color("#38BDF8")).Render(metricsURL),
		"Salud    : " + healthCheckText(ds.HealthOK),
		"",
		lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#A5B4FC")).Render("Control rápido (systemctl):"),
		" " + startStopLabel,
		" [r] Restart   " + enableLabel,
		" [i] Install unit",
		" [o] Consola / Logs / /metrics",
	}

	rightBox := DrawASCIIBox("DAEMON OPENTELEMETRY", daemonLines, rightWidth, availLines, lipgloss.Color("#10B981"), lipgloss.Color("#10B981"))
	rightSplit := strings.Split(rightBox, "\n")

	var out []string
	out = append(out, headerLine)
	for i := 0; i < availLines; i++ {
		l := strings.Repeat(" ", leftWidth)
		if i < len(leftSplit) {
			l = padOrTruncate(leftSplit[i], leftWidth)
		}
		r := strings.Repeat(" ", rightWidth)
		if i < len(rightSplit) {
			r = padOrTruncate(rightSplit[i], rightWidth)
		}
		out = append(out, padOrTruncate(l+"  "+r, width))
	}

	if statusMsg != "" {
		out = append(out, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(SuccessColor).Render("⚡ "+statusMsg), width))
	}

	footer := lipgloss.NewStyle().Foreground(MutedColor).Render("[↑/↓+Enter / 1-6: Abrir] [s: Start/Stop] [r: Restart] [e: Enable/Disable] [i: Install] [o: Daemon] [q: Salir]")
	out = append(out, padOrTruncate(footer, width))

	for len(out) < height {
		out = append(out, strings.Repeat(" ", width))
	}
	return strings.Join(out[:height], "\n")
}

func healthCheckText(ok bool) string {
	if ok {
		return StatusRunningStyle.Render("200 OK (/healthz)")
	}
	return DimStyle.Render("sin respuesta")
}

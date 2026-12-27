package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mattn/go-runewidth"
)

func renderDaemonView(
	ds daemon.Status,
	busy bool,
	tab int,
	preview string,
	scroll int,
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

	// 1. Pinned Header
	headerLeft := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#0F172A")).
		Background(lipgloss.Color("#10B981")).
		Padding(0, 1).
		Render("📡 DAEMON OPENTELEMETRY") +
		lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(lipgloss.Color("#047857")).
			Padding(0, 1).
			Render("Prometheus Exporter (sin web)")

	navHint := DimStyle.Render("[f: Refrescar] [Esc/q: Volver]")
	pad := width - runewidth.StringWidth(stripANSI(headerLeft)) - runewidth.StringWidth(stripANSI(navHint))
	headerLine := headerLeft
	if pad > 0 {
		headerLine += strings.Repeat(" ", pad) + navHint
	} else {
		headerLine += " " + navHint
	}
	headerLine = padOrTruncate(headerLine, width)

	// 2. Status Summary Card (6 lines)
	activeStr := StatusStoppedStyle.Render("■ inactive")
	if ds.Active && ds.HealthOK {
		activeStr = StatusRunningStyle.Render("● active (healthy)")
	} else if ds.Active {
		activeStr = StatusPausedStyle.Render("▲ " + ds.ActiveState)
	}
	if busy {
		activeStr = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8")).Render("⚡ ejecutando...")
	}

	enabledStr := DimStyle.Render(ds.EnabledState)
	if ds.Enabled {
		enabledStr = StatusRunningStyle.Render(ds.EnabledState)
	}

	unitStr := ds.UnitPath
	if unitStr == "" {
		unitStr = "-"
	}
	installedLabel := "no instalada"
	if ds.UnitInstalled {
		installedLabel = "instalada"
	}

	pidStr := "-"
	if ds.PID > 0 {
		pidStr = fmt.Sprintf("%d", ds.PID)
	}

	cardLines := []string{
		fmt.Sprintf("Backend : %-18s  Estado  : %s", string(ds.Backend), activeStr),
		fmt.Sprintf("Arranque: %-18s  PID     : %s", enabledStr, pidStr),
		fmt.Sprintf("Unidad  : %s (%s)", unitStr, installedLabel),
		fmt.Sprintf("Endpoint: %s  Healthz : %s", ds.MetricsURL, healthCheckText(ds.HealthOK)),
	}
	statusBox := DrawASCIIBox("ESTADO DEL SERVICIO", cardLines, width, 6, lipgloss.Color("#10B981"), lipgloss.Color("#10B981"))
	statusBoxLines := strings.Split(statusBox, "\n")

	// 3. Action bar
	actionsLine := padOrTruncate(
		lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#A5B4FC")).Render(
			" [s] Start  [x] Stop  [r] Restart  [e] Enable  [d] Disable  [i] Install  [u] Uninstall  [l] Logs/Metrics"),
		width,
	)

	// 4. Bottom footer + optional status message
	var bottomLines []string
	if statusMsg != "" {
		bottomLines = append(bottomLines, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(SuccessColor).Render("⚡ "+statusMsg), width))
	}
	bottomLines = append(bottomLines, padOrTruncate(lipgloss.NewStyle().Foreground(MutedColor).Render("[↑/↓/PgUp/PgDn: Scroll] [Tab/l: Cambiar vista] [f: Refrescar] [Esc/q: Volver]"), width))

	// 5. Scrollable body (Status/Logs vs Metrics Preview)
	bodyTitle := "ESTADO / LOGS DEL DAEMON (journalctl / daemon.log)"
	bodyText := preview
	if tab == 0 && strings.TrimSpace(bodyText) == "" {
		bodyText = ds.RawStatus
		if strings.TrimSpace(bodyText) == "" {
			bodyText = ds.Summary
		}
	}
	if tab == 1 {
		bodyTitle = "VISTA PREVIA EN VIVO (/metrics - Prometheus / OTel)"
		if strings.TrimSpace(bodyText) == "" {
			bodyText = "(Pulsa [l] o [f] con el daemon activo para cargar /metrics)"
		}
	}

	usedHeight := 1 + len(statusBoxLines) + 1 + len(bottomLines)
	bodyHeight := height - usedHeight
	if bodyHeight < 5 {
		bodyHeight = 5
	}
	contentCap := bodyHeight - 2
	if contentCap < 1 {
		contentCap = 1
	}

	rawLines := strings.Split(bodyText, "\n")
	maxScroll := max(0, len(rawLines)-contentCap)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(len(rawLines), scroll+contentCap)
	visible := rawLines[scroll:end]

	bodyBox := DrawASCIIBox(bodyTitle, visible, width, bodyHeight, lipgloss.Color("#38BDF8"), PrimaryColor)
	bodyBoxLines := strings.Split(bodyBox, "\n")

	lines := make([]string, 0, height)
	lines = append(lines, headerLine)
	lines = append(lines, statusBoxLines...)
	lines = append(lines, actionsLine)
	lines = append(lines, bodyBoxLines...)
	lines = append(lines, bottomLines...)

	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines[:height], "\n")
}

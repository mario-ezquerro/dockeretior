package tui

import (
	"fmt"
	"strings"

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

	// 1. Top Norton Commander Bar
	topLeft := " DAEMON OPENTELEMETRY │ Prometheus Exporter (:8080, sin web UI)"
	topRight := "[f: Refrescar] [Esc: Volver] "
	padTop := width - runewidth.StringWidth(topLeft) - runewidth.StringWidth(topRight)
	topText := topLeft
	if padTop > 0 {
		topText += makeSpaces(padTop) + topRight
	} else {
		topText += " " + topRight
	}
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	// 2. Status Summary Card (6 lines)
	activeStr := StatusStoppedStyle.Render("■ inactive")
	if ds.Active && ds.HealthOK {
		activeStr = StatusRunningStyle.Render("● active (healthy)")
	} else if ds.Active {
		activeStr = StatusPausedStyle.Render("▲ " + ds.ActiveState)
	}
	if busy {
		activeStr = ncYellowStyle.Render("⚡ ejecutando...")
	}

	enabledStr := ncDimStyle.Render(ds.EnabledState)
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
		ncWhiteStyle.Render(fmt.Sprintf("Backend : %-18s  Estado  : ", string(ds.Backend))) + activeStr,
		ncWhiteStyle.Render("Arranque: ") + enabledStr + ncWhiteStyle.Render(fmt.Sprintf("    PID : %s", pidStr)),
		ncPlainStyle.Render(fmt.Sprintf("Unidad  : %s (%s)", unitStr, installedLabel)),
		ncPlainStyle.Render(fmt.Sprintf("Endpoint: %s  Healthz : ", ds.MetricsURL)) + healthCheckText(ds.HealthOK),
	}
	statusBox := DrawDoubleBox("ESTADO DEL SERVICIO", cardLines, width, 6, NCYellow, NCBrightCyan, NCBlue)
	statusBoxLines := strings.Split(statusBox, "\n")

	// 3. Action bar on NCBlue
	actionsLine := ncFillSpan(" [s] Start  [x] Stop  [r] Restart  [e] Enable  [d] Disable  [i] Install  [u] Uninstall  [l] Logs/Metrics", width, ncYellowStyle)

	// 4. Bottom status + Norton Commander function bar
	var bottomLines []string
	if statusMsg != "" {
		bottomLines = append(bottomLines, ncFillSpan(" ⚡ "+statusMsg, width, ncStatusBarStyle))
	}
	bottomLines = append(bottomLines, RenderNCFunctionBar([]BottomBarItem{
		{Key: "s", Label: "Start"},
		{Key: "x", Label: "Stop"},
		{Key: "r", Label: "Restart"},
		{Key: "e", Label: "Enable"},
		{Key: "d", Label: "Disable"},
		{Key: "i", Label: "Install"},
		{Key: "l", Label: "Logs/Met"},
		{Key: "f", Label: "Refresh"},
		{Key: "Esc", Label: "Volver"},
	}, width))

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
	visible := make([]string, 0, end-scroll)
	for _, rl := range rawLines[scroll:end] {
		visible = append(visible, ncWhiteStyle.Render(rl))
	}

	bodyBox := DrawDoubleBox(bodyTitle, visible, width, bodyHeight, NCYellow, NCBrightCyan, NCBlue)
	bodyBoxLines := strings.Split(bodyBox, "\n")

	lines := make([]string, 0, height)
	lines = append(lines, headerLine)
	lines = append(lines, statusBoxLines...)
	lines = append(lines, actionsLine)
	lines = append(lines, bodyBoxLines...)
	lines = append(lines, bottomLines...)

	blank := ncFillSpan("", width, ncPlainStyle)
	for len(lines) < height {
		lines = append(lines, blank)
	}
	return strings.Join(lines[:height], "\n")
}

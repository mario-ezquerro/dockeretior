package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mario-ezquerro/dockeretior/internal/vtscreen"
	"github.com/mattn/go-runewidth"
)

type mainMenuItem struct {
	FKey  string
	Key   string
	Label string
}

func mainMenuItemsForMode(supervisorMode bool) []mainMenuItem {
	items := []mainMenuItem{
		{FKey: "F1", Key: "?", Label: "Ayuda & Atajos de Teclado"},
		{FKey: "F2", Key: "1", Label: "Contenedores & Métricas"},
		{FKey: "F3", Key: "n", Label: "Notepad - Editor de Ficheros"},
		{FKey: "F4", Key: "o", Label: "Daemon OpenTelemetry (:8080)"},
		{FKey: "F5", Key: "a", Label: "AutoDoctor - Diagnóstico"},
		{FKey: "F6", Key: "c", Label: "Docker Compose & Topología"},
		{FKey: "F7", Key: "d", Label: "Info Docker Daemon & Host"},
		{FKey: "F8", Key: "w", Label: "Análisis de Red (Conexiones)"},
	}
	if supervisorMode {
		items = append(items,
			mainMenuItem{FKey: "F9", Key: "x", Label: "Salir y Quitar Residente"},
			mainMenuItem{FKey: "F10", Key: "Esc", Label: "Ocultar (Seguir Residente)"},
		)
	} else {
		items = append(items, mainMenuItem{FKey: "Esc", Key: "F10", Label: "Salir"})
	}
	return items
}

func renderMainMenuView(
	cursor int,
	ds daemon.Status,
	daemonBusy bool,
	healthReport *autodoctor.HealthReport,
	containerCount int,
	dockerErr error,
	statusMsg string,
	supervisorMode bool,
	bg *vtscreen.Snapshot,
	width int,
	height int,
) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}

	items := mainMenuItemsForMode(supervisorMode)
	if cursor >= len(items) {
		cursor = len(items) - 1
	}
	if cursor < 0 {
		cursor = 0
	}

	// Build centered floating blue popup box
	addr := ds.ListenAddr
	if addr == "" {
		addr = ":8080"
	}
	boxW := min(54, width-4)
	if boxW < 38 {
		boxW = 38
	}
	innerW := boxW - 4

	fKeyStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCBlue)
	labelStyle := lipgloss.NewStyle().Foreground(NCWhite).Background(NCBlue)
	hintStyle := lipgloss.NewStyle().Foreground(NCGray).Background(NCBlue)

	boxLines := make([]string, 0, len(items)+3)
	for i, item := range items {
		fCol := fmt.Sprintf("%-3s", item.FKey)
		hCol := fmt.Sprintf("[%s]", item.Key)
		itemLabel := item.Label
		if i == 3 && addr != ":8080" {
			itemLabel = fmt.Sprintf("Daemon OpenTelemetry (%s)", addr)
		}
		lblAvail := innerW - 3 - 2 - runewidth.StringWidth(hCol) - 2
		if lblAvail < 12 {
			lblAvail = 12
		}
		lbl := truncateString(itemLabel, lblAvail)
		padMid := lblAvail - runewidth.StringWidth(lbl)
		if padMid < 0 {
			padMid = 0
		}

		if i == cursor {
			plain := fmt.Sprintf("▶%s %s%s %s", fCol, lbl, makeSpaces(padMid), hCol)
			boxLines = append(boxLines, ncFillSpan(plain, innerW, ncSelectedBarStyle))
		} else {
			line := ncPlainStyle.Render(" ") +
				fKeyStyle.Render(fCol) +
				ncPlainStyle.Render(" ") +
				labelStyle.Render(lbl+makeSpaces(padMid)+" ") +
				hintStyle.Render(hCol)
			boxLines = append(boxLines, padOrTruncateBg(line, innerW, NCBlue))
		}
	}

	// Divider + compact live telemetry / Docker / health summary
	boxLines = append(boxLines, ncDividerSentinel)

	daemonState := "■ off"
	stateStyle := ncRedStyle
	if daemonBusy {
		daemonState = "⚡ ..."
		stateStyle = ncYellowStyle
	} else if ds.Active && ds.HealthOK {
		daemonState = "● active"
		stateStyle = ncGreenStyle
	} else if ds.Active {
		daemonState = "▲ " + ds.ActiveState
		stateStyle = ncYellowStyle
	} else if ds.PortOccupied {
		daemonState = "▲ ocupado"
		stateStyle = ncYellowStyle
	}

	var extra string
	if ds.PortOccupied && ds.SuggestedAddr != "" {
		extra = fmt.Sprintf(" (libre %s)", ds.SuggestedAddr)
	} else if bg != nil {
		// In overlay mode (no top bar), show Docker count & health score inside the floating box.
		dockInfo := fmt.Sprintf(" │ %dc", containerCount)
		if dockerErr != nil {
			dockInfo = " │ offline"
		}
		healthInfo := ""
		if healthReport != nil {
			healthInfo = fmt.Sprintf(" │ %d/100", healthReport.HealthScore)
		}
		extra = dockInfo + healthInfo
	} else {
		enLabel := "disabled"
		if ds.Enabled {
			enLabel = "enabled"
		}
		pidStr := "-"
		if ds.PID > 0 {
			pidStr = fmt.Sprintf("%d", ds.PID)
		}
		extra = fmt.Sprintf(" (%s) PID %s", enLabel, pidStr)
	}
	if ds.Active && (ds.AuthEnabled || ds.TLSEnabled) {
		badge := ""
		switch {
		case ds.AuthEnabled && ds.TLSEnabled:
			badge = " [Auth+TLS]"
		case ds.AuthEnabled:
			badge = " [Auth]"
		case ds.TLSEnabled:
			badge = " [TLS]"
		}
		baseW := runewidth.StringWidth("OTel " + addr + " " + daemonState + extra)
		if baseW+runewidth.StringWidth(badge) <= innerW {
			extra += badge
		}
	}
	daemonLine1 := ncPlainStyle.Render("OTel "+addr+" ") +
		stateStyle.Render(daemonState) +
		ncDimStyle.Render(extra)
	boxLines = append(boxLines, padOrTruncateBg(daemonLine1, innerW, NCBlue))

	daemonToggle := "Start"
	if ds.Active {
		daemonToggle = "Stop"
	}
	daemonLine2 := fKeyStyle.Render("[s]") + labelStyle.Render(daemonToggle+" ") +
		fKeyStyle.Render("[r]") + labelStyle.Render("Rest ") +
		fKeyStyle.Render("[e]") + labelStyle.Render("Enab ") +
		fKeyStyle.Render("[p]") + labelStyle.Render("Puerto ") +
		fKeyStyle.Render("[i]") + labelStyle.Render("Inst")
	boxLines = append(boxLines, padOrTruncateBg(daemonLine2, innerW, NCBlue))

	popupRaw := DrawDoubleBox("DOCKERETIOR v1.7.3", boxLines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)
	popupLines := strings.Split(popupRaw, "\n")

	// Status/hint line + classic bottom function-key strip
	hintText := " ↑↓-Mover  Enter/F1-F8-Elegir  s/r/e/p/i-Daemon  Esc-Salir  Ctrl+Q-Cerrar"
	if supervisorMode {
		hintText = " ↑↓-Mover  Enter/F1-F8  F9/x/Ctrl+Q-Quitar  Esc/F10-Ocultar (residente)"
	}
	if statusMsg != "" {
		hintText = " ⚡ " + statusMsg
	}
	statusLine := ncFillSpan(hintText, width, ncStatusBarStyle)

	fnItems := []BottomBarItem{
		{Key: "F1", Label: "Ayuda"},
		{Key: "F2", Label: "Conten"},
		{Key: "F3", Label: "Notepad"},
		{Key: "F4", Label: "Daemon"},
		{Key: "F5", Label: "Doctor"},
		{Key: "F6", Label: "Compose"},
		{Key: "F7", Label: "Info"},
		{Key: "F8", Label: "Red"},
	}
	if supervisorMode {
		fnItems = append(fnItems,
			BottomBarItem{Key: "F9", Label: "Quitar"},
			BottomBarItem{Key: "F10", Label: "Ocultar"},
		)
	} else {
		fnItems = append(fnItems, BottomBarItem{Key: "F10", Label: "Salir"})
	}
	fnBar := RenderNCFunctionBar(fnItems, width)

	// Mode A: Transparent overlay directly over the live shell snapshot (rows 0..height-3).
	if bg != nil {
		canvasH := height - 2
		if canvasH < 10 {
			canvasH = 10
		}
		leftMargin := (width - boxW) / 2
		if leftMargin < 0 {
			leftMargin = 0
		}
		topMargin := (canvasH - len(popupLines)) / 2
		if topMargin < 0 {
			topMargin = 0
		}

		out := make([]string, 0, height)
		for y := 0; y < canvasH; y++ {
			pIdx := y - topMargin
			if pIdx < 0 || pIdx >= len(popupLines) {
				out = append(out, bg.RenderRange(y, 0, width))
				continue
			}
			left := bg.RenderRange(y, 0, leftMargin)
			right := bg.RenderRange(y, leftMargin+boxW, width)
			out = append(out, left+popupLines[pIdx]+right)
		}
		out = append(out, statusLine, fnBar)
		for len(out) < height {
			out = append(out, strings.Repeat(" ", width))
		}
		return strings.Join(out[:height], "\n")
	}

	// Mode B: Direct standalone TUI mode (no underlying shell snapshot).
	otelShort := "Off"
	if daemonBusy {
		otelShort = "Busy"
	} else if ds.Active && ds.HealthOK {
		otelShort = "ON"
	} else if ds.Active {
		otelShort = ds.ActiveState
	} else if ds.PortOccupied {
		otelShort = "OCUPADO"
	}
	dockerPart := fmt.Sprintf("Docker: %d cont.", containerCount)
	if dockerErr != nil {
		dockerPart = "Docker: offline"
	}
	healthPart := ""
	if healthReport != nil {
		healthPart = fmt.Sprintf(" │ Salud: %d/100", healthReport.HealthScore)
	}
	topText := fmt.Sprintf(" DOCKERETIOR v1.7.3 │ %s │ OTel %s %s%s ", dockerPart, addr, otelShort, healthPart)
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	bodyHeight := height - 3 // header(1) + status(1) + fnBar(1)
	if bodyHeight < 10 {
		bodyHeight = 10
	}
	blackBg := lipgloss.NewStyle().Background(NCBlack)
	shadowStyle := lipgloss.NewStyle().Foreground(NCGray).Background(NCDarkBlue)

	useShadow := width >= boxW+4 && bodyHeight >= len(popupLines)+2
	totalVisualW := boxW
	totalVisualH := len(popupLines)
	if useShadow {
		totalVisualW += 2
		totalVisualH++
	}
	leftMargin := (width - totalVisualW) / 2
	if leftMargin < 0 {
		leftMargin = 0
	}
	topMargin := (bodyHeight - totalVisualH) / 2
	if topMargin < 0 {
		topMargin = 0
	}

	bodyOut := make([]string, 0, bodyHeight)
	blankRow := blackBg.Render(makeSpaces(width))
	for i := 0; i < topMargin && len(bodyOut) < bodyHeight; i++ {
		bodyOut = append(bodyOut, blankRow)
	}
	for i, pl := range popupLines {
		if len(bodyOut) >= bodyHeight {
			break
		}
		row := blackBg.Render(makeSpaces(leftMargin)) + pl
		rightUsed := leftMargin + boxW
		if useShadow && i >= 1 {
			row += shadowStyle.Render("  ")
			rightUsed += 2
		}
		if rightUsed < width {
			row += blackBg.Render(makeSpaces(width - rightUsed))
		}
		bodyOut = append(bodyOut, row)
	}
	if useShadow && len(bodyOut) < bodyHeight {
		sRow := blackBg.Render(makeSpaces(leftMargin+2)) +
			shadowStyle.Render(makeSpaces(boxW))
		used := leftMargin + 2 + boxW
		if used < width {
			sRow += blackBg.Render(makeSpaces(width - used))
		}
		bodyOut = append(bodyOut, sRow)
	}
	for len(bodyOut) < bodyHeight {
		bodyOut = append(bodyOut, blankRow)
	}

	out := make([]string, 0, height)
	out = append(out, headerLine)
	out = append(out, bodyOut[:bodyHeight]...)
	out = append(out, statusLine, fnBar)
	for len(out) < height {
		out = append(out, blankRow)
	}
	return strings.Join(out[:height], "\n")
}

func healthCheckText(ok bool) string {
	if ok {
		return StatusRunningStyle.Render("200 OK (/healthz)")
	}
	return ncDimStyle.Render("sin respuesta")
}

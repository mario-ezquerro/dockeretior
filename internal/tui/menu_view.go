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
	FKey  string
	Key   string
	Label string
}

var mainMenuItems = []mainMenuItem{
	{FKey: "F1", Key: "?", Label: "Ayuda & Atajos de Teclado"},
	{FKey: "F2", Key: "1", Label: "Contenedores & Métricas"},
	{FKey: "F3", Key: "n", Label: "Notepad - Editor de Ficheros"},
	{FKey: "F4", Key: "o", Label: "Daemon OpenTelemetry (:8080)"},
	{FKey: "F5", Key: "a", Label: "AutoDoctor - Diagnóstico"},
	{FKey: "F6", Key: "c", Label: "Docker Compose & Topología"},
	{FKey: "F7", Key: "d", Label: "Info Docker Daemon & Host"},
	{FKey: "Esc", Key: "F10", Label: "Salir / Volver a la Shell"},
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

	// 1. Top Norton Commander / SideKick status bar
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
	addr := ds.ListenAddr
	if addr == "" {
		addr = ":8080"
	}
	dockerPart := fmt.Sprintf("Docker: %d cont.", containerCount)
	if dockerErr != nil {
		dockerPart = "Docker: offline"
	}
	healthPart := ""
	if healthReport != nil {
		healthPart = fmt.Sprintf(" │ Salud: %d/100", healthReport.HealthScore)
	}
	topText := fmt.Sprintf(" DOCKERETIOR v1.5 │ %s │ OTel %s %s%s ", dockerPart, addr, otelShort, healthPart)
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	// 2. Centered SideKick popup box inside black backdrop
	boxW := min(54, width-4)
	if boxW < 38 {
		boxW = 38
	}
	innerW := boxW - 4

	fKeyStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCBlue)
	labelStyle := lipgloss.NewStyle().Foreground(NCWhite).Background(NCBlue)
	hintStyle := lipgloss.NewStyle().Foreground(NCGray).Background(NCBlue)

	boxLines := make([]string, 0, len(mainMenuItems)+3)
	for i, item := range mainMenuItems {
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

	// Horizontal divider + compact live OTel daemon summary & shortcuts
	boxLines = append(boxLines, ncDividerSentinel)

	daemonState := "■ inactive"
	stateStyle := ncRedStyle
	if daemonBusy {
		daemonState = "⚡ ejecutando..."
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
	extra := ""
	if ds.PortOccupied && ds.SuggestedAddr != "" {
		extra = fmt.Sprintf(" (libre %s)", ds.SuggestedAddr)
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

	popupRaw := DrawDoubleBox("DOCKERETIOR v1.5", boxLines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)
	popupLines := strings.Split(popupRaw, "\n")

	// Render centered on NCBlack backdrop with optional subtle drop shadow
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

	// 3. Status/hint bar (NCBlue) + Norton Commander Function-Key Bar
	hintText := " ↑↓-Mover  Enter/F1-F7-Elegir  s/r/e/p/i-Daemon  Esc-Salir  Ctrl+Q-Cerrar"
	if statusMsg != "" {
		hintText = " ⚡ " + statusMsg
	}
	statusLine := ncFillSpan(hintText, width, ncStatusBarStyle)

	fnBar := RenderNCFunctionBar([]BottomBarItem{
		{Key: "F1", Label: "Ayuda"},
		{Key: "F2", Label: "Conten"},
		{Key: "F3", Label: "Notepad"},
		{Key: "F4", Label: "Daemon"},
		{Key: "F5", Label: "Doctor"},
		{Key: "F6", Label: "Compose"},
		{Key: "F7", Label: "Info"},
		{Key: "F10", Label: "Salir"},
	}, width)

	out := make([]string, 0, height)
	out = append(out, headerLine)
	out = append(out, bodyOut[:bodyHeight]...)
	out = append(out, statusLine)
	out = append(out, fnBar)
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

package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/docker/docker/api/types"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/vtscreen"
	"github.com/mattn/go-runewidth"
)

// renderContainersDashboard renders the classic split-screen view:
// container list on the left and 4 metric panels on the right, all on NCBlue.
func renderContainersDashboard(
	containers []types.Container,
	cursor int,
	currentMetrics *docker.ContainerMetrics,
	healthReport *autodoctor.HealthReport,
	filterRunningOnly bool,
	statusMsg string,
	confirmDelete bool,
	showHelp bool,
	width int,
	height int,
) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}

	// Calculate widths for split layout: leftWidth + 2 (sep) + rightWidth == width
	rightWidth := 38
	if width >= 120 {
		rightWidth = 46
	} else if width < 85 {
		rightWidth = 34
	}
	leftWidth := width - rightWidth - 2
	if leftWidth < 28 {
		leftWidth = 28
		rightWidth = width - leftWidth - 2
		if rightWidth < 20 {
			rightWidth = 20
		}
	}

	// 1. Top Status Bar
	runningCount := 0
	stoppedCount := 0
	for _, c := range containers {
		if strings.ToLower(c.State) == "running" {
			runningCount++
		} else {
			stoppedCount++
		}
	}

	filterTag := "[ACTIVOS]"
	if !filterRunningOnly {
		filterTag = "[TODOS]"
	}
	countStr := fmt.Sprintf("%d activos", runningCount)
	if !filterRunningOnly {
		countStr = fmt.Sprintf("%d activos, %d det.", runningCount, stoppedCount)
	}
	healthPart := ""
	if healthReport != nil {
		healthPart = fmt.Sprintf(" │ Salud %d/100 [a]", healthReport.HealthScore)
	}
	topLeft := fmt.Sprintf(" DOCKERETIOR %s │ %s", filterTag, countStr)
	topRight := fmt.Sprintf("[w:Red] [n:Notepad] [Esc:Menú]%s ", healthPart)
	padTop := width - runewidth.StringWidth(topLeft) - runewidth.StringWidth(topRight)
	topText := topLeft
	if padTop > 0 {
		topText += makeSpaces(padTop) + topRight
	} else {
		topText += " " + topRight
	}
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	isSelectedRun := isRunning(containers, cursor)
	isSelectedPau := isPaused(containers, cursor)
	bottomBar := RenderBottomBar(filterRunningOnly, isSelectedRun, isSelectedPau, width)

	// Centered Help Modal
	if showHelp {
		modal := RenderHelpModal(width)
		return fitModalFrameBg(headerLine, modal, bottomBar, width, height, NCBlue)
	}

	// Centered Delete Confirmation Modal (DOS Red)
	if confirmDelete && len(containers) > 0 && cursor < len(containers) {
		c := containers[cursor]
		name := getContainerName(c)
		modalWidth := max(40, min(64, width-6))
		deleteModal := RenderDeleteConfirmModal(name, c.ID, modalWidth)
		return fitModalFrameBg(headerLine, deleteModal, bottomBar, width, height, NCBlue)
	}

	// Calculate vertical budget
	overhead := 2 // header + bottom bar
	if statusMsg != "" {
		overhead = 3 // + status bar
	}
	availLines := height - overhead
	if availLines < 12 {
		availLines = 12
	}

	// 2. Right Pane: 4 ASCII Windows filling availLines exactly
	rightPaneRaw := RenderRightPane(currentMetrics, rightWidth, availLines)
	rightLines := strings.Split(rightPaneRaw, "\n")
	for i, rl := range rightLines {
		rightLines[i] = padOrTruncateBg(rl, rightWidth, NCBlue)
	}

	// 3. Left Pane: Table of Containers filling availLines exactly
	leftLines := renderContainersTableLines(containers, cursor, leftWidth, availLines)
	blankLeft := lipgloss.NewStyle().Background(NCBlue).Render(makeSpaces(leftWidth))
	blankRight := lipgloss.NewStyle().Background(NCBlue).Render(makeSpaces(rightWidth))
	sep := lipgloss.NewStyle().Foreground(NCBrightCyan).Background(NCBlue).Render("  ")

	for len(leftLines) < availLines {
		leftLines = append(leftLines, blankLeft)
	}
	if len(leftLines) > availLines {
		leftLines = leftLines[:availLines]
	}
	for len(rightLines) < availLines {
		rightLines = append(rightLines, blankRight)
	}
	if len(rightLines) > availLines {
		rightLines = rightLines[:availLines]
	}

	// 4. Combine Left and Right Panes line-by-line on NCBlue
	splitLines := make([]string, 0, availLines)
	for i := 0; i < availLines; i++ {
		combined := leftLines[i] + sep + rightLines[i]
		splitLines = append(splitLines, padOrTruncateBg(combined, width, NCBlue))
	}
	splitView := strings.Join(splitLines, "\n")

	// 5. Status Bar
	statusLine := ""
	if statusMsg != "" {
		statusLine = ncFillSpan(" ⚡ "+statusMsg, width, ncStatusBarStyle) + "\n"
	}

	return headerLine + "\n" + splitView + "\n" + statusLine + bottomBar
}

// fitModalFrame centers a modal horizontally and vertically between header and bottomBar.
func fitModalFrame(headerLine, modal, bottomBar string, width, height int) string {
	return fitModalFrameBg(headerLine, modal, bottomBar, width, height, NCBlack)
}

// fitModalFrameBg centers a modal both horizontally and vertically on bg background.
func fitModalFrameBg(headerLine, modal, bottomBar string, width, height int, bg lipgloss.Color) string {
	bodyBudget := height - 2
	if bodyBudget < 1 {
		bodyBudget = 1
	}

	bgStyle := lipgloss.NewStyle().Background(bg)
	blankRow := bgStyle.Render(makeSpaces(width))

	modalLines := strings.Split(modal, "\n")
	lines := make([]string, 0, height)
	lines = append(lines, padOrTruncateBg(headerLine, width, NCCyan))

	if len(modalLines) < bodyBudget {
		topPad := (bodyBudget - len(modalLines)) / 2
		for i := 0; i < topPad; i++ {
			lines = append(lines, blankRow)
		}
	}
	for _, ml := range modalLines {
		if len(lines) >= height-1 {
			break
		}
		visW := visibleWidth(ml)
		leftPad := 0
		if visW < width {
			leftPad = (width - visW) / 2
		}
		centered := bgStyle.Render(makeSpaces(leftPad)) + ml
		lines = append(lines, padOrTruncateBg(centered, width, bg))
	}
	for len(lines) < height-1 {
		lines = append(lines, blankRow)
	}
	lines = append(lines, padOrTruncateBg(bottomBar, width, NCBlack))

	return strings.Join(lines[:height], "\n")
}

// fitModalFrameOverlay centers modal directly over a live shell snapshot (rows 0..height-2),
// placing bottomBar on the last row. Falls back to fitModalFrameBg when bg is nil.
func fitModalFrameOverlay(modal, bottomBar string, bg *vtscreen.Snapshot, width, height int) string {
	if bg == nil {
		hdr := ncFillSpan(" DOCKERETIOR v1.7.3 ", width, ncTopBarStyle)
		return fitModalFrameBg(hdr, modal, bottomBar, width, height, NCBlack)
	}
	canvasH := height - 1
	if canvasH < 1 {
		canvasH = 1
	}
	modalLines := strings.Split(modal, "\n")
	topMargin := (canvasH - len(modalLines)) / 2
	if topMargin < 0 {
		topMargin = 0
	}

	out := make([]string, 0, height)
	for y := 0; y < canvasH; y++ {
		mIdx := y - topMargin
		if mIdx < 0 || mIdx >= len(modalLines) {
			out = append(out, bg.RenderRange(y, 0, width))
			continue
		}
		ml := modalLines[mIdx]
		visW := visibleWidth(ml)
		leftPad := 0
		if visW < width {
			leftPad = (width - visW) / 2
		}
		if visW >= width {
			out = append(out, padOrTruncateBg(ml, width, NCBlue))
			continue
		}
		left := bg.RenderRange(y, 0, leftPad)
		right := bg.RenderRange(y, leftPad+visW, width)
		out = append(out, left+ml+right)
	}
	out = append(out, padOrTruncateBg(bottomBar, width, NCBlack))
	return strings.Join(out[:height], "\n")
}

func renderContainersTableLines(containers []types.Container, cursor int, width int, targetLines int) []string {
	var lines []string
	bgSpace := lipgloss.NewStyle().Background(NCBlue)

	// Column widths
	colID := 12
	colStatus := 11 // "● Up 45m"
	colPorts := 11
	if width < 45 {
		colPorts = 8
	}
	avail := width - colID - colStatus - colPorts - 6
	if avail < 8 {
		avail = 8
	}
	colName := avail / 2
	colImage := avail - colName

	// Header
	headerStr := fmt.Sprintf("  %-*s %-*s %-*s %-*s %-*s",
		colID, "ID",
		colName, "NOMBRE",
		colImage, "IMAGEN",
		colStatus, "ESTADO",
		colPorts, "PUERTOS",
	)
	lines = append(lines, ncFillSpan(headerStr, width, ncYellowStyle))
	lines = append(lines, padOrTruncateBg(ncPlainStyle.Render(strings.Repeat("─", width)), width, NCBlue))

	if len(containers) == 0 {
		lines = append(lines, padOrTruncateBg(ncWhiteStyle.Render("  No hay contenedores en ejecución."), width, NCBlue))
		lines = append(lines, padOrTruncateBg(ncDimStyle.Render("  Pulsa [F2] para ver todos."), width, NCBlue))
		blank := bgSpace.Render(makeSpaces(width))
		for len(lines) < targetLines {
			lines = append(lines, blank)
		}
		return lines
	}

	maxRows := targetLines - 2
	if maxRows < 1 {
		maxRows = 1
	}

	startIdx := 0
	if cursor >= maxRows {
		startIdx = cursor - maxRows + 1
	}
	endIdx := startIdx + maxRows
	if endIdx > len(containers) {
		endIdx = len(containers)
	}

	for i := startIdx; i < endIdx; i++ {
		c := containers[i]
		id := c.ID
		if len(id) > colID {
			id = id[:colID]
		}

		name := truncateString(getContainerName(c), colName)
		image := truncateString(c.Image, colImage)

		stateLower := strings.ToLower(c.State)
		statusDot := "■"
		statusColor := NCRed
		if strings.HasPrefix(stateLower, "running") {
			statusDot = "●"
			statusColor = NCGreen
		} else if strings.HasPrefix(stateLower, "paused") {
			statusDot = "▲"
			statusColor = NCYellow
		}

		statusText := truncateString(c.Status, colStatus-3)

		// Deduplicate published ports (IPv4 + IPv6 bindings)
		var ports []string
		seenPorts := make(map[string]struct{})
		for _, p := range c.Ports {
			if p.PublicPort > 0 {
				entry := fmt.Sprintf("%d->%d", p.PublicPort, p.PrivatePort)
				if _, exists := seenPorts[entry]; !exists {
					seenPorts[entry] = struct{}{}
					ports = append(ports, entry)
				}
			}
		}
		portsStr := strings.Join(ports, ",")
		if portsStr == "" {
			portsStr = "-"
		}
		portsStr = truncateString(portsStr, colPorts)

		if cursor == i {
			plainRow := fmt.Sprintf("▶ %-*s %-*s %-*s %s %-*s %-*s",
				colID, id,
				colName, name,
				colImage, image,
				statusDot, colStatus-2, statusText,
				colPorts, portsStr,
			)
			lines = append(lines, ncFillSpan(plainRow, width, ncSelectedBarStyle))
		} else {
			dotRendered := lipgloss.NewStyle().Foreground(statusColor).Background(NCBlue).Render(statusDot)
			row := ncWhiteStyle.Render(fmt.Sprintf("  %-*s %-*s %-*s ", colID, id, colName, name, colImage, image)) +
				dotRendered +
				ncPlainStyle.Render(fmt.Sprintf(" %-*s %-*s", colStatus-2, statusText, colPorts, portsStr))
			lines = append(lines, padOrTruncateBg(row, width, NCBlue))
		}
	}

	blank := bgSpace.Render(makeSpaces(width))
	for len(lines) < targetLines {
		lines = append(lines, blank)
	}

	return lines
}

func padOrTruncate(s string, targetLen int) string {
	visLen := runewidth.StringWidth(stripANSI(s))
	if visLen > targetLen {
		return truncateANSI(s, targetLen)
	}
	if visLen < targetLen {
		return s + strings.Repeat(" ", targetLen-visLen)
	}
	return s
}

func truncateString(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxLen {
		return s
	}
	if maxLen <= 2 {
		return strings.Repeat(".", maxLen)
	}
	var sb strings.Builder
	cur := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if cur+rw > maxLen-2 {
			break
		}
		sb.WriteRune(r)
		cur += rw
	}
	sb.WriteString("..")
	return sb.String()
}

func getContainerName(c types.Container) string {
	name := "unnamed"
	if len(c.Names) > 0 {
		name = strings.TrimPrefix(c.Names[0], "/")
	}
	return name
}

func isRunning(containers []types.Container, cursor int) bool {
	if len(containers) > 0 && cursor >= 0 && cursor < len(containers) {
		return strings.ToLower(containers[cursor].State) == "running"
	}
	return false
}

func isPaused(containers []types.Container, cursor int) bool {
	if len(containers) > 0 && cursor >= 0 && cursor < len(containers) {
		return strings.ToLower(containers[cursor].State) == "paused"
	}
	return false
}

func formatInspectJSON(data types.ContainerJSON) string {
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Sprintf("Error formateando JSON: %v", err)
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) > 500 {
		return strings.Join(lines[:500], "\n") + fmt.Sprintf("\n... (%d líneas adicionales)", len(lines)-500)
	}
	return string(b)
}

func renderInspectView(jsonText string, scroll int, width int, height int) string {
	if width < 50 {
		width = 80
	}
	if height < 10 {
		height = 24
	}

	header := ncFillSpan(" INSPECCIÓN DETALLADA DEL CONTENEDOR (JSON) ", width, ncTopBarStyle)
	allLines := strings.Split(jsonText, "\n")
	boxHeight := height - 2 // header + box + footer
	if boxHeight < 5 {
		boxHeight = 5
	}
	contentCapacity := boxHeight - 2
	maxScroll := max(0, len(allLines)-contentCapacity)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(len(allLines), scroll+contentCapacity)
	visible := make([]string, 0, end-scroll)
	for _, l := range allLines[scroll:end] {
		visible = append(visible, ncWhiteStyle.Render(l))
	}

	box := DrawDoubleBox("INSPECT JSON", visible, width, boxHeight, NCYellow, NCBrightCyan, NCBlue)
	footer := RenderNCFunctionBar([]BottomBarItem{
		{Key: "↑↓", Label: "Scroll"},
		{Key: "PgUp/Dn", Label: "Página"},
		{Key: "Esc/q", Label: "Volver"},
	}, width)
	return header + "\n" + box + "\n" + footer
}

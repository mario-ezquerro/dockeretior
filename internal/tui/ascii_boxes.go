package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mattn/go-runewidth"
)

// ncDividerSentinel emits a horizontal divider line (╟───...───╢) inside DrawDoubleBox.
const ncDividerSentinel = "\x00NC_DIVIDER"

func visibleWidth(s string) int {
	return runewidth.StringWidth(stripANSI(s))
}

func makeSpaces(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat(" ", n)
}

// DrawASCIIBox creates a single-line framed window filled with NCBlue background.
func DrawASCIIBox(title string, lines []string, width int, targetHeight int, titleColor lipgloss.Color, borderColor lipgloss.Color) string {
	if width < 25 {
		width = 25
	}

	bg := NCBlue
	borderStyle := lipgloss.NewStyle().Foreground(borderColor).Background(bg)
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(titleColor).Background(bg)
	bgSpace := lipgloss.NewStyle().Background(bg)

	// Top line: ┌─ TITLE ──────────────────────┐
	titleRendered := bgSpace.Render(" ") + titleStyle.Render(title) + bgSpace.Render(" ")
	titleVisibleLen := runewidth.StringWidth(title) + 2

	dashesNeeded := width - 3 - titleVisibleLen
	if dashesNeeded < 1 {
		dashesNeeded = 1
	}

	topLine := borderStyle.Render("┌─") + titleRendered + borderStyle.Render(strings.Repeat("─", dashesNeeded)+"┐")

	// Middle lines: │ content │
	contentWidth := width - 4
	middleLines := make([]string, 0, max(len(lines), targetHeight))
	for _, l := range lines {
		plainLen := visibleWidth(l)
		if plainLen > contentWidth {
			l = truncateANSI(l, contentWidth)
			plainLen = visibleWidth(l)
		}
		pad := contentWidth - plainLen
		if pad < 0 {
			pad = 0
		}
		middleLines = append(middleLines, borderStyle.Render("│ ")+l+bgSpace.Render(makeSpaces(pad))+borderStyle.Render(" │"))
	}

	// Pad or truncate to targetHeight (topLine is 1 line, bottomLine is 1 line)
	if targetHeight > 2 {
		capacity := targetHeight - 2
		emptyRow := borderStyle.Render("│ ") + bgSpace.Render(makeSpaces(contentWidth)) + borderStyle.Render(" │")
		for len(middleLines) < capacity {
			middleLines = append(middleLines, emptyRow)
		}
		if len(middleLines) > capacity {
			middleLines = middleLines[:capacity]
		}
	}

	bottomLine := borderStyle.Render("└" + strings.Repeat("─", width-2) + "┘")
	return topLine + "\n" + strings.Join(middleLines, "\n") + "\n" + bottomLine
}

// DrawDoubleBox renders a classic double-border floating window.
// Any line equal to ncDividerSentinel renders a horizontal divider (╟───...───╢).
func DrawDoubleBox(title string, lines []string, width int, targetHeight int, titleColor, borderColor, bgColor lipgloss.Color) string {
	if width < 10 {
		width = 10
	}

	borderStyle := lipgloss.NewStyle().Foreground(borderColor).Background(bgColor)
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(titleColor).Background(bgColor)
	bgSpace := lipgloss.NewStyle().Background(bgColor)

	innerWidth := width - 2 // between ║ and ║
	contentWidth := width - 4
	if contentWidth < 1 {
		contentWidth = 1
	}

	// Top border with centered title: ╔═══ TITLE ═══╗
	var topLine string
	if title == "" {
		topLine = borderStyle.Render("╔" + strings.Repeat("═", innerWidth) + "╗")
	} else {
		maxTitle := innerWidth - 4
		if maxTitle < 1 {
			maxTitle = 1
		}
		dispTitle := truncateString(title, maxTitle)
		titleVis := runewidth.StringWidth(dispTitle) + 2 // surrounding spaces
		totalFill := innerWidth - titleVis
		if totalFill < 0 {
			totalFill = 0
		}
		leftFill := totalFill / 2
		rightFill := totalFill - leftFill
		topLine = borderStyle.Render("╔"+strings.Repeat("═", leftFill)) +
			bgSpace.Render(" ") + titleStyle.Render(dispTitle) + bgSpace.Render(" ") +
			borderStyle.Render(strings.Repeat("═", rightFill)+"╗")
	}

	middleLines := make([]string, 0, max(len(lines), targetHeight))
	dividerRow := borderStyle.Render("╟" + strings.Repeat("─", innerWidth) + "╢")
	for _, l := range lines {
		if l == ncDividerSentinel {
			middleLines = append(middleLines, dividerRow)
			continue
		}
		plainLen := visibleWidth(l)
		if plainLen > contentWidth {
			l = truncateANSI(l, contentWidth)
			plainLen = visibleWidth(l)
		}
		pad := contentWidth - plainLen
		if pad < 0 {
			pad = 0
		}
		middleLines = append(middleLines, borderStyle.Render("║ ")+l+bgSpace.Render(makeSpaces(pad))+borderStyle.Render(" ║"))
	}

	if targetHeight > 2 {
		capacity := targetHeight - 2
		emptyRow := borderStyle.Render("║ ") + bgSpace.Render(makeSpaces(contentWidth)) + borderStyle.Render(" ║")
		for len(middleLines) < capacity {
			middleLines = append(middleLines, emptyRow)
		}
		if len(middleLines) > capacity {
			middleLines = middleLines[:capacity]
		}
	}

	bottomLine := borderStyle.Render("╚" + strings.Repeat("═", innerWidth) + "╝")
	return topLine + "\n" + strings.Join(middleLines, "\n") + "\n" + bottomLine
}

// RenderProgressBar generates a colored horizontal bar gauge using classic DOS colors.
func RenderProgressBar(percent float64, barWidth int) string {
	if barWidth < 5 {
		barWidth = 8
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}

	filled := int((percent / 100.0) * float64(barWidth))
	if filled > barWidth {
		filled = barWidth
	}
	empty := barWidth - filled

	fillColor := NCGreen
	if percent > 85 {
		fillColor = NCRed
	} else if percent > 60 {
		fillColor = NCYellow
	}

	fillStr := lipgloss.NewStyle().Foreground(fillColor).Background(NCBlue).Render(strings.Repeat("█", filled))
	emptyStr := lipgloss.NewStyle().Foreground(NCGray).Background(NCBlue).Render(strings.Repeat("░", empty))

	return ncPlainStyle.Render("[") + fillStr + emptyStr + ncPlainStyle.Render("]")
}

// RenderSparkline builds a mini trend chart from past samples using UTF-8 runes.
func RenderSparkline(values []float64, maxVal float64, width int) string {
	runes := []rune{' ', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	if width < 5 {
		width = 6
	}

	if maxVal <= 0 {
		for _, v := range values {
			if v > maxVal {
				maxVal = v
			}
		}
	}
	if maxVal <= 0 {
		maxVal = 100.0
	}

	start := 0
	if len(values) > width {
		start = len(values) - width
	}
	subset := values[start:]

	var b strings.Builder
	pad := width - len(subset)
	for i := 0; i < pad; i++ {
		b.WriteString(" ")
	}

	for _, v := range subset {
		ratio := v / maxVal
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		idx := int(ratio * float64(len(runes)-1))
		b.WriteRune(runes[idx])
	}

	return lipgloss.NewStyle().Foreground(NCBrightCyan).Background(NCBlue).Render(b.String())
}

// RenderCPUWindow creates ASCII Window 1: Carga de CPU.
func RenderCPUWindow(m *docker.ContainerMetrics, width int, targetHeight int) string {
	title := "1. CARGA CPU"
	borderColor := NCBrightCyan
	if m == nil || !m.IsRunning {
		lines := []string{
			ncPlainStyle.Render("Estado : ") + StatusStoppedStyle.Render("Detenido"),
			ncPlainStyle.Render("Carga  : ") + ncDimStyle.Render("Inactivo (0.0%)"),
		}
		if targetHeight >= 5 {
			lines = append(lines, ncDimStyle.Render("Nota   : Iniciar con [F6]"))
		}
		return DrawASCIIBox(title, lines, width, targetHeight, NCGray, NCCyan)
	}

	cpuColor := NCGreen
	if m.CPUPercent > 85 {
		cpuColor = NCRed
	} else if m.CPUPercent > 60 {
		cpuColor = NCYellow
	}
	pctStr := lipgloss.NewStyle().Bold(true).Foreground(cpuColor).Background(NCBlue).Render(fmt.Sprintf("%5.2f%%", m.CPUPercent))

	barWidth := width - 24
	if barWidth < 6 {
		barWidth = 6
	}
	sparkWidth := width - 24
	if sparkWidth < 6 {
		sparkWidth = 6
	}
	spark := RenderSparkline(m.CPUSparkline, 100.0, sparkWidth)

	var lines []string
	if targetHeight <= 4 {
		lines = []string{
			ncWhiteStyle.Render("CPU: ") + pctStr + ncPlainStyle.Render(fmt.Sprintf(" (%dc) ", m.OnlineCPUs)) + RenderProgressBar(m.CPUPercent, barWidth),
			ncWhiteStyle.Render("Tendencia: ") + spark,
		}
	} else {
		lines = []string{
			ncWhiteStyle.Render("Uso CPU   : ") + pctStr + ncPlainStyle.Render(fmt.Sprintf("  (Cores: %d)", m.OnlineCPUs)),
			ncWhiteStyle.Render("Barra     : ") + RenderProgressBar(m.CPUPercent, barWidth) + ncPlainStyle.Render(" ") + pctStr,
			ncWhiteStyle.Render("Tendencia : ") + spark + ncDimStyle.Render(" (histórico)"),
		}
		if targetHeight >= 6 {
			lines = append(lines, ncWhiteStyle.Render("Delta Sys : ")+ncDimStyle.Render(fmt.Sprintf("%.1f ms/muestra", m.SystemDeltaMs)))
		}
	}

	return DrawASCIIBox(title, lines, width, targetHeight, NCYellow, borderColor)
}

// RenderMemoryWindow creates ASCII Window 2: Carga de Memoria.
func RenderMemoryWindow(m *docker.ContainerMetrics, width int, targetHeight int) string {
	title := "2. CARGA MEMORIA"
	borderColor := NCBrightCyan
	if m == nil || !m.IsRunning {
		lines := []string{
			ncPlainStyle.Render("Estado : ") + StatusStoppedStyle.Render("Inactivo"),
			ncPlainStyle.Render("Uso RAM: 0 B / 0 B (0%)"),
		}
		return DrawASCIIBox(title, lines, width, targetHeight, NCGray, NCCyan)
	}

	memColor := NCGreen
	if m.MemPercent > 85 {
		memColor = NCRed
	} else if m.MemPercent > 60 {
		memColor = NCYellow
	}
	memPctStr := lipgloss.NewStyle().Bold(true).Foreground(memColor).Background(NCBlue).Render(fmt.Sprintf("%.1f%%", m.MemPercent))

	barWidth := width - 24
	if barWidth < 6 {
		barWidth = 6
	}

	var lines []string
	if targetHeight <= 4 {
		lines = []string{
			ncWhiteStyle.Render(fmt.Sprintf("RAM: %s/%s (", docker.FormatBytes(m.MemUsage), docker.FormatBytes(m.MemLimit))) + memPctStr + ncWhiteStyle.Render(")"),
			ncWhiteStyle.Render("Barra: ") + RenderProgressBar(m.MemPercent, barWidth) + ncPlainStyle.Render(fmt.Sprintf("  Pico: %s", docker.FormatBytes(m.MemMaxUsage))),
		}
	} else {
		lines = []string{
			ncWhiteStyle.Render(fmt.Sprintf("Uso Mem : %s / %s (", docker.FormatBytes(m.MemUsage), docker.FormatBytes(m.MemLimit))) + memPctStr + ncWhiteStyle.Render(")"),
			ncWhiteStyle.Render("Barra   : ") + RenderProgressBar(m.MemPercent, barWidth) + ncPlainStyle.Render(" ") + memPctStr,
			ncPlainStyle.Render(fmt.Sprintf("Pico    : %s │ Caché: %s", docker.FormatBytes(m.MemMaxUsage), docker.FormatBytes(m.MemCache))),
		}
		if targetHeight >= 6 {
			lines = append(lines, ncPlainStyle.Render(fmt.Sprintf("Límite  : %s", docker.FormatBytes(m.MemLimit))))
		}
	}

	return DrawASCIIBox(title, lines, width, targetHeight, NCYellow, borderColor)
}

// RenderNetworkWindow creates ASCII Window 3: Carga de Red (I/O).
func RenderNetworkWindow(m *docker.ContainerMetrics, width int, targetHeight int) string {
	title := "3. RED (I/O)"
	borderColor := NCBrightCyan
	if m == nil || !m.IsRunning {
		lines := []string{
			ncPlainStyle.Render("Estado : ") + StatusStoppedStyle.Render("Desconectado"),
			ncPlainStyle.Render("Tráfico: 0 B"),
		}
		return DrawASCIIBox(title, lines, width, targetHeight, NCGray, NCCyan)
	}

	rxStr := ncGreenStyle.Render(docker.FormatBytes(m.NetRxBytes))
	txStr := lipgloss.NewStyle().Bold(true).Foreground(NCBrightCyan).Background(NCBlue).Render(docker.FormatBytes(m.NetTxBytes))
	rxRate := docker.FormatRate(m.NetRxRateBps)
	txRate := docker.FormatRate(m.NetTxRateBps)
	errDrop := m.NetRxErrors + m.NetTxErrors + m.NetRxDropped + m.NetTxDropped

	var lines []string
	if targetHeight <= 4 {
		lines = []string{
			ncWhiteStyle.Render("▼") + rxStr + ncDimStyle.Render(" "+rxRate) + ncPlainStyle.Render(" │ ▲") + txStr + ncDimStyle.Render(" "+txRate),
			ncPlainStyle.Render(fmt.Sprintf("Pkts: %s / %s  [w:Red]", docker.FormatPackets(m.NetRxPackets), docker.FormatPackets(m.NetTxPackets))),
		}
	} else {
		lines = []string{
			ncWhiteStyle.Render("▼ RX: ") + rxStr + ncGreenStyle.Render(" ("+rxRate+")"),
			ncWhiteStyle.Render("▲ TX: ") + txStr + ncPlainStyle.Render(" ("+txRate+")"),
			ncPlainStyle.Render(fmt.Sprintf("Pkts: RX %s │ TX %s", docker.FormatPackets(m.NetRxPackets), docker.FormatPackets(m.NetTxPackets))),
		}
		if targetHeight >= 6 {
			if errDrop > 0 {
				lines = append(lines, ncYellowStyle.Render(fmt.Sprintf("⚠ Err/Drop: %d  [w: Análisis Red]", errDrop)))
			} else {
				lines = append(lines, ncDimStyle.Render("Total: "+docker.FormatBytes(m.NetRxBytes+m.NetTxBytes)+" │ [w: Análisis Red]"))
			}
		}
	}

	return DrawASCIIBox(title, lines, width, targetHeight, NCYellow, borderColor)
}

// RenderDetailsWindow creates ASCII Window 4: Resto de Usos y Estado.
func RenderDetailsWindow(m *docker.ContainerMetrics, width int, targetHeight int) string {
	title := "4. RESTO DE USOS"
	borderColor := NCBrightCyan
	if m == nil {
		lines := []string{
			ncPlainStyle.Render("Estado : ") + ncDimStyle.Render("Sin contenedor"),
		}
		return DrawASCIIBox(title, lines, width, targetHeight, NCGray, NCCyan)
	}

	stateRendered := StatusRunningStyle.Render("● " + m.State)
	if !m.IsRunning {
		stateRendered = StatusStoppedStyle.Render("■ " + m.State)
	}

	blkReadStr := docker.FormatBytes(m.BlkRead)
	blkWriteStr := docker.FormatBytes(m.BlkWrite)

	var lines []string
	if targetHeight <= 4 {
		lines = []string{
			ncWhiteStyle.Render(fmt.Sprintf("Disco : R %s │ W %s", blkReadStr, blkWriteStr)),
			ncWhiteStyle.Render("Estado: ") + stateRendered + ncPlainStyle.Render(fmt.Sprintf(" (PIDs: %d)", m.PIDs)),
		}
	} else {
		lines = []string{
			ncWhiteStyle.Render(fmt.Sprintf("Disco I/O: R %s │ W %s", blkReadStr, blkWriteStr)),
			ncPlainStyle.Render(fmt.Sprintf("Procesos : %d PIDs │ IP: %s", m.PIDs, m.IPAddress)),
			ncWhiteStyle.Render("Estado   : ") + stateRendered + ncPlainStyle.Render(fmt.Sprintf(" (%s)", m.Uptime)),
		}
		if targetHeight >= 6 {
			lines = append(lines, ncPlainStyle.Render(fmt.Sprintf("Red/Puert: %s (%s)", m.NetworkName, m.Ports)))
		}
	}

	return DrawASCIIBox(title, lines, width, targetHeight, NCYellow, borderColor)
}

// RenderRightPane distributes targetHeight across the 4 ASCII windows.
func RenderRightPane(m *docker.ContainerMetrics, width int, targetHeight int) string {
	if width < 26 {
		width = 26
	}
	if targetHeight < 16 {
		targetHeight = 16
	}

	baseH := targetHeight / 4
	rem := targetHeight % 4

	h1 := baseH
	h2 := baseH
	h3 := baseH
	h4 := baseH
	if rem > 0 {
		h1++
		rem--
	}
	if rem > 0 {
		h2++
		rem--
	}
	if rem > 0 {
		h3++
		rem--
	}

	w1 := RenderCPUWindow(m, width, h1)
	w2 := RenderMemoryWindow(m, width, h2)
	w3 := RenderNetworkWindow(m, width, h3)
	w4 := RenderDetailsWindow(m, width, h4)

	return w1 + "\n" + w2 + "\n" + w3 + "\n" + w4
}

// stripANSI removes ANSI escape codes to compute visible character length correctly.
func stripANSI(str string) string {
	var sb strings.Builder
	inEsc := false
	for _, r := range str {
		if r == '\x1b' {
			inEsc = true
			continue
		}
		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// truncateANSI truncates a string preserving ANSI escape boundaries.
func truncateANSI(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if runewidth.StringWidth(stripANSI(s)) <= maxLen {
		return s
	}
	var sb strings.Builder
	cur := 0
	inEsc := false
	ellipsis := ".."
	ellipsisW := 2
	if maxLen < 2 {
		ellipsis = ""
		ellipsisW = 0
	}
	for _, r := range s {
		if r == '\x1b' {
			inEsc = true
			sb.WriteRune(r)
			continue
		}
		if inEsc {
			sb.WriteRune(r)
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		rw := runewidth.RuneWidth(r)
		if cur+rw > maxLen-ellipsisW {
			break
		}
		sb.WriteRune(r)
		cur += rw
	}
	sb.WriteString(ellipsis)
	sb.WriteString("\x1b[0m")
	return sb.String()
}

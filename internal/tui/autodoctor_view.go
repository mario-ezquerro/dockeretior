package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mattn/go-runewidth"
)

// renderAutoDoctorView renders the intelligent diagnostics screen in Norton Commander style.
func renderAutoDoctorView(
	report *autodoctor.HealthReport,
	isAuditing bool,
	statusMsg string,
	scroll int,
	width int,
	height int,
) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}

	// 1. Pinned Top Header Bar
	topLeft := " AUTODOCTOR │ Diagnóstico Inteligente del Servidor"
	topRight := "[r: Actualizar] [c: Limpiar] [Esc: Volver] "
	padTop := width - runewidth.StringWidth(topLeft) - runewidth.StringWidth(topRight)
	topText := topLeft
	if padTop > 0 {
		topText += makeSpaces(padTop) + topRight
	} else {
		topText += " " + topRight
	}
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	// 2. Pinned Bottom Status + Function Bar
	var bottomLines []string
	if statusMsg != "" {
		bottomLines = append(bottomLines, ncFillSpan(" ⚡ "+statusMsg, width, ncStatusBarStyle))
	}
	bottomLines = append(bottomLines, RenderNCFunctionBar([]BottomBarItem{
		{Key: "↑↓", Label: "Scroll"},
		{Key: "r", Label: "Actualizar"},
		{Key: "c", Label: "Limpiar"},
		{Key: "Esc/q", Label: "Volver"},
	}, width))

	bodyHeight := height - 1 - len(bottomLines)
	if bodyHeight < 5 {
		bodyHeight = 5
	}
	contentCap := bodyHeight - 2
	if contentCap < 1 {
		contentCap = 1
	}

	// 3. Build scrollable body lines
	var body []string
	if isAuditing && report == nil {
		body = append(body, ncYellowStyle.Render("  ⚡ Analizando contenedores, exit codes, memoria y volúmenes..."))
	} else if report == nil {
		body = append(body, ncWhiteStyle.Render("  No hay informe de diagnóstico disponible. Pulsa [r] para auditar."))
	} else {
		scoreBg := NCGreen
		scoreFg := NCBlack
		if report.HealthScore < 65 {
			scoreBg = NCRedBg
			scoreFg = NCWhite
		} else if report.HealthScore < 85 {
			scoreBg = NCYellow
			scoreFg = NCBlack
		}
		scoreBadge := lipgloss.NewStyle().Bold(true).Foreground(scoreFg).Background(scoreBg).
			Render(fmt.Sprintf(" SALUD DEL SERVIDOR: %d/100 (%s) ", report.HealthScore, report.HealthLabel))
		timeStr := ncDimStyle.Render(fmt.Sprintf("Último escaneo: %s", report.GeneratedAt.Format("15:04:05")))
		innerW := width - 4
		padScore := innerW - visibleWidth(scoreBadge) - visibleWidth(timeStr)
		scoreLine := scoreBadge
		if padScore > 0 {
			scoreLine += lipgloss.NewStyle().Background(NCBlue).Render(makeSpaces(padScore)) + timeStr
		} else {
			scoreLine += ncPlainStyle.Render(" ") + timeStr
		}
		body = append(body, scoreLine)
		body = append(body, ncDividerSentinel)

		// Subsystems Status
		body = append(body, ncYellowStyle.Render("ESTADO DE SUBSISTEMAS"))
		for _, sub := range report.Subsystems {
			statusIcon := "●"
			subColor := NCGreen
			if sub.Status == autodoctor.SeverityCritical {
				statusIcon = "✖"
				subColor = NCRed
			} else if sub.Status == autodoctor.SeverityWarning {
				statusIcon = "▲"
				subColor = NCYellow
			}
			nameBadge := lipgloss.NewStyle().Bold(true).Foreground(subColor).Background(NCBlue).Render(fmt.Sprintf("%s %-15s", statusIcon, sub.Name))
			body = append(body, ncPlainStyle.Render("  ")+nameBadge+ncWhiteStyle.Render(" : "+sub.Summary))
		}
		body = append(body, "")

		// Top 3 Actions
		body = append(body, ncYellowStyle.Render("ACCIONES PRIORITARIAS RECOMENDADAS (TOP 3)"))
		if len(report.TopActions) == 0 {
			body = append(body, ncGreenStyle.Render("  ¡Sin problemas detectados! El entorno Docker funciona de forma óptima."))
		} else {
			for i, act := range report.TopActions {
				badge := "CRÍTICO"
				badgeColor := NCRed
				if act.Severity == autodoctor.SeverityWarning {
					badge = "ALERTA"
					badgeColor = NCYellow
				} else if act.Severity == autodoctor.SeverityInfo {
					badge = "INFO"
					badgeColor = NCBrightCyan
				}
				tag := lipgloss.NewStyle().Bold(true).Foreground(badgeColor).Background(NCBlue).Render(fmt.Sprintf("[%s]", badge))
				body = append(body, ncWhiteStyle.Render(fmt.Sprintf(" %d. ", i+1))+tag+ncWhiteStyle.Render(fmt.Sprintf(" %s (%s)", act.Title, act.Target)))
				body = append(body, ncDimStyle.Render(fmt.Sprintf("    ↳ Por qué: %s", act.RootCause)))
				body = append(body, ncPlainStyle.Render(fmt.Sprintf("    ↳ Solución: %s", act.Recommendation)))
				if i < len(report.TopActions)-1 {
					body = append(body, "")
				}
			}
		}

		// Historical Trends & Drift
		if len(report.Trends) > 0 {
			body = append(body, "")
			body = append(body, ncYellowStyle.Render("DERIVA Y TENDENCIAS HISTÓRICAS"))
			for _, tr := range report.Trends {
				marker := ncPlainStyle.Render("  ↗ ")
				if tr.IsWarning {
					marker = ncYellowStyle.Render("  ▲ ")
				}
				body = append(body, marker+ncWhiteStyle.Render(fmt.Sprintf("%s (%s): %s", tr.Target, tr.Metric, tr.ChangeText)))
			}
		}

		// Storage Summary
		if report.Storage.TotalReclaimableBytes > 0 {
			body = append(body, "")
			recStr := docker.FormatBytes(uint64(max(int64(0), report.Storage.TotalReclaimableBytes)))
			callout := fmt.Sprintf(" ESPACIO RECUPERABLE: %s (pulsa [c] para limpiar dangling/caché).", recStr)
			body = append(body, ncGreenStyle.Render(callout))
		}
	}

	maxScroll := max(0, len(body)-contentCap)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(len(body), scroll+contentCap)
	visibleBody := body[scroll:end]

	box := DrawDoubleBox("AUTODOCTOR", visibleBody, width, bodyHeight, NCYellow, NCBrightCyan, NCBlue)

	lines := make([]string, 0, height)
	lines = append(lines, headerLine)
	lines = append(lines, strings.Split(box, "\n")...)
	lines = append(lines, bottomLines...)

	blank := ncFillSpan("", width, ncPlainStyle)
	for len(lines) < height {
		lines = append(lines, blank)
	}
	return strings.Join(lines[:height], "\n")
}

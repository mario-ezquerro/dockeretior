package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mattn/go-runewidth"
)

// renderAutoDoctorView renders the intelligent diagnostics screen with pinned header/footer and scrollable body.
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

	// 1. Pinned Top Header Banner
	headerLeft := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#0F172A")).
		Background(lipgloss.Color("#38BDF8")).
		Padding(0, 1).
		Render("🩺 AUTODOCTOR") +
		lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(lipgloss.Color("#0284C7")).
			Padding(0, 1).
			Render("Diagnóstico Inteligente")

	refreshBadge := DimStyle.Render("[r: Actualizar] [c: Limpiar] [Esc/q: Volver]")
	pad := width - runewidth.StringWidth(stripANSI(headerLeft)) - runewidth.StringWidth(stripANSI(refreshBadge))
	headerLine := headerLeft
	if pad > 0 {
		headerLine += strings.Repeat(" ", pad) + refreshBadge
	} else {
		headerLine += " " + refreshBadge
	}
	topLines := []string{padOrTruncate(headerLine, width), strings.Repeat(" ", width)}

	// 2. Pinned Bottom Status / Navigation
	var bottomLines []string
	if statusMsg != "" {
		bottomLines = append(bottomLines, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(SuccessColor).Render("⚡ "+statusMsg), width))
	}
	bottomLines = append(bottomLines, padOrTruncate(lipgloss.NewStyle().Foreground(MutedColor).Render("[↑/↓/PgUp/PgDn: Scroll] [r: Actualizar] [c: Limpiar imágenes dangling/caché] [Esc/q: Volver]"), width))

	bodyHeight := height - len(topLines) - len(bottomLines)
	if bodyHeight < 3 {
		bodyHeight = 3
	}

	// 3. Build scrollable body lines
	var body []string
	if isAuditing && report == nil {
		body = append(body, padOrTruncate("  ⚡ Analizando contenedores, exit codes, memoria y volúmenes...", width))
	} else if report == nil {
		body = append(body, padOrTruncate("  ⚠️ No hay informe de diagnóstico disponible. Pulsa [r] para auditar.", width))
	} else {
		// Health Score Bar
		scoreColor := lipgloss.Color("#10B981") // Green
		if report.HealthScore < 65 {
			scoreColor = lipgloss.Color("#EF4444") // Red
		} else if report.HealthScore < 85 {
			scoreColor = lipgloss.Color("#F59E0B") // Yellow
		}

		scoreBadge := lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(scoreColor).
			Padding(0, 2).
			Render(fmt.Sprintf("%s SALUD DEL SERVIDOR: %d/100 (%s)", report.HealthBadge, report.HealthScore, report.HealthLabel))

		timeStr := DimStyle.Render(fmt.Sprintf("Último escaneo: %s", report.GeneratedAt.Format("15:04:05")))
		padScore := width - runewidth.StringWidth(stripANSI(scoreBadge)) - runewidth.StringWidth(stripANSI(timeStr))
		scoreLine := scoreBadge
		if padScore > 0 {
			scoreLine += strings.Repeat(" ", padScore) + timeStr
		} else {
			scoreLine += " " + timeStr
		}
		body = append(body, padOrTruncate(scoreLine, width))
		body = append(body, "")

		// Subsystems Status Grid
		body = append(body, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#94A3B8")).Render("── ESTADO DE SUBSISTEMAS ──────────────────────────────────────────"), width))
		for _, sub := range report.Subsystems {
			statusIcon := "🟢"
			subColor := lipgloss.Color("#10B981")
			if sub.Status == autodoctor.SeverityCritical {
				statusIcon = "🔴"
				subColor = lipgloss.Color("#EF4444")
			} else if sub.Status == autodoctor.SeverityWarning {
				statusIcon = "🟡"
				subColor = lipgloss.Color("#F59E0B")
			}
			nameBadge := lipgloss.NewStyle().Bold(true).Foreground(subColor).Render(fmt.Sprintf("%s %-15s", statusIcon, sub.Name))
			subLine := fmt.Sprintf("  %s : %s", nameBadge, sub.Summary)
			body = append(body, padOrTruncate(subLine, width))
		}
		body = append(body, "")

		// Prioritized Actions (Top 3)
		body = append(body, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8")).Render("── ACCIONES PRIORITARIAS RECOMENDADAS (TOP 3) ──────────────────────"), width))
		if len(report.TopActions) == 0 {
			body = append(body, padOrTruncate("  🎉 ¡Sin problemas detectados! El entorno Docker funciona de forma óptima.", width))
		} else {
			for i, act := range report.TopActions {
				badge := "🔴 CRÍTICO"
				badgeColor := lipgloss.Color("#EF4444")
				if act.Severity == autodoctor.SeverityWarning {
					badge = "🟡 ALERTA"
					badgeColor = lipgloss.Color("#F59E0B")
				} else if act.Severity == autodoctor.SeverityInfo {
					badge = "ℹ️ INFO"
					badgeColor = lipgloss.Color("#38BDF8")
				}

				tag := lipgloss.NewStyle().Bold(true).Foreground(badgeColor).Render(fmt.Sprintf("[%s]", badge))
				actHeader := fmt.Sprintf(" %d. %s %s (%s)", i+1, tag, act.Title, act.Target)
				body = append(body, padOrTruncate(actHeader, width))

				cause := fmt.Sprintf("    ↳ Por qué: %s", act.RootCause)
				body = append(body, padOrTruncate(DimStyle.Render(cause), width))

				rec := fmt.Sprintf("    ↳ Solución: %s", act.Recommendation)
				body = append(body, padOrTruncate(lipgloss.NewStyle().Foreground(lipgloss.Color("#CBD5E1")).Render(rec), width))

				if i < len(report.TopActions)-1 {
					body = append(body, "")
				}
			}
		}

		// Historical Trends & Drift
		if len(report.Trends) > 0 {
			body = append(body, "")
			body = append(body, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F59E0B")).Render("── DERIVA Y TENDENCIAS HISTÓRICAS ─────────────────────────────────"), width))
			for _, tr := range report.Trends {
				icon := "📈"
				if tr.IsWarning {
					icon = "⚠️"
				}
				trendLine := fmt.Sprintf("  %s %s (%s): %s", icon, tr.Target, tr.Metric, tr.ChangeText)
				body = append(body, padOrTruncate(trendLine, width))
			}
		}

		// Storage Summary callout if reclaimable > 0
		if report.Storage.TotalReclaimableBytes > 0 {
			body = append(body, "")
			recStr := docker.FormatBytes(uint64(max(int64(0), report.Storage.TotalReclaimableBytes)))
			callout := fmt.Sprintf(" 💡 ESPACIO RECUPERABLE: %s (dangling/caché/volúmenes). Pulsa [c] para limpiar imágenes dangling y caché.", recStr)
			body = append(body, padOrTruncate(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#10B981")).Render(callout), width))
		}
	}

	maxScroll := max(0, len(body)-bodyHeight)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(len(body), scroll+bodyHeight)
	visibleBody := body[scroll:end]

	lines := make([]string, 0, height)
	lines = append(lines, topLines...)
	for _, b := range visibleBody {
		lines = append(lines, padOrTruncate(b, width))
	}
	for len(lines) < height-len(bottomLines) {
		lines = append(lines, strings.Repeat(" ", width))
	}
	lines = append(lines, bottomLines...)

	return strings.Join(lines[:height], "\n")
}

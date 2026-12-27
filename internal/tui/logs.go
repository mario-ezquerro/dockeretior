package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
)

func fetchLogs(cli docker.API, containerID string, tail string) (string, error) {
	if cli == nil {
		return "", fmt.Errorf("docker client not available")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	raw, err := cli.FetchContainerLogs(ctx, containerID, tail)
	if err != nil {
		return "", err
	}

	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	if len(lines) > 200 {
		return strings.Join(lines[len(lines)-200:], "\n"), nil
	}
	return strings.TrimRight(raw, "\n"), nil
}

func renderLogsView(containerName string, logContent string, scroll int, width int, height int) string {
	if width < 50 {
		width = 80
	}
	if height < 10 {
		height = 24
	}

	header := padOrTruncate(SelectedRowStyle.Render(fmt.Sprintf("─── LOGS EN VIVO :: %s ───", containerName)), width)
	footer := padOrTruncate(lipgloss.NewStyle().Foreground(MutedColor).Render("[↑/↓/PgUp/PgDn: Scroll] [r: Refrescar] [q / Esc: Volver]"), width)

	bodyHeight := height - 3 // header + blank + footer
	if bodyHeight < 3 {
		bodyHeight = 3
	}

	var logLines []string
	if strings.TrimSpace(logContent) == "" {
		logLines = []string{DimStyle.Render("(No se generaron logs aún)")}
	} else {
		logLines = strings.Split(logContent, "\n")
	}

	maxScroll := max(0, len(logLines)-bodyHeight)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}

	end := min(len(logLines), scroll+bodyHeight)
	visible := logLines[scroll:end]

	lines := make([]string, 0, height)
	lines = append(lines, header)
	lines = append(lines, strings.Repeat(" ", width))

	for _, l := range visible {
		lines = append(lines, padOrTruncate(l, width))
	}
	for len(lines) < height-1 {
		lines = append(lines, strings.Repeat(" ", width))
	}
	lines = append(lines, footer)

	return strings.Join(lines[:height], "\n")
}

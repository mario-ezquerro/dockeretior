package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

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

	header := ncFillSpan(fmt.Sprintf(" LOGS EN VIVO :: %s ", containerName), width, ncTopBarStyle)
	footer := RenderNCFunctionBar([]BottomBarItem{
		{Key: "↑↓", Label: "Scroll"},
		{Key: "PgUp/Dn", Label: "Página"},
		{Key: "r", Label: "Refrescar"},
		{Key: "Esc/q", Label: "Volver"},
	}, width)

	boxHeight := height - 2 // header + box + footer
	if boxHeight < 5 {
		boxHeight = 5
	}
	contentCap := boxHeight - 2

	var logLines []string
	if strings.TrimSpace(logContent) == "" {
		logLines = []string{ncDimStyle.Render("(No se generaron logs aún)")}
	} else {
		raw := strings.Split(logContent, "\n")
		logLines = make([]string, len(raw))
		for i, l := range raw {
			logLines[i] = ncWhiteStyle.Render(l)
		}
	}

	maxScroll := max(0, len(logLines)-contentCap)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}

	end := min(len(logLines), scroll+contentCap)
	visible := logLines[scroll:end]

	box := DrawDoubleBox("LOGS :: "+containerName, visible, width, boxHeight, NCYellow, NCBrightCyan, NCBlue)
	return header + "\n" + box + "\n" + footer
}

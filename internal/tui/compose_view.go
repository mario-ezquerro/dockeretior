package tui

import (
	"fmt"
	"strings"

	"github.com/mario-ezquerro/dockeretior/internal/compose"
	"github.com/mattn/go-runewidth"
)

// renderComposeView renders the directory browser and visual topology tree in the classic blue style.
func renderComposeView(
	currentDir string,
	entries []compose.FileEntry,
	selectedProject *compose.ComposeProject,
	cursor int,
	showTopology bool,
	statusMsg string,
	outputText string,
	width int,
	height int,
) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}

	// 1. Output modal from compose up/down
	if outputText != "" {
		header := ncFillSpan(" SALIDA DE DOCKER COMPOSE ", width, ncTopBarStyle)
		boxH := height - 2
		if boxH < 5 {
			boxH = 5
		}
		rawLines := strings.Split(outputText, "\n")
		capLines := boxH - 2
		if len(rawLines) > capLines {
			rawLines = rawLines[:capLines]
		}
		styled := make([]string, 0, len(rawLines))
		for _, l := range rawLines {
			styled = append(styled, ncWhiteStyle.Render(l))
		}
		box := DrawDoubleBox("RESULTADO COMPOSE", styled, width, boxH, NCYellow, NCBrightCyan, NCBlue)
		footer := RenderNCFunctionBar([]BottomBarItem{
			{Key: "Esc/q", Label: "Volver"},
		}, width)
		return header + "\n" + box + "\n" + footer
	}

	// 2. Top Header Bar
	modeBadge := "[t: Archivos]"
	if !showTopology || selectedProject == nil {
		modeBadge = "[t: Topología]"
	}
	topLeft := " DOCKER COMPOSE"
	topRight := fmt.Sprintf("%s [F4/e: Editar en Notepad] [u: Up -d] [d: Down] ", modeBadge)
	padTop := width - runewidth.StringWidth(topLeft) - runewidth.StringWidth(topRight)
	topText := topLeft
	if padTop > 0 {
		topText += makeSpaces(padTop) + topRight
	} else {
		topText += " " + topRight
	}
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	dirLine := ncFillSpan(" Directorio: "+currentDir, width, ncPlainStyle)

	var bottomLines []string
	if statusMsg != "" {
		bottomLines = append(bottomLines, ncFillSpan(" ⚡ "+statusMsg, width, ncStatusBarStyle))
	}
	bottomLines = append(bottomLines, RenderNCFunctionBar([]BottomBarItem{
		{Key: "Enter", Label: "Abrir"},
		{Key: "F4/e", Label: "Editar"},
		{Key: "t", Label: "Topología"},
		{Key: "u", Label: "Up -d"},
		{Key: "d", Label: "Down"},
		{Key: "Esc/q", Label: "Volver"},
	}, width))

	boxHeight := height - 2 - len(bottomLines)
	if boxHeight < 5 {
		boxHeight = 5
	}
	innerCap := boxHeight - 2
	innerW := width - 4

	var bodyLines []string
	boxTitle := "ARCHIVOS Y PROYECTOS COMPOSE"

	if showTopology && selectedProject != nil && selectedProject.Stack != nil {
		boxTitle = fmt.Sprintf("MAPA TOPOLÓGICO: %s (%d servicios)", selectedProject.FileName, len(selectedProject.Stack.Services))
		asciiGraph := compose.RenderTopologyASCII(selectedProject.Stack, selectedProject.Graph, innerW)
		for _, gl := range strings.Split(asciiGraph, "\n") {
			bodyLines = append(bodyLines, ncWhiteStyle.Render(gl))
			if len(bodyLines) >= innerCap {
				break
			}
		}
	} else {
		if len(entries) == 0 {
			bodyLines = append(bodyLines, ncDimStyle.Render("  (No se encontraron subcarpetas ni archivos .yml / .yaml)"))
		}
		maxEntries := innerCap
		if selectedProject != nil && maxEntries > 3 {
			maxEntries -= 2
		}
		startIdx := 0
		if cursor >= maxEntries {
			startIdx = cursor - maxEntries + 1
		}
		endIdx := min(len(entries), startIdx+maxEntries)

		for i := startIdx; i < endIdx; i++ {
			entry := entries[i]
			meta := "(YAML)"
			if entry.IsDir {
				meta = "[DIR]"
			} else if entry.IsCompose {
				meta = fmt.Sprintf("[%d svc - Enter]", entry.ServiceCount)
			}
			nameCol := max(16, innerW-len(meta)-6)
			prefix := "  "
			if i == cursor {
				prefix = "▶ "
			}
			rowText := fmt.Sprintf("%s%-*s %s", prefix, nameCol, truncateString(entry.Name, nameCol), meta)
			if i == cursor {
				bodyLines = append(bodyLines, ncFillSpan(rowText, innerW, ncSelectedBarStyle))
			} else if entry.IsDir {
				bodyLines = append(bodyLines, ncFillSpan(rowText, innerW, ncYellowStyle))
			} else if entry.IsCompose {
				bodyLines = append(bodyLines, ncFillSpan(rowText, innerW, ncGreenStyle))
			} else {
				bodyLines = append(bodyLines, ncFillSpan(rowText, innerW, ncWhiteStyle))
			}
		}

		if selectedProject != nil {
			bodyLines = append(bodyLines, ncDividerSentinel)
			bodyLines = append(bodyLines, ncGreenStyle.Render(
				fmt.Sprintf("Proyecto cargado: %s (%d servicios) - [t] Topología, [F4/e] Editar en Notepad", selectedProject.FileName, len(selectedProject.Services))))
		}
	}

	box := DrawDoubleBox(boxTitle, bodyLines, width, boxHeight, NCYellow, NCBrightCyan, NCBlue)

	lines := make([]string, 0, height)
	lines = append(lines, headerLine)
	lines = append(lines, dirLine)
	lines = append(lines, strings.Split(box, "\n")...)
	lines = append(lines, bottomLines...)

	blank := ncFillSpan("", width, ncPlainStyle)
	for len(lines) < height {
		lines = append(lines, blank)
	}
	return strings.Join(lines[:height], "\n")
}

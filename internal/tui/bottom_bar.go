package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

// BottomBarItem represents an action displayed in the bottom menu.
type BottomBarItem struct {
	Key   string
	Label string
}

// RenderBottomBar formats the function keys menu bar at the bottom of the screen.
func RenderBottomBar(filterRunningOnly bool, isSelectedRunning bool, isSelectedPaused bool, width int) string {
	f2Label := "Ver:Todos"
	if !filterRunningOnly {
		f2Label = "Ver:Activos"
	}

	f6Label := "Stop"
	if !isSelectedRunning {
		f6Label = "Start"
	}

	f7Label := "Pausar"
	if isSelectedPaused {
		f7Label = "Reanudar"
	}

	// For narrow terminals, use compact labels
	isCompact := width < 110
	if isCompact {
		if f2Label == "Ver:Todos" {
			f2Label = "Todos"
		} else {
			f2Label = "Activos"
		}
	}

	items := []BottomBarItem{
		{Key: "F1", Label: "Ayuda"},
		{Key: "F2", Label: f2Label},
		{Key: "F3", Label: "Logs"},
		{Key: "F4", Label: "Exec"},
		{Key: "F5", Label: "Restart"},
		{Key: "F6", Label: f6Label},
		{Key: "F7", Label: f7Label},
		{Key: "F8", Label: "Borrar"},
		{Key: "F9", Label: "Inspect"},
		{Key: "F10", Label: "Salir"},
	}

	padH := 1
	if isCompact {
		padH = 0
	}

	keyStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(lipgloss.Color("#4F46E5")).
		Padding(0, padH)

	labelStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#E2E8F0")).
		Background(lipgloss.Color("#1E293B")).
		Padding(0, padH)

	sep := " "
	if width < 85 {
		sep = ""
	}

	var renderedItems []string
	curLen := 0
	for _, item := range items {
		btn := keyStyle.Render(item.Key) + labelStyle.Render(item.Label)
		btnLen := runewidth.StringWidth(stripANSI(btn))
		if curLen+btnLen+1 > width && curLen > 0 {
			break
		}
		renderedItems = append(renderedItems, btn)
		curLen += btnLen + len(sep)
	}

	return strings.Join(renderedItems, sep)
}

// RenderDeleteConfirmModal generates the confirmation dialog for F8 (Borrar).
func RenderDeleteConfirmModal(containerName, containerID string, width int) string {
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#EF4444"))
	highlightStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F59E0B"))

	shortID := containerID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}

	boxWidth := width
	if boxWidth < 40 {
		boxWidth = 40
	}

	lines := []string{
		titleStyle.Render("⚠️  CONFIRMAR ELIMINACIÓN DE CONTENEDOR"),
		fmt.Sprintf("¿Eliminar %s (%s)?", highlightStyle.Render(containerName), shortID),
		"",
		" [y / Enter] Eliminar normal",
		" [f]         Forzar (-f)",
		" [n / Esc]   Cancelar",
	}

	return DrawASCIIBox("ELIMINAR CONTENEDOR", lines, boxWidth, 0, lipgloss.Color("#EF4444"), lipgloss.Color("#EF4444"))
}

// RenderHelpModal generates the F1 overlay modal with keyboard shortcuts and functions.
func RenderHelpModal(width int) string {
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8"))
	kStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#A5B4FC"))

	formatRow := func(keys, desc string) string {
		padded := fmt.Sprintf("%-14s", keys)
		return fmt.Sprintf(" %s : %s", kStyle.Render(padded), desc)
	}

	lines := []string{
		titleStyle.Render("⚓ DOCKERETIOR - ATAJOS DE TECLADO Y FUNCIONES"),
		"",
		formatRow("F1 / ? / 1", "Muestra esta ayuda"),
		formatRow("F2 / f / 2", "Alternar filtro: Solo en ejecución / Todos"),
		formatRow("F3 / l / 3", "Ver logs en vivo (con scroll)"),
		formatRow("F4 / e / 4", "Exec: Entrar con shell interactiva (bash/sh)"),
		formatRow("F5 / r / 5", "Reiniciar contenedor seleccionado"),
		formatRow("F6 / s / 6", "Detener (Stop) o Iniciar (Start)"),
		formatRow("F7 / p / 7", "Pausar o Reanudar procesos"),
		formatRow("F8 / x / 8", "Borrar contenedor (confirmar o forzar con f)"),
		formatRow("F9 / i / 9", "Inspeccionar configuración JSON"),
		formatRow("F10 / q / Esc", "Salir (en supervisor: volver a la shell)"),
		formatRow("Ctrl+Q", "Salir completamente del supervisor"),
		formatRow("a / A", "🩺 AutoDoctor: Diagnóstico inteligente y salud"),
		formatRow("c / C", "Docker Compose / Limpiar espacio en AutoDoctor"),
		formatRow("d / D", "Información del Docker Daemon"),
		formatRow("o / O", "Daemon OpenTelemetry / Prometheus (:8080)"),
		formatRow("m / M", "Volver al Menú Principal"),
		formatRow("↑ / ↓ o k / j", "Navegar por la lista de contenedores"),
		"",
		DimStyle.Render("Pulsa [Esc] o [F1] para volver al panel."),
	}

	boxWidth := width
	if boxWidth > 80 {
		boxWidth = 80
	}
	if boxWidth < 46 {
		boxWidth = 46
	}

	return DrawASCIIBox("AYUDA Y ATAJOS", lines, boxWidth, 0, lipgloss.Color("#38BDF8"), lipgloss.Color("#6366F1"))
}

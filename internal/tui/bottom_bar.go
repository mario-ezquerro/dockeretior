package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

// BottomBarItem represents an action displayed in the bottom function-key bar.
type BottomBarItem struct {
	Key   string
	Label string
}

// RenderNCFunctionBar formats the classic function-key strip (F1..F10):
// yellow key number on black, black label on cyan, padded to exact width on black.
func RenderNCFunctionBar(items []BottomBarItem, width int) string {
	if width <= 0 {
		return ""
	}
	keyStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(NCYellow).
		Background(NCBlack)

	labelStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(NCBlack).
		Background(NCCyan)

	blackStyle := lipgloss.NewStyle().Background(NCBlack)

	sep := " "
	if width < 96 {
		sep = ""
	}
	sepRendered := ""
	if sep != "" {
		sepRendered = blackStyle.Render(sep)
	}

	var renderedItems []string
	curLen := 0
	for _, item := range items {
		btn := keyStyle.Render(item.Key) + labelStyle.Render(item.Label)
		btnLen := runewidth.StringWidth(item.Key) + runewidth.StringWidth(item.Label)
		needed := btnLen
		if curLen > 0 {
			needed += len(sep)
		}
		if curLen+needed > width && curLen > 0 {
			break
		}
		renderedItems = append(renderedItems, btn)
		curLen += needed
	}

	bar := strings.Join(renderedItems, sepRendered)
	return padOrTruncateBg(bar, width, NCBlack)
}

// RenderBottomBar formats the function keys menu bar at the bottom of the containers dashboard.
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

	if width < 110 {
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

	return RenderNCFunctionBar(items, width)
}

// RenderDeleteConfirmModal generates the DOS red confirmation dialog for F8 (Borrar).
func RenderDeleteConfirmModal(containerName, containerID string, width int) string {
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCRedBg)
	highlightStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCRedBg)
	textStyle := lipgloss.NewStyle().Foreground(NCWhite).Background(NCRedBg)
	keyStyle := lipgloss.NewStyle().Bold(true).Foreground(NCBlack).Background(NCCyan)

	shortID := containerID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}

	boxWidth := width
	if boxWidth > 64 {
		boxWidth = 64
	}
	if boxWidth < 40 {
		boxWidth = 40
	}

	lines := []string{
		titleStyle.Render("CONFIRMAR ELIMINACIÓN DE CONTENEDOR"),
		textStyle.Render("¿Eliminar ") + highlightStyle.Render(containerName) + textStyle.Render(fmt.Sprintf(" (%s)?", shortID)),
		"",
		textStyle.Render(" ") + keyStyle.Render("[y / Enter]") + textStyle.Render(" Eliminar normal"),
		textStyle.Render(" ") + keyStyle.Render("[f]") + textStyle.Render("         Forzar (-f)"),
		textStyle.Render(" ") + keyStyle.Render("[n / Esc]") + textStyle.Render("   Cancelar"),
	}

	return DrawDoubleBox("ELIMINAR CONTENEDOR", lines, boxWidth, 0, NCYellow, NCWhite, NCRedBg)
}

// RenderHelpModal generates the classic F1 help overlay modal.
func RenderHelpModal(width int) string {
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCBlue)
	kStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCBlue)
	dStyle := lipgloss.NewStyle().Foreground(NCWhite).Background(NCBlue)
	secStyle := lipgloss.NewStyle().Bold(true).Foreground(NCBrightCyan).Background(NCBlue)

	formatRow := func(keys, desc string) string {
		padded := fmt.Sprintf("%-15s", keys)
		return dStyle.Render(" ") + kStyle.Render(padded) + dStyle.Render(" : "+desc)
	}

	lines := []string{
		titleStyle.Render("DOCKERETIOR v1.7.3 - ATAJOS DE TECLADO"),
		ncDividerSentinel,
		secStyle.Render(" Menú Principal (F1-F10) y Residente SSH:"),
		formatRow("Ctrl+\\ / F12", "Mostrar u ocultar menú (conserva pantalla actual)"),
		formatRow("F1..F8", "Ayuda, Conten, Notepad, Daemon, Doctor, Compose, Info, Red"),
		formatRow("Esc / F10", "Ocultar menú y seguir residente en segundo plano"),
		formatRow("F9 / x / Ctrl+Q", "Salir y quitar de residente (vuelve a shell limpia)"),
		ncDividerSentinel,
		secStyle.Render(" Panel de Contenedores:"),
		formatRow("F1 / ? / 1", "Muestra esta ayuda"),
		formatRow("F2 / f / 2", "Alternar filtro: Solo en ejecución / Todos"),
		formatRow("F3 / l / 3", "Ver logs en vivo (con scroll)"),
		formatRow("F4 / e / 4", "Exec: Entrar con shell interactiva (bash/sh)"),
		formatRow("F5 / r / 5", "Reiniciar contenedor seleccionado"),
		formatRow("F6 / s / 6", "Detener (Stop) o Iniciar (Start)"),
		formatRow("F7 / p / 7", "Pausar o Reanudar procesos"),
		formatRow("F8 / x / 8", "Borrar contenedor (confirmar o forzar con f)"),
		formatRow("F9 / i / 9", "Inspeccionar configuración JSON"),
		formatRow("Esc / m", "Volver al Menú Principal"),
		formatRow("F10 / q", "Ocultar / Volver a la shell (conserva pantalla)"),
		formatRow("w / n / a / c / o", "Red / Notepad / AutoDoctor / Compose / Daemon OTel"),
		ncDividerSentinel,
		ncDimStyle.Render("Pulsa [Esc] o [F1] para cerrar esta ayuda."),
	}

	boxWidth := width
	if boxWidth > 76 {
		boxWidth = 76
	}
	if boxWidth < 46 {
		boxWidth = 46
	}

	return DrawDoubleBox("AYUDA Y ATAJOS", lines, boxWidth, 0, NCYellow, NCBrightCyan, NCBlue)
}

package tui

import (
	"github.com/charmbracelet/lipgloss"
)

// Authentic 16-color DOS Norton Commander / Borland SideKick palette.
var (
	NCBlue       = lipgloss.Color("#0000AA") // Classic panel background
	NCDarkBlue   = lipgloss.Color("#000055") // Drop shadow / subtle frame
	NCBlack      = lipgloss.Color("#000000") // Backdrop, F-key number bg, selected text
	NCCyan       = lipgloss.Color("#00AAAA") // Highlight bar, top bar, F-key label bg
	NCBrightCyan = lipgloss.Color("#55FFFF") // Double borders, primary text
	NCYellow     = lipgloss.Color("#FFFF55") // Titles, column headers, hotkeys, warnings
	NCWhite      = lipgloss.Color("#FFFFFF") // Bright text, directories, active labels
	NCGray       = lipgloss.Color("#AAAAAA") // Secondary / dim text readable on blue
	NCGreen      = lipgloss.Color("#55FF55") // Running / healthy / success
	NCRed        = lipgloss.Color("#FF5555") // Stopped / error / critical
	NCRedBg      = lipgloss.Color("#AA0000") // DOS red alert / confirm dialog background
)

// Legacy exported theme variables mapped to the Norton Commander palette.
var (
	PrimaryColor   = NCBrightCyan
	SecondaryColor = NCCyan
	SuccessColor   = NCGreen
	WarningColor   = NCYellow
	DangerColor    = NCRed
	MutedColor     = NCGray
	BgDark         = NCBlue
	TextLight      = NCWhite
	TextDim        = NCGray
)

// Norton Commander reusable styles (with explicit backgrounds to avoid black gaps).
var (
	ncTopBarStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(NCBlack).
			Background(NCCyan)

	ncSelectedBarStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCBlack).
				Background(NCCyan)

	ncPlainStyle = lipgloss.NewStyle().
			Foreground(NCBrightCyan).
			Background(NCBlue)

	ncWhiteStyle = lipgloss.NewStyle().
			Foreground(NCWhite).
			Background(NCBlue)

	ncYellowStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(NCYellow).
			Background(NCBlue)

	ncDimStyle = lipgloss.NewStyle().
			Foreground(NCGray).
			Background(NCBlue)

	ncGreenStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(NCGreen).
			Background(NCBlue)

	ncRedStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(NCRed).
			Background(NCBlue)

	ncStatusBarStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCYellow).
				Background(NCBlue)
)

// Exported Lip Gloss styles mapped to the Norton Commander palette.
var (
	HeaderTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCYellow).
				Background(NCCyan).
				Padding(0, 1)

	HeaderTagStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(NCBlack).
			Background(NCBrightCyan).
			Padding(0, 1)

	SelectedRowStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCBlack).
				Background(NCCyan)

	NormalRowStyle = lipgloss.NewStyle().
			Foreground(NCWhite).
			Background(NCBlue)

	DimStyle = lipgloss.NewStyle().
			Foreground(NCGray).
			Background(NCBlue)

	StatusRunningStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCGreen).
				Background(NCBlue)

	StatusStoppedStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCRed).
				Background(NCBlue)

	StatusPausedStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(NCYellow).
				Background(NCBlue)

	InfoBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(NCBrightCyan).
			BorderBackground(NCBlue).
			Background(NCBlue).
			Foreground(NCWhite).
			Padding(1, 2)

	HelpBarStyle = lipgloss.NewStyle().
			Foreground(NCGray).
			Background(NCBlue)
)

// padOrTruncateBg truncates s to targetLen or pads remaining cells with bg background.
func padOrTruncateBg(s string, targetLen int, bg lipgloss.Color) string {
	if targetLen <= 0 {
		return ""
	}
	visLen := visibleWidth(s)
	if visLen > targetLen {
		return truncateANSI(s, targetLen)
	}
	if visLen < targetLen {
		pad := makeSpaces(targetLen - visLen)
		return s + lipgloss.NewStyle().Background(bg).Render(pad)
	}
	return s
}

// ncFillSpan renders plain text s padded or truncated to targetLen with style.
func ncFillSpan(s string, targetLen int, style lipgloss.Style) string {
	if targetLen <= 0 {
		return ""
	}
	truncated := truncateString(s, targetLen)
	visLen := visibleWidth(truncated)
	if visLen < targetLen {
		truncated += makeSpaces(targetLen - visLen)
	}
	return style.Render(truncated)
}

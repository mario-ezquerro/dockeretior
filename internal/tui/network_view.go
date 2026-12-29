package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/netmon"
	"github.com/mattn/go-runewidth"
)

var netFilterLabels = []string{"Todos", "Activas", "Listen", "Externas"}

func netFilterName(filter int) string {
	if filter < 0 || filter >= len(netFilterLabels) {
		return netFilterLabels[0]
	}
	return netFilterLabels[filter]
}

func filterSockets(sockets []netmon.SocketEntry, filter int) []netmon.SocketEntry {
	if filter == 0 {
		return sockets
	}
	out := make([]netmon.SocketEntry, 0, len(sockets))
	for _, s := range sockets {
		switch filter {
		case 1: // Activas (established / in-flight / non-listen)
			if s.State != "LISTEN" && s.State != "UNCONN" {
				out = append(out, s)
			}
		case 2: // Listen
			if s.State == "LISTEN" || s.Direction == "UDP" {
				out = append(out, s)
			}
		case 3: // Externas
			if s.IsExternal && s.Direction != "LISTEN" {
				out = append(out, s)
			}
		default:
			out = append(out, s)
		}
	}
	return out
}

func renderNetworkView(
	rep *netmon.Report,
	loading bool,
	containerIdx int,
	containerTotal int,
	tab int,
	filter int,
	resolveDNS bool,
	scroll int,
	statusMsg string,
	width int,
	height int,
) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}
	if tab < 0 || tab > 3 {
		tab = 0
	}

	// 1. Top Header Bar
	cLabel := "sin contenedores"
	cState := "-"
	if rep != nil {
		cLabel = fmt.Sprintf("%s (%d/%d)", rep.Name, containerIdx+1, max(1, containerTotal))
		cState = rep.State
	} else if loading {
		cLabel = "cargando..."
	}
	topLeft := fmt.Sprintf(" ANÁLISIS DE RED │ %s │ %s", cLabel, cState)
	topRight := "[←→:Cont] [Tab:Vista] [Esc:Volver] "
	padTop := width - runewidth.StringWidth(topLeft) - runewidth.StringWidth(topRight)
	topText := topLeft
	if padTop > 0 {
		topText += makeSpaces(padTop) + topRight
	} else {
		topText += " " + topRight
	}
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	// 2. Compact Summary Card (6 lines)
	var cardLines []string
	if rep == nil {
		msg := "Selecciona o inicia un contenedor para analizar sus conexiones y tráfico de red."
		if loading {
			msg = "Analizando sockets, tráfico, rutas, DNS y puertos del contenedor..."
		}
		cardLines = []string{
			ncYellowStyle.Render(msg),
			ncDimStyle.Render("Pulsa [←/→] para cambiar de contenedor o [Esc] para volver."),
			"",
			"",
		}
	} else {
		ipStr := "-"
		if len(rep.Networks) > 0 && rep.Networks[0].IPv4 != "" {
			ipStr = rep.Networks[0].IPv4
		} else if rep.NetworkMode == "host" {
			ipStr = "host"
		}
		dnsTag := "OFF"
		if resolveDNS {
			dnsTag = "ON"
		}
		mode := rep.NetworkMode
		if mode == "" {
			mode = "-"
		}
		line1 := ncWhiteStyle.Render("Red: ") + ncPlainStyle.Render(fmt.Sprintf("%s │ IP: %s │ PID: %d", mode, ipStr, rep.PID)) +
			ncDimStyle.Render(fmt.Sprintf(" │ [%s] DNS:%s", rep.Source, dnsTag))

		errTot := rep.TotalRxErrors + rep.TotalTxErrors
		dropTot := rep.TotalRxDropped + rep.TotalTxDropped
		errStyle := ncPlainStyle
		if errTot+dropTot > 0 {
			errStyle = ncYellowStyle
		}
		sparkPart := ""
		if width >= 108 && len(rep.RxSparkline) > 0 {
			sparkPart = ncDimStyle.Render(" │ ") + RenderSparkline(rep.RxSparkline, 0, 8)
		}
		line2 := ncGreenStyle.Render("▼RX ") + ncWhiteStyle.Render(fmt.Sprintf("%s (%s)", docker.FormatRate(rep.RxRateBps), docker.FormatBytes(rep.RxBytes))) +
			ncPlainStyle.Render("  ") +
			lipgloss.NewStyle().Bold(true).Foreground(NCBrightCyan).Background(NCBlue).Render("▲TX ") +
			ncWhiteStyle.Render(fmt.Sprintf("%s (%s)", docker.FormatRate(rep.TxRateBps), docker.FormatBytes(rep.TxBytes))) +
			errStyle.Render(fmt.Sprintf("  E/D:%d/%d", errTot, dropTot)) + sparkPart

		cw := rep.StateCounts["CLOSE_WAIT"]
		cwStyle := ncPlainStyle
		if cw >= 20 {
			cwStyle = ncRedStyle
		} else if cw >= 5 {
			cwStyle = ncYellowStyle
		}
		extStyle := ncPlainStyle
		if rep.ExternalCount > 0 {
			extStyle = ncYellowStyle
		}
		line3 := ncWhiteStyle.Render(fmt.Sprintf("LISTEN:%d │ ESTAB:%d (←%d →%d) │ TW:%d │ ",
			rep.ListenCount, rep.StateCounts["ESTABLISHED"], rep.InboundCount, rep.OutboundCount, rep.StateCounts["TIME_WAIT"])) +
			cwStyle.Render(fmt.Sprintf("CW:%d", cw)) +
			ncPlainStyle.Render(fmt.Sprintf(" │ UDP:%d │ ", rep.StateCounts["UNCONN"]+rep.StateCounts["UDP"])) +
			extStyle.Render(fmt.Sprintf("EXT:%d", rep.ExternalCount))

		topFinding := ncGreenStyle.Render("✔ Sin anomalías detectadas")
		if len(rep.Findings) > 0 {
			best := rep.Findings[0]
			for _, f := range rep.Findings[1:] {
				if netSevRank(f.Severity) < netSevRank(best.Severity) {
					best = f
				}
			}
			switch best.Severity {
			case netmon.SeverityCritical:
				topFinding = ncRedStyle.Render("● CRÍTICO: " + best.Title)
			case netmon.SeverityWarning:
				topFinding = ncYellowStyle.Render("▲ ALERTA: " + best.Title)
			case netmon.SeverityInfo:
				topFinding = ncPlainStyle.Render("ℹ " + best.Title)
			default:
				topFinding = ncGreenStyle.Render("✔ " + best.Title)
			}
		}
		line4 := topFinding
		if loading {
			line4 = ncYellowStyle.Render("⚡ Actualizando... ") + topFinding
		}
		cardLines = []string{line1, line2, line3, line4}
	}
	summaryBox := DrawDoubleBox("RESUMEN DE RED", cardLines, width, 6, NCYellow, NCBrightCyan, NCBlue)
	summaryLines := strings.Split(summaryBox, "\n")

	// 3. Tabs bar on NCBlue
	findCount := 0
	if rep != nil {
		findCount = len(rep.Findings)
	}
	tabTitles := []string{
		" [1] Conexiones ",
		" [2] Tráfico & Peers ",
		" [3] Redes/Puertos/DNS ",
		fmt.Sprintf(" [4] Diagnóstico (%d) ", findCount),
	}
	var tabParts []string
	for i, lbl := range tabTitles {
		if i == tab {
			tabParts = append(tabParts, ncSelectedBarStyle.Render(lbl))
		} else {
			tabParts = append(tabParts, ncYellowStyle.Render(lbl))
		}
	}
	tabBar := padOrTruncateBg(" "+strings.Join(tabParts, ncDimStyle.Render("│")), width, NCBlue)

	// 4. Bottom status + function bar
	var bottomLines []string
	if statusMsg != "" {
		bottomLines = append(bottomLines, ncFillSpan(" ⚡ "+statusMsg, width, ncStatusBarStyle))
	}
	bottomLines = append(bottomLines, RenderNCFunctionBar([]BottomBarItem{
		{Key: "1-4", Label: "Tabs"},
		{Key: "←→", Label: "Cont"},
		{Key: "f", Label: "Fil:" + netFilterName(filter)},
		{Key: "d", Label: "DNS"},
		{Key: "r", Label: "Refr"},
		{Key: "Esc", Label: "Volver"},
	}, width))

	// 5. Scrollable body
	usedHeight := 1 + len(summaryLines) + 1 + len(bottomLines)
	bodyHeight := height - usedHeight
	if bodyHeight < 5 {
		bodyHeight = 5
	}
	contentW := width - 4
	contentCap := bodyHeight - 2
	if contentCap < 1 {
		contentCap = 1
	}

	var bodyTitle string
	var bodyRows []string
	switch tab {
	case 0:
		filteredCount := 0
		if rep != nil {
			filteredCount = len(filterSockets(rep.Sockets, filter))
		}
		bodyTitle = fmt.Sprintf("CONEXIONES & SOCKETS [%s: %d]", netFilterName(filter), filteredCount)
		bodyRows = buildNetSocketsRows(rep, filter, contentW)
	case 1:
		bodyTitle = "INTERFACES, TRÁFICO, PEERS & CONTADORES KERNEL"
		bodyRows = buildNetTrafficPeersRows(rep, contentW)
	case 2:
		bodyTitle = "REDES DOCKER, PUERTOS, DNS, RUTAS & ARP"
		bodyRows = buildNetTopologyDNSRows(rep, contentW)
	case 3:
		bodyTitle = "DIAGNÓSTICO AUTOMÁTICO DE RED"
		bodyRows = buildNetDiagnosticsRows(rep, contentW)
	}

	maxScroll := max(0, len(bodyRows)-contentCap)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(len(bodyRows), scroll+contentCap)
	visible := bodyRows[scroll:end]

	bodyBox := DrawDoubleBox(bodyTitle, visible, width, bodyHeight, NCYellow, NCBrightCyan, NCBlue)
	bodyBoxLines := strings.Split(bodyBox, "\n")

	lines := make([]string, 0, height)
	lines = append(lines, headerLine)
	lines = append(lines, summaryLines...)
	lines = append(lines, tabBar)
	lines = append(lines, bodyBoxLines...)
	lines = append(lines, bottomLines...)

	blank := ncFillSpan("", width, ncPlainStyle)
	for len(lines) < height {
		lines = append(lines, blank)
	}
	return strings.Join(lines[:height], "\n")
}

func netSevRank(sev netmon.FindingSeverity) int {
	switch sev {
	case netmon.SeverityCritical:
		return 0
	case netmon.SeverityWarning:
		return 1
	case netmon.SeverityInfo:
		return 2
	default:
		return 3
	}
}

func socketStateStyle(state string) lipgloss.Style {
	switch state {
	case "LISTEN":
		return ncGreenStyle
	case "ESTABLISHED":
		return lipgloss.NewStyle().Bold(true).Foreground(NCBrightCyan).Background(NCBlue)
	case "CLOSE_WAIT", "SYN_SENT", "SYN_RECV", "NEW_SYN_RECV":
		return ncRedStyle
	case "TIME_WAIT", "FIN_WAIT1", "FIN_WAIT2", "LAST_ACK", "CLOSING":
		return ncYellowStyle
	default:
		return ncDimStyle
	}
}

func buildNetSocketsRows(rep *netmon.Report, filter int, contentW int) []string {
	if rep == nil {
		return []string{ncDimStyle.Render("Sin datos de red disponibles.")}
	}
	if !rep.IsRunning {
		return []string{
			ncYellowStyle.Render("El contenedor está detenido."),
			ncDimStyle.Render("Consulta la pestaña [3] Redes/Puertos/DNS para ver su configuración estática."),
		}
	}
	if rep.Source == netmon.SourceDockerAPIOnly {
		return []string{
			ncYellowStyle.Render("No hay acceso a las tablas /proc/net de este contenedor."),
			ncDimStyle.Render(rep.SourceNote),
			ncDimStyle.Render("Usa la pestaña [2] Tráfico & Peers para ver contadores RX/TX de interfaz."),
		}
	}

	socks := filterSockets(rep.Sockets, filter)
	if len(socks) == 0 {
		return []string{ncDimStyle.Render(fmt.Sprintf("No hay sockets que coincidan con el filtro [%s]. Pulsa [f] para cambiar.", netFilterName(filter)))}
	}

	colProto := 4
	colDir := 8
	colState := 11
	colLocal := 15
	colExtra := 12
	switch {
	case contentW >= 102:
		colLocal = 18
		colExtra = 22
	case contentW >= 92:
		colLocal = 17
		colExtra = 18
	}
	colRemote := contentW - colProto - colDir - colLocal - colState - colExtra - 5
	if colRemote < 16 {
		deficit := 16 - colRemote
		colExtra = max(8, colExtra-deficit)
		colRemote = max(16, contentW-colProto-colDir-colLocal-colState-colExtra-5)
	}

	hdr := fmt.Sprintf("%-*s %-*s %-*s %-*s %-*s %-*s",
		colProto, "PROT",
		colDir, "DIR",
		colLocal, "LOCAL",
		colRemote, "REMOTO / PEER",
		colState, "ESTADO",
		colExtra, "SERV/PROC",
	)
	rows := []string{
		ncFillSpan(hdr, contentW, ncYellowStyle),
		ncPlainStyle.Render(strings.Repeat("─", contentW)),
	}

	for _, s := range socks {
		local := fmt.Sprintf("%s:%d", s.LocalIP, s.LocalPort)
		remote := "*"
		if s.RemoteIP != "" && s.RemoteIP != "0.0.0.0" && s.RemoteIP != "::" {
			remote = fmt.Sprintf("%s:%d", s.RemoteIP, s.RemotePort)
			if s.PeerLabel != "" {
				remote = fmt.Sprintf("%s (%s)", s.PeerLabel, remote)
			}
			if s.IsExternal {
				remote = "[EXT] " + remote
			}
		}
		extra := s.ServiceName
		if s.Process != "" {
			if extra != "" {
				extra += " "
			}
			extra += s.Process
		}
		if extra == "" {
			extra = "-"
		}

		remoteStyle := ncWhiteStyle
		if s.IsExternal {
			remoteStyle = ncYellowStyle
		}
		line := ncDimStyle.Render(fmt.Sprintf("%-*s ", colProto, truncateString(s.Proto, colProto))) +
			ncPlainStyle.Render(fmt.Sprintf("%-*s ", colDir, truncateString(s.Direction, colDir))) +
			ncWhiteStyle.Render(fmt.Sprintf("%-*s ", colLocal, truncateString(local, colLocal))) +
			remoteStyle.Render(fmt.Sprintf("%-*s ", colRemote, truncateString(remote, colRemote))) +
			socketStateStyle(s.State).Render(fmt.Sprintf("%-*s ", colState, truncateString(s.State, colState))) +
			ncDimStyle.Render(truncateString(extra, colExtra))
		rows = append(rows, line)
	}
	return rows
}

func formatCompactCount(n uint64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000.0)
	case n < 1_000_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	default:
		return fmt.Sprintf("%.1fG", float64(n)/1_000_000_000.0)
	}
}

func buildNetTrafficPeersRows(rep *netmon.Report, contentW int) []string {
	if rep == nil {
		return []string{ncDimStyle.Render("Sin datos de tráfico disponibles.")}
	}
	var rows []string

	// Section 1: Interfaces
	rows = append(rows, ncYellowStyle.Render("INTERFACES DE RED"))
	if len(rep.Interfaces) == 0 {
		rows = append(rows, ncDimStyle.Render("  (sin interfaces reportadas)"))
	} else {
		rows = append(rows, ncFillSpan(fmt.Sprintf("%-8s %-10s %-10s %-10s %-10s %-13s %s",
			"IFACE", "RX/s", "TX/s", "RX TOTAL", "TX TOTAL", "PKTS (RX/TX)", "ERR/DROP"), contentW, ncPlainStyle))
		for _, inf := range rep.Interfaces {
			ed := fmt.Sprintf("%d/%d", inf.RxErrors+inf.TxErrors, inf.RxDropped+inf.TxDropped)
			pkts := fmt.Sprintf("%s/%s", formatCompactCount(inf.RxPackets), formatCompactCount(inf.TxPackets))
			st := ncWhiteStyle
			if inf.RxErrors+inf.TxErrors+inf.RxDropped+inf.TxDropped > 0 {
				st = ncYellowStyle
			}
			line := ncWhiteStyle.Render(fmt.Sprintf("%-8s ", truncateString(inf.Name, 8))) +
				ncGreenStyle.Render(fmt.Sprintf("%-10s ", truncateString(docker.FormatRate(inf.RxRateBps), 10))) +
				ncPlainStyle.Render(fmt.Sprintf("%-10s ", truncateString(docker.FormatRate(inf.TxRateBps), 10))) +
				ncWhiteStyle.Render(fmt.Sprintf("%-10s %-10s %-13s ",
					truncateString(docker.FormatBytes(inf.RxBytes), 10),
					truncateString(docker.FormatBytes(inf.TxBytes), 10),
					truncateString(pkts, 13))) +
				st.Render(ed)
			rows = append(rows, line)
		}
	}

	// Sparklines
	if len(rep.RxSparkline) > 0 || len(rep.TxSparkline) > 0 {
		spW := max(10, min(28, contentW-18))
		rows = append(rows, "")
		rows = append(rows, ncGreenStyle.Render("Tendencia RX: ")+RenderSparkline(rep.RxSparkline, 0, spW))
		rows = append(rows, ncPlainStyle.Render("Tendencia TX: ")+RenderSparkline(rep.TxSparkline, 0, spW))
	}

	// Section 2: Aggregated Peers
	rows = append(rows, "")
	rows = append(rows, ncYellowStyle.Render(fmt.Sprintf("PEERS AGREGADOS (%d)", len(rep.Peers))))
	if len(rep.Peers) == 0 {
		rows = append(rows, ncDimStyle.Render("  (sin conexiones activas hacia peers)"))
	} else {
		colPeer := max(18, contentW-36)
		rows = append(rows, ncFillSpan(fmt.Sprintf("%-*s %-4s %-5s %-4s %-4s %s",
			colPeer, "REMOTO / PEER", "DIR", "ESTAB", "TW", "CW", "SERV"), contentW, ncPlainStyle))
		for _, p := range rep.Peers {
			label := p.RemoteIP
			if p.RemotePort > 0 {
				label = fmt.Sprintf("%s:%d", label, p.RemotePort)
			}
			if p.PeerLabel != "" {
				label = fmt.Sprintf("%s (%s)", p.PeerLabel, label)
			}
			if p.IsExternal {
				label = "[EXT] " + label
			}
			dir := "OUT"
			if p.Direction == "INBOUND" {
				dir = "IN"
			} else if p.Direction == "UDP" {
				dir = "UDP"
			}
			pStyle := ncWhiteStyle
			if p.IsExternal {
				pStyle = ncYellowStyle
			}
			cwStyle := ncWhiteStyle
			if p.CloseWait > 0 {
				cwStyle = ncRedStyle
			}
			line := pStyle.Render(fmt.Sprintf("%-*s ", colPeer, truncateString(label, colPeer))) +
				ncPlainStyle.Render(fmt.Sprintf("%-4s %-5d %-4d ", dir, p.Established, p.TimeWait)) +
				cwStyle.Render(fmt.Sprintf("%-4d ", p.CloseWait)) +
				ncDimStyle.Render(fallbackNet(p.ServiceName, "-"))
			rows = append(rows, line)
		}
	}

	// Section 3: Kernel SNMP protocol counters
	if rep.HasSNMP {
		s := rep.SNMP
		rows = append(rows, "")
		rows = append(rows, ncYellowStyle.Render("CONTADORES KERNEL (TCP / UDP / IP / ICMP)"))
		rows = append(rows, ncWhiteStyle.Render(fmt.Sprintf("  TCP : Active=%d  Passive=%d  Estab=%d  Retrans=%d (+%d)  Fail=%d  OutRsts=%d",
			s.TCPActiveOpens, s.TCPPassiveOpens, s.TCPCurrEstab, s.TCPRetransSegs, s.DeltaRetrans, s.TCPAttemptFails, s.TCPOutRsts)))
		rows = append(rows, ncWhiteStyle.Render(fmt.Sprintf("  TCP : InSegs=%d  OutSegs=%d  InErrs=%d  EstabResets=%d",
			s.TCPInSegs, s.TCPOutSegs, s.TCPInErrs, s.TCPEstabResets)))
		rows = append(rows, ncPlainStyle.Render(fmt.Sprintf("  UDP : In=%d  Out=%d  InErr=%d  NoPorts=%d",
			s.UDPInDatagrams, s.UDPOutDatagrams, s.UDPInErrors, s.UDPNoPorts)))
		rows = append(rows, ncPlainStyle.Render(fmt.Sprintf("  IP  : In=%d  Out=%d  InDisc=%d  OutDisc=%d  NoRoute=%d  ICMP In/Out=%d/%d",
			s.IPInReceives, s.IPOutRequests, s.IPInDiscards, s.IPOutDiscards, s.IPOutNoRoutes, s.ICMPInMsgs, s.ICMPOutMsgs)))
	}

	return rows
}

func buildNetTopologyDNSRows(rep *netmon.Report, contentW int) []string {
	if rep == nil {
		return []string{ncDimStyle.Render("Sin información de redes/puertos.")}
	}
	var rows []string

	// Docker Networks
	rows = append(rows, ncYellowStyle.Render(fmt.Sprintf("REDES DOCKER (%d)", len(rep.Networks))))
	if len(rep.Networks) == 0 {
		rows = append(rows, ncDimStyle.Render(fmt.Sprintf("  (modo: %s)", fallbackNet(rep.NetworkMode, "-"))))
	} else {
		for _, n := range rep.Networks {
			internal := ""
			if n.Internal {
				internal = " [internal]"
			}
			rows = append(rows, ncWhiteStyle.Render(fmt.Sprintf("  ● %s (%s)%s  IPv4=%s  GW=%s  Subnet=%s",
				n.Name, fallbackNet(n.Driver, "-"), internal, fallbackNet(n.IPv4, "-"), fallbackNet(n.Gateway, "-"), fallbackNet(n.Subnet, "-"))))
			if n.MAC != "" || n.IPv6 != "" {
				rows = append(rows, ncDimStyle.Render(fmt.Sprintf("    MAC=%s  IPv6=%s", fallbackNet(n.MAC, "-"), fallbackNet(n.IPv6, "-"))))
			}
			if len(n.Aliases) > 0 {
				rows = append(rows, ncPlainStyle.Render("    Aliases: "+strings.Join(n.Aliases, ", ")))
			}
			if len(n.Peers) > 0 {
				rows = append(rows, ncDimStyle.Render("    Vecinos: "+strings.Join(n.Peers, ", ")))
			}
		}
	}

	// Ports vs real sockets
	rows = append(rows, "")
	rows = append(rows, ncYellowStyle.Render(fmt.Sprintf("PUERTOS Y VERIFICACIÓN DE ESCUCHA (%d)", len(rep.Ports))))
	if len(rep.Ports) == 0 {
		rows = append(rows, ncDimStyle.Render("  (sin puertos expuestos ni publicados)"))
	} else {
		for _, p := range rep.Ports {
			mapping := fmt.Sprintf("expuesto %d/%s", p.ContainerPort, p.Proto)
			if p.Published {
				mapping = fmt.Sprintf("%s:%d -> %d/%s", p.HostIP, p.HostPort, p.ContainerPort, p.Proto)
			}
			status := ncDimStyle.Render("? DESCONOCIDO")
			switch p.ListenStatus {
			case "ok":
				status = ncGreenStyle.Render("✔ LISTEN")
			case "loopback_only":
				status = ncRedStyle.Render("⚠ SOLO 127.0.0.1")
			case "not_listening":
				status = ncYellowStyle.Render("✖ SIN ESCUCHA")
			}
			rows = append(rows, ncWhiteStyle.Render(fmt.Sprintf("  %-30s ", mapping))+status)
		}
	}

	// DNS
	rows = append(rows, "")
	rows = append(rows, ncYellowStyle.Render("DNS & RESOLUCIÓN"))
	rows = append(rows, ncWhiteStyle.Render(fmt.Sprintf("  Hostname    : %s", fallbackNet(rep.DNS.Hostname, "-"))))
	if len(rep.DNS.Nameservers) > 0 {
		rows = append(rows, ncPlainStyle.Render("  Nameservers : "+strings.Join(rep.DNS.Nameservers, ", ")))
	}
	if len(rep.DNS.Search) > 0 {
		rows = append(rows, ncPlainStyle.Render("  Search      : "+strings.Join(rep.DNS.Search, ", ")))
	}
	if len(rep.DNS.Options) > 0 {
		rows = append(rows, ncDimStyle.Render("  Options     : "+strings.Join(rep.DNS.Options, ", ")))
	}
	if len(rep.DNS.ExtraHosts) > 0 {
		rows = append(rows, ncDimStyle.Render("  ExtraHosts  : "+strings.Join(rep.DNS.ExtraHosts, ", ")))
	}

	// Routes
	if len(rep.Routes) > 0 {
		rows = append(rows, "")
		rows = append(rows, ncYellowStyle.Render(fmt.Sprintf("TABLA DE RUTAS (%d)", len(rep.Routes))))
		for _, rt := range rep.Routes {
			rows = append(rows, ncWhiteStyle.Render(fmt.Sprintf("  %-18s via %-15s dev %-6s [%s] met=%d",
				rt.CIDR, rt.Gateway, rt.Iface, rt.Flags, rt.Metric)))
		}
	}

	// ARP
	if len(rep.ARP) > 0 {
		rows = append(rows, "")
		rows = append(rows, ncYellowStyle.Render(fmt.Sprintf("VECINOS ARP (%d)", len(rep.ARP))))
		for _, ar := range rep.ARP {
			peer := ""
			if ar.PeerLabel != "" {
				peer = " (" + ar.PeerLabel + ")"
			}
			rows = append(rows, ncPlainStyle.Render(fmt.Sprintf("  %-15s %-17s %-10s %s%s",
				ar.IP, ar.MAC, ar.State, ar.Device, peer)))
		}
	}

	_ = contentW
	return rows
}

func buildNetDiagnosticsRows(rep *netmon.Report, contentW int) []string {
	if rep == nil || len(rep.Findings) == 0 {
		return []string{ncDimStyle.Render("Sin hallazgos disponibles.")}
	}
	var rows []string
	for i, f := range rep.Findings {
		st := ncGreenStyle
		badge := "[OK]"
		switch f.Severity {
		case netmon.SeverityCritical:
			st = ncRedStyle
			badge = "[CRÍTICO]"
		case netmon.SeverityWarning:
			st = ncYellowStyle
			badge = "[ALERTA]"
		case netmon.SeverityInfo:
			st = ncPlainStyle
			badge = "[INFO]"
		}
		rows = append(rows, st.Render(fmt.Sprintf("%d. %s %s", i+1, badge, f.Title)))
		if f.Detail != "" {
			rows = append(rows, ncWhiteStyle.Render("   ↳ "+truncateString(f.Detail, max(20, contentW-5))))
		}
		if f.Recommendation != "" {
			rows = append(rows, ncDimStyle.Render("   ↳ Acción: "+truncateString(f.Recommendation, max(20, contentW-13))))
		}
		rows = append(rows, "")
	}
	return rows
}

func fallbackNet(s, fb string) string {
	if s == "" {
		return fb
	}
	return s
}

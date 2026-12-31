package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/system"
	"github.com/mario-ezquerro/dockeretior/internal/alerts"
	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
	"github.com/mario-ezquerro/dockeretior/internal/compose"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/netmon"
	"github.com/mario-ezquerro/dockeretior/internal/telemetry"
	"github.com/mario-ezquerro/dockeretior/internal/vtscreen"
	"golang.org/x/term"
)

type viewState int

const (
	viewMenu viewState = iota
	viewContainers
	viewCompose
	viewSystemInfo
	viewLogs
	viewInspect
	viewAutoDoctor
	viewDaemon
	viewNotepad
	viewNetwork
)

type tickMsg time.Time

type metricsMsg struct {
	containerID string
	metrics     *docker.ContainerMetrics
	err         error
}

type containersRefreshedMsg struct {
	containers []types.Container
	sysInfo    *system.Info
	err        error
}

type logsFetchedMsg struct {
	containerID string
	logs        string
	err         error
}

type inspectFetchedMsg struct {
	containerID string
	jsonText    string
	err         error
}

type composeCmdFinishedMsg struct {
	output string
	err    error
}

type actionResultMsg struct {
	message string
	err     error
}

type execFinishedMsg struct {
	containerName string
	err           error
}

type auditFinishedMsg struct {
	report *autodoctor.HealthReport
	err    error
}

type alertDispatchedMsg struct {
	sent int
	err  error
}

type pruneFinishedMsg struct {
	freedBytes uint64
	err        error
}

type daemonStatusMsg struct {
	status daemon.Status
}

type daemonActionMsg struct {
	action  string
	message string
	err     error
	status  daemon.Status
}

type daemonPreviewMsg struct {
	tab  int
	text string
	err  error
}

type networkReportMsg struct {
	containerID string
	report      *netmon.Report
	err         error
}

// AppOptions configures initial view, supervisor mode, Notepad state, backdrop snapshot, and injectable controllers.
type AppOptions struct {
	SupervisorMode    bool
	StartInContainers bool
	StartInNotepad    bool
	StartInNetwork    bool
	NotepadFile       string
	SharedNotepad     *NotepadModel
	Background        *vtscreen.Snapshot
	DaemonController  daemon.Controller
	DisableAutoAlerts bool
}

// AppModel is the root Bubble Tea model.
type AppModel struct {
	cli                docker.API
	daemonCtl          daemon.Controller
	daemonStatus       daemon.Status
	daemonBusy         bool
	daemonTab          int // 0=status/logs, 1=/metrics preview
	daemonPreview      string
	daemonScroll       int
	state              viewState
	prevState          viewState
	menuCursor         int
	tickCount          int
	supervisorMode     bool
	cursor             int
	composeCursor      int
	doctorScroll       int
	logScroll          int
	inspectScroll      int
	containers         []types.Container
	filterRunningOnly  bool
	currentMetrics     *docker.ContainerMetrics
	healthReport       *autodoctor.HealthReport
	isAuditing         bool
	isComposeRunning   bool
	currentDir         string
	composeEntries     []compose.FileEntry
	selectedProj       *compose.ComposeProject
	showTopology       bool
	activeLogName      string
	activeLogID        string
	activeLogText      string
	inspectingJSON     string
	composeOutput      string
	sysInfo            system.Info
	statusMsg          string
	confirmDelete      bool
	confirmComposeDown bool
	showHelp           bool
	fullExitRequested  bool
	disableAutoAlerts  bool
	notepad            *NotepadModel
	exitOnNotepadClose bool
	showPortModal      bool
	portInput          []rune
	portAutoStart      bool
	portModalReason    string
	netAnalyzer        *netmon.Analyzer
	netReport          *netmon.Report
	netContainerID     string
	netTab             int
	netFilter          int
	netScroll          int
	netResolveDNS      bool
	netLoading         bool
	bgSnapshot         *vtscreen.Snapshot
	err                error
	width              int
	height             int
}

// ShouldExitSupervisor returns true if the user requested a full termination of the supervisor.
func (m AppModel) ShouldExitSupervisor() bool {
	return m.fullExitRequested
}

// Notepad returns the active Notepad buffer pointer so supervisors can preserve it across toggles.
func (m AppModel) Notepad() *NotepadModel {
	return m.notepad
}

// ResumeForOverlay updates transient overlay metadata (shell snapshot, terminal size, cwd)
// while preserving the entire active view, cursors, scrolls, modals, and Notepad buffer.
func (m AppModel) ResumeForOverlay(currentDir string, bg *vtscreen.Snapshot, width, height int) AppModel {
	m.bgSnapshot = bg
	m.fullExitRequested = false
	if width > 0 {
		m.width = width
	}
	if height > 0 {
		m.height = height
	}
	if currentDir != "" {
		m.currentDir = currentDir
		if m.notepad != nil {
			m.notepad.SetBaseDir(currentDir)
		}
	}
	items := mainMenuItemsForMode(m.supervisorMode)
	if m.menuCursor >= len(items) {
		m.menuCursor = len(items) - 1
	}
	if m.menuCursor < 0 {
		m.menuCursor = 0
	}
	return m
}

// NewApp creates a new AppModel opening on the first-level main menu.
func NewApp(cli docker.API, initialDir string) AppModel {
	return NewAppWithOptions(cli, initialDir, AppOptions{})
}

// NewAppWithMode creates a new AppModel configured for either direct or latent PTY supervisor mode.
func NewAppWithMode(cli docker.API, initialDir string, supervisorMode bool) AppModel {
	return NewAppWithOptions(cli, initialDir, AppOptions{SupervisorMode: supervisorMode})
}

// NewAppWithOptions creates an AppModel with explicit options (useful for CLI flags and tests).
func NewAppWithOptions(cli docker.API, initialDir string, opts AppOptions) AppModel {
	if initialDir == "" {
		initialDir, _ = os.Getwd()
	}

	entries, _ := compose.ScanDirectory(initialDir)

	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		w, h, _ = term.GetSize(int(os.Stdin.Fd()))
	}
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 30
	}

	ctl := opts.DaemonController
	if ctl == nil {
		ctl = daemon.NewSystemManager()
	}

	initialState := viewMenu
	exitOnNotepadClose := false
	if opts.StartInContainers {
		initialState = viewContainers
	} else if opts.StartInNetwork {
		initialState = viewNetwork
	} else if opts.StartInNotepad {
		initialState = viewNotepad
		exitOnNotepadClose = true
	}

	np := opts.SharedNotepad
	if np == nil {
		np = NewNotepad(initialDir)
	} else {
		np.SetBaseDir(initialDir)
	}
	if opts.NotepadFile != "" {
		if err := np.OpenFile(opts.NotepadFile); err != nil {
			np.statusMsg = fmt.Sprintf("❌ Error abriendo %s: %v", opts.NotepadFile, err)
		}
	}

	m := AppModel{
		cli:                cli,
		daemonCtl:          ctl,
		state:              initialState,
		prevState:          viewMenu,
		menuCursor:         1, // Pre-select F2 Contenedores & Métricas
		supervisorMode:     opts.SupervisorMode,
		disableAutoAlerts:  opts.DisableAutoAlerts,
		filterRunningOnly:  true,
		cursor:             0,
		composeCursor:      0,
		currentDir:         initialDir,
		composeEntries:     entries,
		notepad:            np,
		exitOnNotepadClose: exitOnNotepadClose,
		netAnalyzer:        netmon.NewAnalyzer(),
		bgSnapshot:         opts.Background,
		width:              w,
		height:             h,
	}

	for _, e := range entries {
		if !e.IsDir && e.IsCompose {
			proj, _ := compose.ParseComposeFile(e.Path)
			m.selectedProj = proj
			m.showTopology = true
			break
		}
	}

	if cli != nil {
		list, err := cli.ListContainers(context.Background(), false)
		if err == nil && len(list) == 0 {
			allList, errAll := cli.ListContainers(context.Background(), true)
			if errAll == nil && len(allList) > 0 {
				list = allList
				m.filterRunningOnly = false
				m.statusMsg = "Mostrando todos los contenedores."
			}
		}
		m.containers = list
		m.err = err

		info, err := cli.ServerInfo(context.Background())
		if err == nil {
			m.sysInfo = info
		}

		if len(m.containers) > 0 {
			metrics, _ := cli.FetchContainerMetrics(context.Background(), m.containers[0])
			m.currentMetrics = metrics
		}
	}

	return m
}

func (m AppModel) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.tickCmd(),
		m.fetchSelectedMetricsCmd(),
		m.refreshDaemonStatusCmd(),
	}
	if m.healthReport == nil {
		cmds = append(cmds, m.runAuditCmd())
	}
	if m.state == viewNetwork && len(m.containers) > 0 && m.cursor < len(m.containers) {
		cmds = append(cmds, m.fetchNetworkReportCmd(m.containers[m.cursor]))
	}
	return tea.Batch(cmds...)
}

func (m AppModel) tickCmd() tea.Cmd {
	return tea.Tick(1500*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m AppModel) refreshDaemonStatusCmd() tea.Cmd {
	if m.daemonCtl == nil {
		return nil
	}
	ctl := m.daemonCtl
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		return daemonStatusMsg{status: ctl.Status(ctx)}
	}
}

func (m AppModel) daemonActionCmd(action string) tea.Cmd {
	if m.daemonCtl == nil {
		return nil
	}
	ctl := m.daemonCtl
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var msg string
		var err error
		switch action {
		case "start":
			msg, err = ctl.Start(ctx)
		case "stop":
			msg, err = ctl.Stop(ctx)
		case "restart":
			msg, err = ctl.Restart(ctx)
		case "enable":
			msg, err = ctl.Enable(ctx)
		case "disable":
			msg, err = ctl.Disable(ctx)
		case "install":
			msg, err = ctl.Install(ctx)
		case "uninstall":
			msg, err = ctl.Uninstall(ctx)
		}
		return daemonActionMsg{
			action:  action,
			message: msg,
			err:     err,
			status:  ctl.Status(ctx),
		}
	}
}

func (m AppModel) setDaemonPortCmd(rawAddr string, autoStart bool) tea.Cmd {
	if m.daemonCtl == nil {
		return nil
	}
	ctl := m.daemonCtl
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		msg, err := ctl.SetListenAddr(ctx, rawAddr)
		if err == nil && autoStart {
			startMsg, startErr := ctl.Start(ctx)
			if startErr != nil {
				err = startErr
			} else if startMsg != "" {
				msg = msg + " " + startMsg
			}
		}
		return daemonActionMsg{
			action:  "set-port",
			message: msg,
			err:     err,
			status:  ctl.Status(ctx),
		}
	}
}

func (m *AppModel) openPortModal(reason, prefill string, autoStart bool) {
	val := strings.TrimSpace(prefill)
	if strings.HasPrefix(val, ":") {
		val = strings.TrimPrefix(val, ":")
	}
	if val == "" {
		val = "8080"
	}
	m.portModalReason = reason
	m.portInput = []rune(val)
	m.portAutoStart = autoStart
	m.showPortModal = true
}

func (m AppModel) updatePortModal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := strings.ToLower(msg.String())
	switch {
	case msg.Type == tea.KeyEsc || key == "esc":
		m.showPortModal = false
		m.portAutoStart = false
		m.statusMsg = "Cambio de puerto cancelado."
		return m, nil
	case msg.Type == tea.KeyBackspace:
		if len(m.portInput) > 0 {
			m.portInput = m.portInput[:len(m.portInput)-1]
		}
		return m, nil
	case msg.Type == tea.KeyEnter:
		raw := strings.TrimSpace(string(m.portInput))
		norm, err := telemetry.NormalizeListenAddr(raw)
		if err != nil {
			m.portModalReason = fmt.Sprintf("❌ %v", err)
			return m, nil
		}
		autoStart := m.portAutoStart
		m.showPortModal = false
		m.portAutoStart = false
		m.daemonBusy = true
		m.statusMsg = fmt.Sprintf("⚡ Cambiando puerto de telemetría a %s...", norm)
		return m, m.setDaemonPortCmd(norm, autoStart)
	case msg.Type == tea.KeyRunes:
		if len(msg.Runes) > 0 {
			m.portInput = append(m.portInput, msg.Runes...)
		}
		return m, nil
	}
	return m, nil
}

func renderPortModal(reason, input string, width int) string {
	boxW := min(64, max(44, width-6))
	innerW := boxW - 4
	inputStyle := lipgloss.NewStyle().Bold(true).Foreground(NCBlack).Background(NCCyan)
	curStyle := lipgloss.NewStyle().Bold(true).Foreground(NCBlack).Background(NCYellow)
	fieldW := min(28, max(12, innerW-10))
	vis := input
	if len([]rune(vis)) > fieldW-1 {
		r := []rune(vis)
		vis = string(r[len(r)-(fieldW-1):])
	}
	pad := fieldW - 1 - visibleWidth(vis)
	if pad < 0 {
		pad = 0
	}
	field := inputStyle.Render(vis) + curStyle.Render(" ") + inputStyle.Render(makeSpaces(pad))

	lines := []string{
		ncYellowStyle.Render(truncateString(reason, innerW)),
		ncDimStyle.Render("Ejemplos: 8081, 9090, 127.0.0.1:9090"),
		"",
		ncWhiteStyle.Render("Puerto: ") + field,
		"",
		ncDimStyle.Render("[Enter: Aplicar]   [Esc: Cancelar]"),
	}
	return DrawDoubleBox("PUERTO TELEMETRÍA", lines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)
}

func (m AppModel) daemonPreviewCmd(tab int) tea.Cmd {
	if m.daemonCtl == nil {
		return nil
	}
	ctl := m.daemonCtl
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if tab == 1 {
			txt, err := ctl.MetricsPreview(ctx, 120)
			return daemonPreviewMsg{tab: 1, text: txt, err: err}
		}
		txt, err := ctl.Logs(ctx, 60)
		return daemonPreviewMsg{tab: 0, text: txt, err: err}
	}
}

func (m AppModel) runAuditCmd() tea.Cmd {
	if m.cli == nil {
		return nil
	}
	cli := m.cli
	opts := autodoctor.AuditOptions{}
	if m.daemonStatus.Active && !m.daemonStatus.AuthEnabled && telemetry.IsNonLoopbackAddr(m.daemonStatus.ListenAddr) {
		opts.TelemetryExposedAddr = m.daemonStatus.ListenAddr
	}
	return func() tea.Msg {
		rep, err := autodoctor.RunAuditWithOptions(context.Background(), cli, opts)
		return auditFinishedMsg{report: rep, err: err}
	}
}

func (m AppModel) dispatchAlertsCmd(rep *autodoctor.HealthReport) tea.Cmd {
	if m.disableAutoAlerts || rep == nil {
		return nil
	}
	return func() tea.Msg {
		cfg := alerts.LoadAlertConfig("")
		if !cfg.Enabled {
			return alertDispatchedMsg{}
		}
		sent, err := alerts.DispatchReport(context.Background(), cfg, rep, "", 30*time.Minute)
		return alertDispatchedMsg{sent: sent, err: err}
	}
}

func (m AppModel) runPruneCmd() tea.Cmd {
	if m.cli == nil {
		return nil
	}
	cli := m.cli
	return func() tea.Msg {
		freed, err := cli.PruneUnused(context.Background())
		return pruneFinishedMsg{freedBytes: freed, err: err}
	}
}

func (m AppModel) refreshContainersCmd() tea.Cmd {
	if m.cli == nil {
		return nil
	}
	cli := m.cli
	all := !m.filterRunningOnly
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		list, err := cli.ListContainers(ctx, all)
		var infoPtr *system.Info
		if err == nil {
			if info, iErr := cli.ServerInfo(ctx); iErr == nil {
				infoPtr = &info
			}
		}
		return containersRefreshedMsg{containers: list, sysInfo: infoPtr, err: err}
	}
}

func (m AppModel) fetchLogsCmd(containerID string) tea.Cmd {
	if m.cli == nil || containerID == "" {
		return nil
	}
	cli := m.cli
	return func() tea.Msg {
		logs, err := fetchLogs(cli, containerID, "150")
		return logsFetchedMsg{containerID: containerID, logs: logs, err: err}
	}
}

func (m AppModel) inspectContainerCmd(containerID string) tea.Cmd {
	if m.cli == nil || containerID == "" {
		return nil
	}
	cli := m.cli
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		data, err := cli.InspectContainer(ctx, containerID)
		if err != nil {
			return inspectFetchedMsg{containerID: containerID, err: err}
		}
		return inspectFetchedMsg{
			containerID: containerID,
			jsonText:    formatInspectJSON(data),
		}
	}
}

func (m AppModel) runComposeCmd(filePath string, args ...string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out, err := compose.ExecuteCommand(ctx, filePath, args...)
		return composeCmdFinishedMsg{output: out, err: err}
	}
}

func (m AppModel) fetchSelectedMetricsCmd() tea.Cmd {
	if m.cli == nil || len(m.containers) == 0 || m.cursor >= len(m.containers) {
		return nil
	}
	cli := m.cli
	target := m.containers[m.cursor]
	return func() tea.Msg {
		metrics, err := cli.FetchContainerMetrics(context.Background(), target)
		return metricsMsg{
			containerID: target.ID,
			metrics:     metrics,
			err:         err,
		}
	}
}

func (m AppModel) fetchNetworkReportCmd(target types.Container) tea.Cmd {
	if m.cli == nil || m.netAnalyzer == nil || target.ID == "" {
		return nil
	}
	cli := m.cli
	analyzer := m.netAnalyzer
	allCopy := append([]types.Container(nil), m.containers...)
	resolveDNS := m.netResolveDNS
	return func() tea.Msg {
		rep, err := analyzer.AnalyzeContainer(context.Background(), cli, target, allCopy, resolveDNS)
		return networkReportMsg{
			containerID: target.ID,
			report:      rep,
			err:         err,
		}
	}
}

func (m *AppModel) openNetworkView() tea.Cmd {
	m.openSubView(viewNetwork)
	m.netScroll = 0
	if len(m.containers) == 0 {
		m.netReport = nil
		m.netContainerID = ""
		m.netLoading = false
		return nil
	}
	if m.cursor < 0 || m.cursor >= len(m.containers) {
		m.cursor = 0
	}
	target := m.containers[m.cursor]
	m.netContainerID = target.ID
	m.netLoading = true
	return m.fetchNetworkReportCmd(target)
}

func (m *AppModel) openSubView(target viewState) {
	if m.state == viewMenu || m.state == viewContainers {
		m.prevState = m.state
	}
	m.state = target
}

func (m *AppModel) backFromSubView() {
	if m.prevState == viewContainers || m.prevState == viewMenu {
		m.state = m.prevState
		return
	}
	m.state = viewMenu
}

func (m AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case daemonStatusMsg:
		m.daemonStatus = msg.status
		return m, nil

	case daemonActionMsg:
		m.daemonBusy = false
		m.daemonStatus = msg.status
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error daemon (%s): %v", msg.action, msg.err)
		} else if msg.message != "" {
			m.statusMsg = "✔ " + msg.message
		}
		if m.state == viewDaemon {
			return m, m.daemonPreviewCmd(m.daemonTab)
		}
		return m, nil

	case daemonPreviewMsg:
		if msg.tab != m.daemonTab {
			return m, nil
		}
		if msg.err != nil {
			m.daemonPreview = fmt.Sprintf("Error: %v", msg.err)
		} else {
			m.daemonPreview = msg.text
		}
		return m, nil

	case networkReportMsg:
		if msg.containerID != m.netContainerID {
			return m, nil
		}
		m.netLoading = false
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error analizando red: %v", msg.err)
			return m, nil
		}
		m.netReport = msg.report
		return m, nil

	case containersRefreshedMsg:
		if msg.err != nil {
			m.err = msg.err
			m.statusMsg = fmt.Sprintf("Error actualizando contenedores: %v", msg.err)
			return m, nil
		}
		m.err = nil
		m.containers = msg.containers
		if msg.sysInfo != nil {
			m.sysInfo = *msg.sysInfo
		}
		if len(m.containers) == 0 {
			m.cursor = 0
			m.currentMetrics = nil
			return m, nil
		}
		if m.cursor >= len(m.containers) {
			m.cursor = len(m.containers) - 1
		}
		return m, m.fetchSelectedMetricsCmd()

	case logsFetchedMsg:
		if msg.containerID != m.activeLogID {
			return m, nil
		}
		if msg.err != nil {
			m.activeLogText = fmt.Sprintf("Error leyendo logs: %v", msg.err)
			return m, nil
		}
		m.activeLogText = msg.logs
		return m, nil

	case inspectFetchedMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error inspeccionando: %v", msg.err)
			return m, nil
		}
		m.inspectingJSON = msg.jsonText
		m.inspectScroll = 0
		m.state = viewInspect
		return m, nil

	case composeCmdFinishedMsg:
		m.isComposeRunning = false
		if msg.err != nil {
			m.composeOutput = fmt.Sprintf("Error Compose: %v\n%s", msg.err, msg.output)
		} else {
			m.composeOutput = msg.output
		}
		return m, m.refreshContainersCmd()

	case auditFinishedMsg:
		m.isAuditing = false
		if msg.err == nil && msg.report != nil {
			m.healthReport = msg.report
			return m, m.dispatchAlertsCmd(msg.report)
		}
		return m, nil

	case alertDispatchedMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Aviso enviando alerta: %v", msg.err)
		} else if msg.sent > 0 {
			m.statusMsg = fmt.Sprintf("🚨 %d alerta(s) crítica(s) enviadas.", msg.sent)
		}
		return m, nil

	case pruneFinishedMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error liberando espacio (%s liberados): %v", docker.FormatBytes(msg.freedBytes), msg.err)
		} else {
			m.statusMsg = fmt.Sprintf("✔ Espacio liberado con éxito: %s.", docker.FormatBytes(msg.freedBytes))
		}
		m.isAuditing = true
		return m, m.runAuditCmd()

	case tickMsg:
		m.tickCount++
		var cmds []tea.Cmd
		if m.state == viewContainers && !m.confirmDelete && !m.showHelp && m.err == nil {
			cmds = append(cmds, m.fetchSelectedMetricsCmd())
		} else if m.state == viewLogs && m.activeLogID != "" {
			cmds = append(cmds, m.fetchLogsCmd(m.activeLogID))
		} else if m.state == viewNetwork && m.tickCount%2 == 0 && !m.netLoading && len(m.containers) > 0 && m.cursor < len(m.containers) {
			target := m.containers[m.cursor]
			m.netContainerID = target.ID
			m.netLoading = true
			cmds = append(cmds, m.fetchNetworkReportCmd(target))
		} else if (m.state == viewMenu || m.state == viewDaemon) && m.tickCount%3 == 0 && !m.daemonBusy {
			cmds = append(cmds, m.refreshDaemonStatusCmd())
		}
		cmds = append(cmds, m.tickCmd())
		return m, tea.Batch(cmds...)

	case metricsMsg:
		if len(m.containers) > 0 && m.cursor < len(m.containers) {
			if m.containers[m.cursor].ID == msg.containerID && msg.metrics != nil {
				m.currentMetrics = msg.metrics
			}
		}
		return m, nil

	case actionResultMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error: %v", msg.err)
		} else {
			m.statusMsg = msg.message
		}
		return m, m.refreshContainersCmd()

	case execFinishedMsg:
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Sesión exec finalizada con código: %v", msg.err)
		} else {
			m.statusMsg = fmt.Sprintf("✔ Sesión exec en '%s' finalizada.", msg.containerName)
		}
		return m, m.refreshContainersCmd()

	case tea.KeyMsg:
		// Universal full exit (Ctrl+C is reserved for copy-line inside Notepad)
		if msg.Type == tea.KeyCtrlQ || strings.ToLower(msg.String()) == "ctrl+q" {
			m.fullExitRequested = true
			return m, tea.Quit
		}
		if m.state == viewNotepad {
			bodyH := max(5, m.height-5)
			if m.notepad != nil && m.notepad.Update(msg, bodyH) {
				if m.exitOnNotepadClose {
					m.fullExitRequested = !m.supervisorMode
					return m, tea.Quit
				}
				if m.prevState == viewCompose && m.selectedProj != nil && m.notepad.FilePath() == m.selectedProj.FilePath {
					if proj, err := compose.ParseComposeFile(m.selectedProj.FilePath); err == nil {
						m.selectedProj = proj
					}
				}
				m.backFromSubView()
			}
			return m, nil
		}
		if msg.Type == tea.KeyCtrlC {
			m.fullExitRequested = true
			return m, tea.Quit
		}
		if m.showPortModal {
			return m.updatePortModal(msg)
		}

		key := strings.ToLower(msg.String())

		// If delete confirmation dialog is open
		if m.confirmDelete {
			switch key {
			case "y", "enter":
				m.confirmDelete = false
				if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
					cli := m.cli
					target := m.containers[m.cursor]
					name := getContainerName(target)
					return m, func() tea.Msg {
						err := cli.RemoveContainer(context.Background(), target.ID, false)
						if err != nil {
							return actionResultMsg{
								err: fmt.Errorf("no se pudo borrar '%s' (usa 'f' para forzar): %w", name, err),
							}
						}
						return actionResultMsg{
							message: fmt.Sprintf("✔ Contenedor '%s' borrado correctamente.", name),
						}
					}
				}
			case "f":
				m.confirmDelete = false
				if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
					cli := m.cli
					target := m.containers[m.cursor]
					name := getContainerName(target)
					return m, func() tea.Msg {
						err := cli.RemoveContainer(context.Background(), target.ID, true)
						if err != nil {
							return actionResultMsg{
								err: fmt.Errorf("fallo al forzar borrado de '%s': %w", name, err),
							}
						}
						return actionResultMsg{
							message: fmt.Sprintf("✔ Contenedor '%s' forzado y borrado con éxito.", name),
						}
					}
				}
			case "n", "esc", "q":
				m.confirmDelete = false
				m.statusMsg = "Operación de borrado cancelada."
				return m, nil
			}
			return m, nil
		}

		// If Help modal is open
		if m.showHelp {
			if key == "esc" || key == "f1" || key == "?" || key == "q" || key == "enter" {
				m.showHelp = false
				return m, nil
			}
			return m, nil
		}

		// --- FIRST-LEVEL MAIN MENU ---
		if m.state == viewMenu {
			return m.updateMenu(msg, key)
		}

		// --- DAEMON CONTROL CONSOLE ---
		if m.state == viewDaemon {
			return m.updateDaemon(key)
		}

		// --- NETWORK ANALYSIS VIEW ---
		if m.state == viewNetwork {
			return m.updateNetwork(msg, key)
		}

		// Error screen limited controls (allow offline Compose, menu, daemon, or retry)
		if m.err != nil && m.state == viewContainers {
			switch {
			case msg.Type == tea.KeyEsc || key == "esc" || key == "m":
				m.state = viewMenu
				m.statusMsg = ""
				return m, m.refreshDaemonStatusCmd()
			case msg.Type == tea.KeyF10 || key == "f10" || key == "q" || key == "0":
				m.fullExitRequested = !m.supervisorMode
				return m, tea.Quit
			case key == "o":
				m.openSubView(viewDaemon)
				m.daemonScroll = 0
				return m, tea.Batch(m.refreshDaemonStatusCmd(), m.daemonPreviewCmd(m.daemonTab))
			case key == "c":
				m.refreshComposeEntries()
				m.openSubView(viewCompose)
				m.composeCursor = 0
				return m, nil
			case key == "r" || msg.Type == tea.KeyF5 || key == "f5":
				return m, m.refreshContainersCmd()
			}
			return m, nil
		}

		// Sub-view: System Info
		if m.state == viewSystemInfo {
			if key == "q" || key == "esc" || key == "d" || key == "enter" {
				m.backFromSubView()
			}
			return m, nil
		}

		// Sub-view: Inspect (scrollable)
		if m.state == viewInspect {
			switch key {
			case "q", "esc", "enter":
				m.state = viewContainers
			case "up", "k":
				if m.inspectScroll > 0 {
					m.inspectScroll--
				}
			case "down", "j":
				m.inspectScroll++
			case "pgup":
				m.inspectScroll = max(0, m.inspectScroll-10)
			case "pgdown":
				m.inspectScroll += 10
			}
			return m, nil
		}

		// Sub-view: Logs (scrollable)
		if m.state == viewLogs {
			switch key {
			case "q", "esc":
				m.state = viewContainers
				return m, nil
			case "r", "f5":
				return m, m.fetchLogsCmd(m.activeLogID)
			case "up", "k":
				if m.logScroll > 0 {
					m.logScroll--
				}
			case "down", "j":
				m.logScroll++
			case "pgup":
				m.logScroll = max(0, m.logScroll-10)
			case "pgdown":
				m.logScroll += 10
			}
			return m, nil
		}

		// Sub-view: Compose
		if m.state == viewCompose {
			if m.confirmComposeDown && key != "d" {
				m.confirmComposeDown = false
			}
			if key == "q" || key == "esc" {
				if m.composeOutput != "" {
					m.composeOutput = ""
					return m, nil
				}
				if m.showTopology {
					m.showTopology = false
					return m, nil
				}
				m.backFromSubView()
				return m, nil
			}
			if key == "t" || key == "tab" {
				m.showTopology = !m.showTopology
				return m, nil
			}
			if key == "enter" && len(m.composeEntries) > 0 && m.composeCursor < len(m.composeEntries) {
				selected := m.composeEntries[m.composeCursor]
				if selected.IsDir {
					m.currentDir = selected.Path
					m.refreshComposeEntries()
					m.composeCursor = 0
				} else {
					proj, err := compose.ParseComposeFile(selected.Path)
					if err == nil {
						m.selectedProj = proj
						m.showTopology = true
						m.statusMsg = fmt.Sprintf("Stack cargado: %s (%d servicios)", selected.Name, len(proj.Services))
					} else {
						m.statusMsg = fmt.Sprintf("Error al leer YAML: %v", err)
					}
				}
				return m, nil
			}
			if key == "u" && m.selectedProj != nil && !m.isComposeRunning {
				m.confirmComposeDown = false
				m.isComposeRunning = true
				m.statusMsg = fmt.Sprintf("⚡ Ejecutando docker compose up -d (%s)...", m.selectedProj.FileName)
				return m, m.runComposeCmd(m.selectedProj.FilePath, "up", "-d")
			}
			if key == "d" && m.selectedProj != nil && !m.isComposeRunning {
				if !m.confirmComposeDown {
					m.confirmComposeDown = true
					m.statusMsg = "Confirma Compose down: pulsa d otra vez; Esc cancela."
					return m, nil
				}
				m.confirmComposeDown = false
				m.isComposeRunning = true
				m.statusMsg = fmt.Sprintf("⚡ Ejecutando docker compose down (%s)...", m.selectedProj.FileName)
				return m, m.runComposeCmd(m.selectedProj.FilePath, "down")
			}
			if msg.Type == tea.KeyF4 || key == "f4" || key == "e" {
				targetPath := ""
				if !m.showTopology && len(m.composeEntries) > 0 && m.composeCursor < len(m.composeEntries) && !m.composeEntries[m.composeCursor].IsDir {
					targetPath = m.composeEntries[m.composeCursor].Path
				} else if m.selectedProj != nil && m.selectedProj.FilePath != "" {
					targetPath = m.selectedProj.FilePath
				} else if len(m.composeEntries) > 0 && m.composeCursor < len(m.composeEntries) && !m.composeEntries[m.composeCursor].IsDir {
					targetPath = m.composeEntries[m.composeCursor].Path
				}
				if targetPath != "" && m.notepad != nil {
					if err := m.notepad.OpenFile(targetPath); err != nil {
						m.statusMsg = fmt.Sprintf("❌ Error abriendo en Notepad: %v", err)
						return m, nil
					}
					m.prevState = viewCompose
					m.state = viewNotepad
					return m, nil
				}
				m.statusMsg = "Selecciona un archivo YAML para editar con [F4/e]."
				return m, nil
			}
			if (key == "up" || key == "k") && m.composeCursor > 0 {
				m.composeCursor--
				return m, nil
			}
			if (key == "down" || key == "j") && m.composeCursor < len(m.composeEntries)-1 {
				m.composeCursor++
				return m, nil
			}
			return m, nil
		}

		// Sub-view: AutoDoctor
		if m.state == viewAutoDoctor {
			switch key {
			case "q", "esc", "a":
				m.backFromSubView()
				return m, nil
			case "r", "f5":
				if m.cli == nil {
					m.statusMsg = "⚠️ Docker no conectado."
					return m, nil
				}
				m.isAuditing = true
				m.statusMsg = "⚡ Analizando salud del servidor..."
				return m, m.runAuditCmd()
			case "c":
				if m.cli == nil {
					m.statusMsg = "⚠️ Docker no conectado."
					return m, nil
				}
				m.statusMsg = "⚡ Limpiando imágenes dangling y caché de construcción..."
				return m, m.runPruneCmd()
			case "up", "k":
				if m.doctorScroll > 0 {
					m.doctorScroll--
				}
			case "down", "j":
				m.doctorScroll++
			case "pgup":
				m.doctorScroll = max(0, m.doctorScroll-10)
			case "pgdown":
				m.doctorScroll += 10
			}
			return m, nil
		}

		// --- MAIN CONTAINERS DASHBOARD KEY HANDLERS ---

		if msg.Type == tea.KeyF1 || key == "f1" || key == "?" || key == "1" {
			m.showHelp = true
			return m, nil
		}
		if msg.Type == tea.KeyF2 || key == "f2" || key == "f" || key == "2" {
			m.filterRunningOnly = !m.filterRunningOnly
			if m.filterRunningOnly {
				m.statusMsg = "Filtro: Mostrando únicamente contenedores en ejecución."
			} else {
				m.statusMsg = "Filtro: Mostrando todos los contenedores (activos y detenidos)."
			}
			return m, m.refreshContainersCmd()
		}
		if msg.Type == tea.KeyF3 || key == "f3" || key == "l" || key == "3" {
			if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
				c := m.containers[m.cursor]
				m.activeLogName = getContainerName(c)
				m.activeLogID = c.ID
				m.activeLogText = "Cargando logs..."
				m.logScroll = 0
				m.state = viewLogs
				return m, m.fetchLogsCmd(c.ID)
			}
			return m, nil
		}
		if msg.Type == tea.KeyF4 || key == "f4" || key == "e" || key == "4" {
			if len(m.containers) == 0 || m.cursor >= len(m.containers) {
				m.statusMsg = "⚠️ Ningún contenedor seleccionado."
				return m, nil
			}
			target := m.containers[m.cursor]
			name := getContainerName(target)
			if strings.ToLower(target.State) != "running" {
				m.statusMsg = fmt.Sprintf("⚠️ El contenedor '%s' está detenido. Inícialo con [F6] primero.", name)
				return m, nil
			}
			if m.supervisorMode {
				m.statusMsg = fmt.Sprintf("Modo supervisor: pulsa Ctrl+\\ y ejecuta 'docker exec -it %s sh' (o abre dockeretior directo).", name)
				return m, nil
			}
			c := exec.Command("sh", "-c",
				`if docker exec "$1" which bash >/dev/null 2>&1; then exec docker exec -it "$1" /bin/bash; else exec docker exec -it "$1" /bin/sh; fi`,
				"_", target.ID,
			)
			c.Stdin = os.Stdin
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr
			return m, tea.ExecProcess(c, func(err error) tea.Msg {
				return execFinishedMsg{containerName: name, err: err}
			})
		}
		if msg.Type == tea.KeyF5 || key == "f5" || key == "r" || key == "5" {
			if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
				cli := m.cli
				target := m.containers[m.cursor]
				name := getContainerName(target)
				m.statusMsg = fmt.Sprintf("⚡ Reiniciando '%s'...", name)
				return m, func() tea.Msg {
					err := cli.RestartContainer(context.Background(), target.ID)
					if err != nil {
						return actionResultMsg{err: fmt.Errorf("fallo al reiniciar '%s': %w", name, err)}
					}
					return actionResultMsg{message: fmt.Sprintf("✔ Contenedor '%s' reiniciado con éxito.", name)}
				}
			}
			return m, nil
		}
		if msg.Type == tea.KeyF6 || key == "f6" || key == "s" || key == "6" {
			if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
				cli := m.cli
				target := m.containers[m.cursor]
				name := getContainerName(target)
				if strings.ToLower(target.State) == "running" {
					m.statusMsg = fmt.Sprintf("⚡ Deteniendo '%s'...", name)
					return m, func() tea.Msg {
						err := cli.StopContainer(context.Background(), target.ID)
						if err != nil {
							return actionResultMsg{err: fmt.Errorf("fallo al detener '%s': %w", name, err)}
						}
						return actionResultMsg{message: fmt.Sprintf("✔ Contenedor '%s' detenido.", name)}
					}
				}
				m.statusMsg = fmt.Sprintf("⚡ Iniciando '%s'...", name)
				return m, func() tea.Msg {
					err := cli.StartContainer(context.Background(), target.ID)
					if err != nil {
						return actionResultMsg{err: fmt.Errorf("fallo al iniciar '%s': %w", name, err)}
					}
					return actionResultMsg{message: fmt.Sprintf("✔ Contenedor '%s' iniciado.", name)}
				}
			}
			return m, nil
		}
		if msg.Type == tea.KeyF7 || key == "f7" || key == "p" || key == "7" {
			if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
				cli := m.cli
				target := m.containers[m.cursor]
				name := getContainerName(target)
				if strings.ToLower(target.State) == "paused" {
					m.statusMsg = fmt.Sprintf("⚡ Reanudando '%s'...", name)
					return m, func() tea.Msg {
						err := cli.UnpauseContainer(context.Background(), target.ID)
						if err != nil {
							return actionResultMsg{err: fmt.Errorf("fallo al reanudar '%s': %w", name, err)}
						}
						return actionResultMsg{message: fmt.Sprintf("✔ Contenedor '%s' reanudado.", name)}
					}
				}
				m.statusMsg = fmt.Sprintf("⚡ Pausando '%s'...", name)
				return m, func() tea.Msg {
					err := cli.PauseContainer(context.Background(), target.ID)
					if err != nil {
						return actionResultMsg{err: fmt.Errorf("fallo al pausar '%s': %w", name, err)}
					}
					return actionResultMsg{message: fmt.Sprintf("✔ Contenedor '%s' pausado.", name)}
				}
			}
			return m, nil
		}
		if msg.Type == tea.KeyF8 || key == "f8" || key == "x" || key == "8" {
			if len(m.containers) > 0 && m.cursor < len(m.containers) {
				m.confirmDelete = true
			}
			return m, nil
		}
		if msg.Type == tea.KeyF9 || key == "f9" || key == "i" || key == "9" {
			if m.cli != nil && len(m.containers) > 0 && m.cursor < len(m.containers) {
				target := m.containers[m.cursor]
				m.statusMsg = "Cargando inspección JSON..."
				return m, m.inspectContainerCmd(target.ID)
			}
			return m, nil
		}
		if msg.Type == tea.KeyEsc || key == "esc" {
			m.state = viewMenu
			m.statusMsg = ""
			return m, m.refreshDaemonStatusCmd()
		}
		if msg.Type == tea.KeyF10 || key == "f10" || key == "q" || key == "0" {
			m.fullExitRequested = !m.supervisorMode
			return m, tea.Quit
		}
		if key == "a" {
			m.openSubView(viewAutoDoctor)
			m.doctorScroll = 0
			if m.healthReport == nil && !m.isAuditing && m.cli != nil {
				m.isAuditing = true
				return m, m.runAuditCmd()
			}
			return m, nil
		}
		if key == "c" {
			m.refreshComposeEntries()
			m.openSubView(viewCompose)
			m.composeCursor = 0
			return m, nil
		}
		if key == "d" {
			m.openSubView(viewSystemInfo)
			return m, nil
		}
		if key == "m" {
			m.state = viewMenu
			m.statusMsg = ""
			return m, m.refreshDaemonStatusCmd()
		}
		if key == "o" {
			m.openSubView(viewDaemon)
			m.daemonScroll = 0
			return m, tea.Batch(m.refreshDaemonStatusCmd(), m.daemonPreviewCmd(m.daemonTab))
		}
		if key == "n" && m.notepad != nil {
			m.openSubView(viewNotepad)
			return m, nil
		}
		if key == "w" {
			return m, m.openNetworkView()
		}

		switch key {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
				m.statusMsg = ""
				return m, m.fetchSelectedMetricsCmd()
			}
		case "down", "j":
			if m.cursor < len(m.containers)-1 {
				m.cursor++
				m.statusMsg = ""
				return m, m.fetchSelectedMetricsCmd()
			}
		}
	}

	return m, nil
}

func (m AppModel) updateMenu(msg tea.KeyMsg, key string) (tea.Model, tea.Cmd) {
	items := mainMenuItemsForMode(m.supervisorMode)
	switch {
	case m.supervisorMode && (msg.Type == tea.KeyF9 || key == "f9" || key == "x"):
		m.fullExitRequested = true
		return m, tea.Quit
	case msg.Type == tea.KeyF10 || key == "q" || key == "esc" || key == "f10" || key == "0":
		m.fullExitRequested = !m.supervisorMode
		return m, tea.Quit
	case msg.Type == tea.KeyUp || key == "up" || key == "k":
		if m.menuCursor > 0 {
			m.menuCursor--
		}
		return m, nil
	case msg.Type == tea.KeyDown || key == "down" || key == "j":
		if m.menuCursor < len(items)-1 {
			m.menuCursor++
		}
		return m, nil
	case msg.Type == tea.KeyEnter || key == "enter":
		return m.activateMenuItem(m.menuCursor)
	case msg.Type == tea.KeyF1 || key == "f1" || key == "?":
		return m.activateMenuItem(0)
	case msg.Type == tea.KeyF2 || key == "f2" || key == "1":
		return m.activateMenuItem(1)
	case msg.Type == tea.KeyF3 || key == "f3" || key == "2" || key == "n":
		return m.activateMenuItem(2)
	case msg.Type == tea.KeyF4 || key == "f4" || key == "3" || key == "o":
		return m.activateMenuItem(3)
	case msg.Type == tea.KeyF5 || key == "f5" || key == "4" || key == "a":
		return m.activateMenuItem(4)
	case msg.Type == tea.KeyF6 || key == "f6" || key == "5" || key == "c":
		return m.activateMenuItem(5)
	case msg.Type == tea.KeyF7 || key == "f7" || key == "6" || key == "d":
		return m.activateMenuItem(6)
	case msg.Type == tea.KeyF8 || key == "f8" || key == "7" || key == "w":
		return m.activateMenuItem(7)
	case key == "s":
		if !m.daemonStatus.Active && m.daemonStatus.PortOccupied {
			sug := m.daemonStatus.SuggestedAddr
			if sug == "" {
				sug = ":8081"
			}
			m.openPortModal(fmt.Sprintf("Puerto %s ocupado. Elige otro puerto libre:", m.daemonStatus.ListenAddr), sug, true)
			return m, nil
		}
		action := "start"
		if m.daemonStatus.Active {
			action = "stop"
		}
		m.daemonBusy = true
		m.statusMsg = fmt.Sprintf("⚡ Ejecutando %s en daemon OpenTelemetry...", action)
		return m, m.daemonActionCmd(action)
	case key == "p":
		prefill := m.daemonStatus.ListenAddr
		reason := "Configura el puerto o dirección HTTP de telemetría:"
		if m.daemonStatus.PortOccupied && m.daemonStatus.SuggestedAddr != "" {
			prefill = m.daemonStatus.SuggestedAddr
			reason = fmt.Sprintf("Puerto %s ocupado. Elige otro puerto libre:", m.daemonStatus.ListenAddr)
		}
		m.openPortModal(reason, prefill, false)
		return m, nil
	case key == "r":
		m.daemonBusy = true
		m.statusMsg = "⚡ Reiniciando daemon OpenTelemetry..."
		return m, m.daemonActionCmd("restart")
	case key == "e":
		action := "enable"
		if m.daemonStatus.Enabled {
			action = "disable"
		}
		m.daemonBusy = true
		m.statusMsg = fmt.Sprintf("⚡ Ejecutando %s en daemon OpenTelemetry...", action)
		return m, m.daemonActionCmd(action)
	case key == "i":
		m.daemonBusy = true
		m.statusMsg = "⚡ Instalando unidad systemd..."
		return m, m.daemonActionCmd("install")
	case key == "f":
		return m, m.refreshDaemonStatusCmd()
	}
	return m, nil
}

func (m AppModel) activateMenuItem(idx int) (tea.Model, tea.Cmd) {
	m.statusMsg = ""
	switch idx {
	case 0: // F1 Ayuda
		m.showHelp = true
		return m, nil
	case 1: // F2 Contenedores
		m.state = viewContainers
		return m, m.fetchSelectedMetricsCmd()
	case 2: // F3 Notepad
		if m.notepad != nil {
			m.openSubView(viewNotepad)
		}
		return m, nil
	case 3: // F4 Daemon OpenTelemetry
		m.openSubView(viewDaemon)
		m.daemonScroll = 0
		return m, tea.Batch(m.refreshDaemonStatusCmd(), m.daemonPreviewCmd(m.daemonTab))
	case 4: // F5 AutoDoctor
		m.openSubView(viewAutoDoctor)
		m.doctorScroll = 0
		if m.healthReport == nil && !m.isAuditing && m.cli != nil {
			m.isAuditing = true
			return m, m.runAuditCmd()
		}
		return m, nil
	case 5: // F6 Docker Compose
		m.refreshComposeEntries()
		m.openSubView(viewCompose)
		m.composeCursor = 0
		return m, nil
	case 6: // F7 System Info
		m.openSubView(viewSystemInfo)
		return m, nil
	case 7: // F8 Análisis de Red
		return m, m.openNetworkView()
	case 8: // Supervisor: F9 Salir y Quitar Residente; Directo: Esc/F10 Salir
		m.fullExitRequested = true
		return m, tea.Quit
	case 9: // Supervisor: F10 Ocultar (Seguir Residente)
		m.fullExitRequested = false
		return m, tea.Quit
	}
	return m, nil
}

func (m AppModel) updateNetwork(msg tea.KeyMsg, key string) (tea.Model, tea.Cmd) {
	switch {
	case key == "esc" || key == "q" || key == "w":
		m.backFromSubView()
		return m, nil
	case key == "1":
		m.netTab = 0
		m.netScroll = 0
		return m, nil
	case key == "2":
		m.netTab = 1
		m.netScroll = 0
		return m, nil
	case key == "3":
		m.netTab = 2
		m.netScroll = 0
		return m, nil
	case key == "4":
		m.netTab = 3
		m.netScroll = 0
		return m, nil
	case msg.Type == tea.KeyTab || key == "tab":
		m.netTab = (m.netTab + 1) % 4
		m.netScroll = 0
		return m, nil
	case key == "f":
		m.netFilter = (m.netFilter + 1) % len(netFilterLabels)
		m.netScroll = 0
		m.statusMsg = fmt.Sprintf("Filtro de sockets: %s", netFilterName(m.netFilter))
		return m, nil
	case key == "d":
		m.netResolveDNS = !m.netResolveDNS
		if m.netResolveDNS {
			m.statusMsg = "Resolución inversa DNS (PTR): ACTIVADA"
		} else {
			m.statusMsg = "Resolución inversa DNS (PTR): DESACTIVADA"
		}
		if len(m.containers) > 0 && m.cursor < len(m.containers) {
			target := m.containers[m.cursor]
			m.netContainerID = target.ID
			m.netLoading = true
			return m, m.fetchNetworkReportCmd(target)
		}
		return m, nil
	case key == "r" || msg.Type == tea.KeyF5 || key == "f5":
		if len(m.containers) > 0 && m.cursor < len(m.containers) {
			target := m.containers[m.cursor]
			m.netContainerID = target.ID
			m.netLoading = true
			m.statusMsg = fmt.Sprintf("Actualizando análisis de red de '%s'...", getContainerName(target))
			return m, m.fetchNetworkReportCmd(target)
		}
		return m, nil
	case msg.Type == tea.KeyLeft || key == "left" || key == "[":
		if len(m.containers) > 1 {
			m.cursor--
			if m.cursor < 0 {
				m.cursor = len(m.containers) - 1
			}
			m.netScroll = 0
			m.netReport = nil
			target := m.containers[m.cursor]
			m.netContainerID = target.ID
			m.netLoading = true
			return m, m.fetchNetworkReportCmd(target)
		}
		return m, nil
	case msg.Type == tea.KeyRight || key == "right" || key == "]":
		if len(m.containers) > 1 {
			m.cursor = (m.cursor + 1) % len(m.containers)
			m.netScroll = 0
			m.netReport = nil
			target := m.containers[m.cursor]
			m.netContainerID = target.ID
			m.netLoading = true
			return m, m.fetchNetworkReportCmd(target)
		}
		return m, nil
	case msg.Type == tea.KeyUp || key == "up" || key == "k":
		if m.netScroll > 0 {
			m.netScroll--
		}
		return m, nil
	case msg.Type == tea.KeyDown || key == "down" || key == "j":
		m.netScroll++
		return m, nil
	case msg.Type == tea.KeyPgUp || key == "pgup":
		m.netScroll = max(0, m.netScroll-10)
		return m, nil
	case msg.Type == tea.KeyPgDown || key == "pgdown":
		m.netScroll += 10
		return m, nil
	}
	return m, nil
}

func (m AppModel) updateDaemon(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q", "esc":
		m.backFromSubView()
		return m, nil
	case "s":
		if !m.daemonStatus.Active && m.daemonStatus.PortOccupied {
			sug := m.daemonStatus.SuggestedAddr
			if sug == "" {
				sug = ":8081"
			}
			m.openPortModal(fmt.Sprintf("Puerto %s ocupado. Elige otro puerto libre:", m.daemonStatus.ListenAddr), sug, true)
			return m, nil
		}
		m.daemonBusy = true
		m.statusMsg = "⚡ Iniciando daemon OpenTelemetry..."
		return m, m.daemonActionCmd("start")
	case "p":
		prefill := m.daemonStatus.ListenAddr
		reason := "Configura el puerto o dirección HTTP de telemetría:"
		if m.daemonStatus.PortOccupied && m.daemonStatus.SuggestedAddr != "" {
			prefill = m.daemonStatus.SuggestedAddr
			reason = fmt.Sprintf("Puerto %s ocupado. Elige otro puerto libre:", m.daemonStatus.ListenAddr)
		}
		m.openPortModal(reason, prefill, false)
		return m, nil
	case "x":
		m.daemonBusy = true
		m.statusMsg = "⚡ Deteniendo daemon OpenTelemetry..."
		return m, m.daemonActionCmd("stop")
	case "r":
		m.daemonBusy = true
		m.statusMsg = "⚡ Reiniciando daemon OpenTelemetry..."
		return m, m.daemonActionCmd("restart")
	case "e":
		m.daemonBusy = true
		m.statusMsg = "⚡ Habilitando arranque automático..."
		return m, m.daemonActionCmd("enable")
	case "d":
		m.daemonBusy = true
		m.statusMsg = "⚡ Deshabilitando arranque automático..."
		return m, m.daemonActionCmd("disable")
	case "i":
		m.daemonBusy = true
		m.statusMsg = "⚡ Instalando unidad systemd..."
		return m, m.daemonActionCmd("install")
	case "u":
		m.daemonBusy = true
		m.statusMsg = "⚡ Desinstalando unidad systemd..."
		return m, m.daemonActionCmd("uninstall")
	case "f", "f5":
		m.statusMsg = "Actualizando estado del daemon..."
		return m, tea.Batch(m.refreshDaemonStatusCmd(), m.daemonPreviewCmd(m.daemonTab))
	case "l", "tab":
		m.daemonTab = 1 - m.daemonTab
		m.daemonScroll = 0
		m.daemonPreview = "Cargando..."
		return m, m.daemonPreviewCmd(m.daemonTab)
	case "up", "k":
		if m.daemonScroll > 0 {
			m.daemonScroll--
		}
	case "down", "j":
		m.daemonScroll++
	case "pgup":
		m.daemonScroll = max(0, m.daemonScroll-10)
	case "pgdown":
		m.daemonScroll += 10
	}
	return m, nil
}

func (m *AppModel) refreshComposeEntries() {
	entries, err := compose.ScanDirectory(m.currentDir)
	if err == nil {
		m.composeEntries = entries
	}
}

func (m AppModel) View() string {
	if m.err != nil && m.state == viewContainers {
		w := max(50, m.width)
		h := max(15, m.height)
		hdr := ncFillSpan(" DOCKERETIOR │ Docker Offline ", w, ncTopBarStyle)
		msgBox := DrawDoubleBox("ERROR DE CONEXIÓN", []string{
			ncRedStyle.Render("No se pudo conectar con Docker Daemon:"),
			ncWhiteStyle.Render(fmt.Sprintf("%v", m.err)),
			"",
			ncDimStyle.Render("Usa [m] Menú Principal, [o] Daemon OTel, [c] Compose offline o [r] Reintentar."),
		}, min(70, w-4), 0, NCYellow, NCBrightCyan, NCBlue)
		ftr := RenderNCFunctionBar([]BottomBarItem{
			{Key: "m", Label: "Menú"},
			{Key: "o", Label: "Daemon"},
			{Key: "c", Label: "Compose"},
			{Key: "r", Label: "Reintent"},
			{Key: "F10", Label: "Salir"},
		}, w)
		return fitModalFrameBg(hdr, msgBox, ftr, w, h, NCBlue)
	}

	switch m.state {
	case viewMenu:
		if m.showPortModal {
			w := max(50, m.width)
			h := max(15, m.height)
			ftr := RenderNCFunctionBar([]BottomBarItem{
				{Key: "Enter", Label: "Aplicar"},
				{Key: "Esc", Label: "Cancelar"},
			}, w)
			return fitModalFrameOverlay(renderPortModal(m.portModalReason, string(m.portInput), w), ftr, m.bgSnapshot, w, h)
		}
		if m.showHelp {
			w := max(50, m.width)
			h := max(15, m.height)
			ftr := RenderNCFunctionBar([]BottomBarItem{
				{Key: "Esc/F1", Label: "Cerrar Ayuda"},
			}, w)
			return fitModalFrameOverlay(RenderHelpModal(w), ftr, m.bgSnapshot, w, h)
		}
		return renderMainMenuView(
			m.menuCursor,
			m.daemonStatus,
			m.daemonBusy,
			m.healthReport,
			len(m.containers),
			m.err,
			m.statusMsg,
			m.supervisorMode,
			m.bgSnapshot,
			m.width,
			m.height,
		)
	case viewNotepad:
		if m.notepad != nil {
			return m.notepad.View(m.width, m.height)
		}
		return ""
	case viewNetwork:
		return renderNetworkView(
			m.netReport,
			m.netLoading,
			m.cursor,
			len(m.containers),
			m.netTab,
			m.netFilter,
			m.netResolveDNS,
			m.netScroll,
			m.statusMsg,
			m.width,
			m.height,
		)
	case viewDaemon:
		if m.showPortModal {
			w := max(50, m.width)
			h := max(15, m.height)
			hdr := ncFillSpan(" DAEMON OPENTELEMETRY │ Puerto de Telemetría ", w, ncTopBarStyle)
			ftr := RenderNCFunctionBar([]BottomBarItem{
				{Key: "Enter", Label: "Aplicar"},
				{Key: "Esc", Label: "Cancelar"},
			}, w)
			return fitModalFrameBg(hdr, renderPortModal(m.portModalReason, string(m.portInput), w), ftr, w, h, NCBlue)
		}
		return renderDaemonView(
			m.daemonStatus,
			m.daemonBusy,
			m.daemonTab,
			m.daemonPreview,
			m.daemonScroll,
			m.statusMsg,
			m.width,
			m.height,
		)
	case viewContainers:
		return renderContainersDashboard(
			m.containers,
			m.cursor,
			m.currentMetrics,
			m.healthReport,
			m.filterRunningOnly,
			m.statusMsg,
			m.confirmDelete,
			m.showHelp,
			m.width,
			m.height,
		)
	case viewInspect:
		return renderInspectView(m.inspectingJSON, m.inspectScroll, m.width, m.height)
	case viewLogs:
		return renderLogsView(m.activeLogName, m.activeLogText, m.logScroll, m.width, m.height)
	case viewCompose:
		return renderComposeView(m.currentDir, m.composeEntries, m.selectedProj, m.composeCursor, m.showTopology, m.statusMsg, m.composeOutput, m.width, m.height)
	case viewSystemInfo:
		return renderSystemInfoView(m.sysInfo, m.width, m.height)
	case viewAutoDoctor:
		return renderAutoDoctorView(m.healthReport, m.isAuditing, m.statusMsg, m.doctorScroll, m.width, m.height)
	}

	return ""
}

func renderSystemInfoView(info system.Info, width int, height int) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}
	header := ncFillSpan(" INFORMACIÓN DEL DOCKER DAEMON & HOST ", width, ncTopBarStyle)
	row := func(label, val string) string {
		return ncYellowStyle.Render(fmt.Sprintf(" %-24s", label)) + ncWhiteStyle.Render(": "+val)
	}
	boxLines := []string{
		row("Docker Server Version", info.ServerVersion),
		row("Sistema Operativo", info.OperatingSystem),
		row("Kernel & Arquitectura", fmt.Sprintf("%s (%s)", info.KernelVersion, info.Architecture)),
		row("Contenedores Totales", fmt.Sprintf("%d (Run: %d, Paused: %d, Stopped: %d)",
			info.Containers, info.ContainersRunning, info.ContainersPaused, info.ContainersStopped)),
		row("Imágenes Locales", fmt.Sprintf("%d", info.Images)),
		row("Storage Driver", info.Driver),
		row("Recursos Host", fmt.Sprintf("%d CPUs │ %.2f GB RAM", info.NCPU, float64(info.MemTotal)/(1024*1024*1024))),
	}
	boxHeight := height - 2
	if boxHeight < 6 {
		boxHeight = 6
	}
	box := DrawDoubleBox("DOCKER ENGINE & HOST", boxLines, width, boxHeight, NCYellow, NCBrightCyan, NCBlue)
	footer := RenderNCFunctionBar([]BottomBarItem{
		{Key: "Esc/q/d", Label: "Volver"},
	}, width)
	return header + "\n" + box + "\n" + footer
}

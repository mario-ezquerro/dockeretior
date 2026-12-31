package tui

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/system"
	"github.com/mario-ezquerro/dockeretior/internal/compose"
	"github.com/mario-ezquerro/dockeretior/internal/daemon"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/vtscreen"
)

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0644)
}

type stubDockerAPI struct {
	containers  []types.Container
	stopCalls   int
	startCalls  int
	logsText    string
	inspect     types.ContainerJSON
	inspects    map[string]types.ContainerJSON
	networks    []types.NetworkResource
	execOutputs map[string]string
	execFn      func(ctx context.Context, id string, cmd []string) (string, error)
}

func (s *stubDockerAPI) ListContainers(context.Context, bool) ([]types.Container, error) {
	return s.containers, nil
}
func (s *stubDockerAPI) RestartContainer(context.Context, string) error { return nil }
func (s *stubDockerAPI) StopContainer(context.Context, string) error {
	s.stopCalls++
	return nil
}
func (s *stubDockerAPI) StartContainer(context.Context, string) error {
	s.startCalls++
	return nil
}
func (s *stubDockerAPI) PauseContainer(context.Context, string) error   { return nil }
func (s *stubDockerAPI) UnpauseContainer(context.Context, string) error { return nil }
func (s *stubDockerAPI) RemoveContainer(context.Context, string, bool) error {
	return nil
}
func (s *stubDockerAPI) InspectContainer(_ context.Context, id string) (types.ContainerJSON, error) {
	if s.inspects != nil {
		if v, ok := s.inspects[id]; ok {
			return v, nil
		}
	}
	return s.inspect, nil
}
func (s *stubDockerAPI) ListNetworks(context.Context) ([]types.NetworkResource, error) {
	return s.networks, nil
}
func (s *stubDockerAPI) ExecCommand(ctx context.Context, id string, cmd []string) (string, error) {
	if s.execFn != nil {
		return s.execFn(ctx, id, cmd)
	}
	if s.execOutputs != nil {
		return s.execOutputs[id], nil
	}
	return "", nil
}
func (s *stubDockerAPI) GetContainerLogs(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(s.logsText)), nil
}
func (s *stubDockerAPI) FetchContainerLogs(context.Context, string, string) (string, error) {
	return s.logsText, nil
}
func (s *stubDockerAPI) FetchContainerMetrics(_ context.Context, c types.Container) (*docker.ContainerMetrics, error) {
	return &docker.ContainerMetrics{
		ContainerID: c.ID,
		Name:        getContainerName(c),
		IsRunning:   strings.ToLower(c.State) == "running",
		State:       c.State,
	}, nil
}
func (s *stubDockerAPI) ServerInfo(context.Context) (system.Info, error) {
	return system.Info{ServerVersion: "27.0.0", OperatingSystem: "Linux", NCPU: 4}, nil
}
func (s *stubDockerAPI) DiskUsage(context.Context) (types.DiskUsage, error) {
	return types.DiskUsage{}, nil
}
func (s *stubDockerAPI) PruneUnused(context.Context) (uint64, error) { return 0, nil }
func (s *stubDockerAPI) Close() error                                { return nil }

type stubDaemonCtl struct {
	status daemon.Status
	calls  []string
}

func (d *stubDaemonCtl) Status(context.Context) daemon.Status { return d.status }
func (d *stubDaemonCtl) Start(context.Context) (string, error) {
	d.calls = append(d.calls, "start")
	d.status.Active = true
	d.status.ActiveState = "active"
	d.status.HealthOK = true
	return "started", nil
}
func (d *stubDaemonCtl) Stop(context.Context) (string, error) {
	d.calls = append(d.calls, "stop")
	d.status.Active = false
	d.status.ActiveState = "inactive"
	d.status.HealthOK = false
	return "stopped", nil
}
func (d *stubDaemonCtl) Restart(context.Context) (string, error) {
	d.calls = append(d.calls, "restart")
	return "restarted", nil
}
func (d *stubDaemonCtl) Enable(context.Context) (string, error) {
	d.calls = append(d.calls, "enable")
	d.status.Enabled = true
	d.status.EnabledState = "enabled"
	return "enabled", nil
}
func (d *stubDaemonCtl) Disable(context.Context) (string, error) {
	d.calls = append(d.calls, "disable")
	d.status.Enabled = false
	d.status.EnabledState = "disabled"
	return "disabled", nil
}
func (d *stubDaemonCtl) Install(context.Context) (string, error) {
	d.calls = append(d.calls, "install")
	d.status.UnitInstalled = true
	return "installed", nil
}
func (d *stubDaemonCtl) Uninstall(context.Context) (string, error) {
	d.calls = append(d.calls, "uninstall")
	return "uninstalled", nil
}
func (d *stubDaemonCtl) SetListenAddr(_ context.Context, rawAddr string) (string, error) {
	d.calls = append(d.calls, "set-port:"+rawAddr)
	if !strings.Contains(rawAddr, ":") {
		rawAddr = ":" + rawAddr
	}
	d.status.ListenAddr = rawAddr
	d.status.ConfiguredAddr = rawAddr
	d.status.MetricsURL = "http://127.0.0.1" + rawAddr + "/metrics"
	d.status.PortOccupied = false
	d.status.SuggestedAddr = ""
	return "Puerto configurado en " + rawAddr, nil
}
func (d *stubDaemonCtl) Logs(context.Context, int) (string, error) {
	return "log line 1\nlog line 2", nil
}
func (d *stubDaemonCtl) MetricsPreview(context.Context, int) (string, error) {
	return "node_load1 0.5\ndockeretior_up 1", nil
}
func (d *stubDaemonCtl) Config() daemon.Config { return daemon.DefaultConfig() }

func newTestContainersModel(stub *stubDockerAPI, supervisorMode bool) AppModel {
	dCtl := &stubDaemonCtl{status: daemon.Status{Backend: daemon.BackendSystemdSystem, ListenAddr: ":8080", MetricsURL: "http://127.0.0.1:8080/metrics"}}
	m := NewAppWithOptions(stub, "", AppOptions{
		SupervisorMode:    supervisorMode,
		StartInContainers: true,
		DaemonController:  dCtl,
		DisableAutoAlerts: true,
	})
	m.width = 100
	m.height = 30
	return m
}

func TestMainMenuAndDaemonActions(t *testing.T) {
	stub := &stubDockerAPI{
		containers: []types.Container{{ID: "c1", Names: []string{"/web"}, State: "running"}},
	}
	dCtl := &stubDaemonCtl{
		status: daemon.Status{
			Backend:      daemon.BackendSystemdSystem,
			ListenAddr:   ":8080",
			MetricsURL:   "http://127.0.0.1:8080/metrics",
			ActiveState:  "inactive",
			EnabledState: "disabled",
		},
	}

	m := NewAppWithOptions(stub, "", AppOptions{DaemonController: dCtl, DisableAutoAlerts: true})
	m.width = 100
	m.height = 30
	if m.state != viewMenu {
		t.Fatalf("expected initial state viewMenu, got %d", m.state)
	}

	// Open Help modal from main menu with F1
	u, _ := m.Update(tea.KeyMsg{Type: tea.KeyF1})
	got := u.(AppModel)
	if !got.showHelp {
		t.Fatalf("expected F1 in main menu to open Help modal")
	}
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.showHelp {
		t.Fatalf("expected Esc to close Help modal")
	}

	// Start daemon from main menu with 's'
	u, cmd := got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	got = u.(AppModel)
	if cmd == nil {
		t.Fatalf("expected daemon start cmd")
	}
	res := cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if !got.daemonStatus.Active {
		t.Errorf("expected daemon active after 's' start")
	}

	// Enable daemon with 'e'
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	got = u.(AppModel)
	res = cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if !got.daemonStatus.Enabled {
		t.Errorf("expected daemon enabled after 'e'")
	}

	// Open daemon console with F4 (main menu item 3)
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyF4})
	got = u.(AppModel)
	if got.state != viewDaemon {
		t.Fatalf("expected viewDaemon on F4, got %d", got.state)
	}

	// Switch to metrics preview tab with 'l'
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	got = u.(AppModel)
	if got.daemonTab != 1 || cmd == nil {
		t.Fatalf("expected daemonTab=1 and preview cmd")
	}
	res = cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if !strings.Contains(got.daemonPreview, "dockeretior_up") {
		t.Errorf("unexpected metrics preview: %q", got.daemonPreview)
	}

	// Esc returns to viewMenu
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewMenu {
		t.Errorf("expected Esc from viewDaemon to return to viewMenu, got %d", got.state)
	}

	// F3 opens Notepad; Esc returns to viewMenu
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyF3})
	got = u.(AppModel)
	if got.state != viewNotepad {
		t.Fatalf("expected F3 to open viewNotepad, got %d", got.state)
	}
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewMenu {
		t.Errorf("expected Esc from clean Notepad to return to viewMenu, got %d", got.state)
	}

	// F2 enters containers dashboard; 'm' goes back to viewMenu
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyF2})
	got = u.(AppModel)
	if got.state != viewContainers {
		t.Errorf("expected F2 to open viewContainers, got %d", got.state)
	}
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	got = u.(AppModel)
	if got.state != viewMenu {
		t.Errorf("expected 'm' from viewContainers to return to viewMenu, got %d", got.state)
	}
}

func TestKeyAOpensAutoDoctorInsteadOfStopping(t *testing.T) {
	stub := &stubDockerAPI{
		containers: []types.Container{
			{ID: "c1", Names: []string{"/web"}, State: "running", Status: "Up 1h"},
		},
	}
	m := newTestContainersModel(stub, false)

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	got := updated.(AppModel)
	if got.state != viewAutoDoctor {
		t.Fatalf("expected 'a' to open viewAutoDoctor (%d), got state %d", viewAutoDoctor, got.state)
	}
	if stub.stopCalls != 0 {
		t.Fatalf("expected pressing 'a' NOT to call StopContainer, got %d calls", stub.stopCalls)
	}
	// Esc returns to viewContainers (prevState)
	updated, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = updated.(AppModel)
	if got.state != viewContainers {
		t.Errorf("expected Esc from AutoDoctor to return to viewContainers, got %d", got.state)
	}
}

func TestKeySStopContainer(t *testing.T) {
	stub := &stubDockerAPI{
		containers: []types.Container{
			{ID: "c1", Names: []string{"/web"}, State: "running", Status: "Up 1h"},
		},
	}
	m := newTestContainersModel(stub, false)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if cmd == nil {
		t.Fatalf("expected StopContainer command for 's'")
	}
	_ = cmd()
	if stub.stopCalls != 1 {
		t.Errorf("expected 1 StopContainer call, got %d", stub.stopCalls)
	}
}

func TestComposeUsesSeparateCursor(t *testing.T) {
	stub := &stubDockerAPI{
		containers: []types.Container{
			{ID: "c1", Names: []string{"/one"}, State: "running"},
			{ID: "c2", Names: []string{"/two"}, State: "running"},
		},
	}
	m := newTestContainersModel(stub, false)
	m.cursor = 1

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	got := updated.(AppModel)
	got.composeEntries = []compose.FileEntry{
		{Name: "dir1/", IsDir: true},
		{Name: "docker-compose.yml", IsCompose: true},
	}
	updated, _ = got.Update(tea.KeyMsg{Type: tea.KeyDown})
	got = updated.(AppModel)

	if got.cursor != 1 {
		t.Errorf("expected container cursor to remain 1, got %d", got.cursor)
	}
	if got.composeCursor != 1 {
		t.Errorf("expected composeCursor to move to 1, got %d", got.composeCursor)
	}
}

func TestComposeDownRequiresSecondConfirmation(t *testing.T) {
	m := newTestContainersModel(&stubDockerAPI{}, false)
	m.state = viewCompose
	m.selectedProj = &compose.ComposeProject{FilePath: "/tmp/compose.yml", FileName: "compose.yml"}

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	first := updated.(AppModel)
	if cmd != nil || !first.confirmComposeDown || first.isComposeRunning {
		t.Fatalf("first d should only request confirmation; model=%+v cmd=%v", first, cmd)
	}

	updated, cmd = first.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	second := updated.(AppModel)
	if cmd == nil || second.confirmComposeDown || !second.isComposeRunning {
		t.Fatalf("second d should launch Compose down; model=%+v cmd=%v", second, cmd)
	}
}

func TestSupervisorExitSemantics(t *testing.T) {
	stub := &stubDockerAPI{}

	mSup := newTestContainersModel(stub, true)
	u, cmd := mSup.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	got := u.(AppModel)
	if cmd == nil || got.ShouldExitSupervisor() {
		t.Errorf("expected 'q' in supervisor mode to quit TUI without exiting supervisor")
	}

	mSup2 := newTestContainersModel(stub, true)
	u2, cmd2 := mSup2.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
	got2 := u2.(AppModel)
	if cmd2 == nil || !got2.ShouldExitSupervisor() {
		t.Errorf("expected Ctrl+Q in supervisor mode to set ShouldExitSupervisor=true")
	}

	mDir := newTestContainersModel(stub, false)
	u3, _ := mDir.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	got3 := u3.(AppModel)
	if !got3.ShouldExitSupervisor() {
		t.Errorf("expected 'q' in direct mode to set ShouldExitSupervisor=true")
	}
}

func TestMainMenuResidentVsQuitResident(t *testing.T) {
	stub := &stubDockerAPI{}
	newMenu := func(sup bool) AppModel {
		m := NewAppWithMode(stub, ".", sup)
		m.width, m.height = 100, 30
		return m
	}

	// Supervisor mode has 10 items: index 8 = F9 Quit Resident, index 9 = F10 Hide Resident
	if got := len(mainMenuItemsForMode(true)); got != 10 {
		t.Fatalf("expected 10 menu items in supervisor mode, got %d", got)
	}
	if got := len(mainMenuItemsForMode(false)); got != 9 {
		t.Fatalf("expected 9 menu items in direct mode, got %d", got)
	}

	// F9, 'x', and Enter on item 8 must quit resident
	for _, tc := range []struct {
		name string
		msg  tea.KeyMsg
		cur  int
	}{
		{"F9", tea.KeyMsg{Type: tea.KeyF9}, 0},
		{"x", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}}, 0},
		{"Enter item 8", tea.KeyMsg{Type: tea.KeyEnter}, 8},
	} {
		m := newMenu(true)
		m.menuCursor = tc.cur
		u, cmd := m.Update(tc.msg)
		got := u.(AppModel)
		if cmd == nil || !got.ShouldExitSupervisor() {
			t.Errorf("%s: expected ShouldExitSupervisor=true and tea.Quit", tc.name)
		}
	}

	// Esc, F10, 'q', and Enter on item 9 must hide while keeping resident
	for _, tc := range []struct {
		name string
		msg  tea.KeyMsg
		cur  int
	}{
		{"Esc", tea.KeyMsg{Type: tea.KeyEsc}, 0},
		{"F10", tea.KeyMsg{Type: tea.KeyF10}, 0},
		{"q", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}}, 0},
		{"Enter item 9", tea.KeyMsg{Type: tea.KeyEnter}, 9},
	} {
		m := newMenu(true)
		m.menuCursor = tc.cur
		u, cmd := m.Update(tc.msg)
		got := u.(AppModel)
		if cmd == nil || got.ShouldExitSupervisor() {
			t.Errorf("%s: expected ShouldExitSupervisor=false (keep resident) and tea.Quit", tc.name)
		}
	}

	// Direct mode item 8 exits cleanly
	mDir := newMenu(false)
	mDir.menuCursor = 8
	u, cmd := mDir.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !u.(AppModel).ShouldExitSupervisor() {
		t.Errorf("direct mode Enter item 8 should exit cleanly")
	}
}

func TestContainersEscReturnsToMainMenu(t *testing.T) {
	stub := &stubDockerAPI{}
	m := NewAppWithMode(stub, ".", true)
	m.width, m.height = 100, 30

	// F2 enters viewContainers
	u, _ := m.Update(tea.KeyMsg{Type: tea.KeyF2})
	got := u.(AppModel)
	if got.state != viewContainers {
		t.Fatalf("expected F2 to open viewContainers, got %d", got.state)
	}

	// Esc returns to viewMenu (not quitting TUI/supervisor)
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewMenu {
		t.Fatalf("expected Esc from viewContainers to return to viewMenu, got %d", got.state)
	}
	if got.ShouldExitSupervisor() {
		t.Errorf("expected ShouldExitSupervisor=false after Esc from viewContainers")
	}

	// Offline Docker error screen on viewContainers: Esc also returns to viewMenu
	got.state = viewContainers
	got.err = context.DeadlineExceeded
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewMenu {
		t.Fatalf("expected Esc from offline viewContainers to return to viewMenu, got %d", got.state)
	}
	if got.ShouldExitSupervisor() {
		t.Errorf("expected ShouldExitSupervisor=false after Esc from offline viewContainers")
	}
}

func TestSystemInfoAndScrollViews(t *testing.T) {
	stub := &stubDockerAPI{
		containers: []types.Container{
			{ID: "c1", Names: []string{"/web"}, State: "running"},
		},
		logsText: "line1\nline2",
	}
	m := newTestContainersModel(stub, false)

	u, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	got := u.(AppModel)
	if got.state != viewSystemInfo {
		t.Fatalf("expected viewSystemInfo, got %d", got.state)
	}
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewContainers {
		t.Fatalf("expected Esc to return to viewContainers, got %d", got.state)
	}

	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	got = u.(AppModel)
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	got = u.(AppModel)
	if got.doctorScroll != 10 {
		t.Errorf("expected doctorScroll=10 after pgdown, got %d", got.doctorScroll)
	}

	mSup := newTestContainersModel(stub, true)
	u, cmd := mSup.Update(tea.KeyMsg{Type: tea.KeyF4})
	got = u.(AppModel)
	if cmd != nil || !strings.Contains(got.statusMsg, "Modo supervisor") {
		t.Errorf("expected supervisor warning on F4, got cmd=%v msg=%q", cmd, got.statusMsg)
	}
}

func TestComposeOpensNotepadAndSupervisorPreservesBuffer(t *testing.T) {
	dir := t.TempDir()
	composePath := dir + "/docker-compose.yml"
	yamlContent := "services:\n  web:\n    image: nginx:alpine\n"
	if err := writeTestFile(composePath, yamlContent); err != nil {
		t.Fatalf("write compose: %v", err)
	}

	stub := &stubDockerAPI{}
	m := NewAppWithOptions(stub, dir, AppOptions{
		SupervisorMode:    true,
		DisableAutoAlerts: true,
	})
	m.width = 100
	m.height = 30

	// Enter Compose via F6
	u, _ := m.Update(tea.KeyMsg{Type: tea.KeyF6})
	got := u.(AppModel)
	if got.state != viewCompose {
		t.Fatalf("expected viewCompose on F6, got %d", got.state)
	}
	got.showTopology = false
	for i, e := range got.composeEntries {
		if e.Path == composePath {
			got.composeCursor = i
			break
		}
	}

	// Open highlighted YAML in Notepad with F4
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyF4})
	got = u.(AppModel)
	if got.state != viewNotepad {
		t.Fatalf("expected viewNotepad on F4 from Compose, got %d", got.state)
	}
	if got.Notepad().FilePath() != composePath {
		t.Fatalf("expected Notepad to open %s, got %s", composePath, got.Notepad().FilePath())
	}

	// Edit buffer and pass SharedNotepad into a fresh AppModel (simulating supervisor hot-toggle)
	sendRunes(got.Notepad(), "# nota")
	shared := got.Notepad()
	m2 := NewAppWithOptions(stub, dir, AppOptions{
		SupervisorMode:    true,
		SharedNotepad:     shared,
		DisableAutoAlerts: true,
	})
	if m2.Notepad() != shared || !strings.HasPrefix(m2.Notepad().Content(), "# nota") {
		t.Fatalf("expected SharedNotepad state to be preserved across supervisor toggle")
	}

	// Ctrl+Q quits even from Notepad
	u, cmd := got.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
	got = u.(AppModel)
	if cmd == nil || !got.ShouldExitSupervisor() {
		t.Fatalf("expected Ctrl+Q inside Notepad to request full supervisor exit")
	}
}

func TestDaemonPortConflictModalAndChangePort(t *testing.T) {
	stub := &stubDockerAPI{}
	dCtl := &stubDaemonCtl{
		status: daemon.Status{
			Backend:       daemon.BackendSystemdSystem,
			ListenAddr:    ":8080",
			MetricsURL:    "http://127.0.0.1:8080/metrics",
			Active:        false,
			ActiveState:   "inactive",
			PortOccupied:  true,
			SuggestedAddr: ":8081",
		},
	}

	m := NewAppWithOptions(stub, t.TempDir(), AppOptions{DaemonController: dCtl, DisableAutoAlerts: true})
	m.daemonStatus = dCtl.status
	m.width = 100
	m.height = 30

	// Pressing 's' when :8080 is occupied opens the port modal pre-filled with suggested port 8081
	u, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	got := u.(AppModel)
	if cmd != nil || !got.showPortModal || string(got.portInput) != "8081" || !got.portAutoStart {
		t.Fatalf("expected port modal pre-filled with 8081 and autoStart=true, got show=%t input=%q auto=%t cmd=%v",
			got.showPortModal, string(got.portInput), got.portAutoStart, cmd)
	}

	// Pressing Enter calls SetListenAddr(:8081) + Start()
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got = u.(AppModel)
	if cmd == nil || got.showPortModal {
		t.Fatalf("expected Enter to close modal and emit command")
	}
	res := cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if got.daemonStatus.ListenAddr != ":8081" || !got.daemonStatus.Active {
		t.Fatalf("expected daemon active on :8081, got %+v", got.daemonStatus)
	}

	// Pressing 'p' inside viewDaemon lets user pick a custom port (9090)
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyF4})
	got = u.(AppModel)
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	got = u.(AppModel)
	if !got.showPortModal {
		t.Fatalf("expected 'p' in viewDaemon to open port modal")
	}
	got.portInput = nil
	sendRunesToApp := func(model AppModel, s string) AppModel {
		for _, r := range s {
			um, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			model = um.(AppModel)
		}
		return model
	}
	got = sendRunesToApp(got, "9090")
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got = u.(AppModel)
	res = cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if got.daemonStatus.ListenAddr != ":9090" {
		t.Fatalf("expected updated ListenAddr=:9090, got %q", got.daemonStatus.ListenAddr)
	}
}

func TestResumeForOverlayPreservesActiveViewAndNotepad(t *testing.T) {
	dir := t.TempDir()
	stub := &stubDockerAPI{}
	m := NewAppWithOptions(stub, dir, AppOptions{
		SupervisorMode:    true,
		DisableAutoAlerts: true,
	})
	m.width = 80
	m.height = 24

	// Enter Notepad and edit without saving
	u, _ := m.Update(tea.KeyMsg{Type: tea.KeyF3})
	got := u.(AppModel)
	if got.state != viewNotepad {
		t.Fatalf("expected viewNotepad, got %d", got.state)
	}
	sendRunes(got.Notepad(), "borrador sin guardar")
	savedRow, savedCol := got.Notepad().row, got.Notepad().col

	// Simulate hiding via magic hotkey and resuming over a fresh shell snapshot
	sc := vtscreen.New(100, 30)
	_, _ = sc.Write([]byte("root@srv:~# docker ps\r\nCONTAINER ID   IMAGE"))
	resumed := got.ResumeForOverlay(dir, sc.Snapshot(), 100, 30)
	if resumed.state != viewNotepad {
		t.Fatalf("expected ResumeForOverlay to remain in viewNotepad, got %d", resumed.state)
	}
	if !resumed.Notepad().Dirty() || resumed.Notepad().Content() != "borrador sin guardar" {
		t.Fatalf("expected unsaved Notepad text preserved, got dirty=%t content=%q", resumed.Notepad().Dirty(), resumed.Notepad().Content())
	}
	if resumed.Notepad().row != savedRow || resumed.Notepad().col != savedCol {
		t.Fatalf("expected cursor (%d,%d), got (%d,%d)", savedRow, savedCol, resumed.Notepad().row, resumed.Notepad().col)
	}

	// Returning to viewMenu overlays the live shell text behind the centered menu
	resumed.state = viewMenu
	rendered := resumed.View()
	if !strings.Contains(rendered, "docker ps") {
		t.Fatalf("expected underlying shell text 'docker ps' to remain visible behind centered menu")
	}
}

func TestNetworkViewNavigationAndState(t *testing.T) {
	stub := &stubDockerAPI{
		containers: []types.Container{
			{ID: "c11111111111", Names: []string{"/web"}, State: "running", Image: "nginx:alpine"},
			{ID: "c22222222222", Names: []string{"/api"}, State: "running", Image: "my/api:1.0"},
		},
		execOutputs: map[string]string{
			"c11111111111": "===TCP===\n  sl  local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n   0: 00000000:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 10\n   1: 020012AC:C000 08080808:01BB 01 00000000:00000000 00:00000000 00000000 0 0 11\n",
			"c22222222222": "===TCP===\n  sl  local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 20\n",
		},
	}

	m := NewAppWithOptions(stub, t.TempDir(), AppOptions{
		SupervisorMode:    true,
		DisableAutoAlerts: true,
	})
	m.width = 100
	m.height = 30

	// Open network analysis via F8 from main menu
	u, cmd := m.Update(tea.KeyMsg{Type: tea.KeyF8})
	got := u.(AppModel)
	if got.state != viewNetwork || cmd == nil {
		t.Fatalf("expected viewNetwork and fetch cmd on F8, got state=%d cmd=%v", got.state, cmd)
	}
	res := cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if got.netReport == nil || got.netReport.Name != "web" {
		t.Fatalf("expected web network report, got %+v", got.netReport)
	}

	// Switch tabs with 1..4 and Tab
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	got = u.(AppModel)
	if got.netTab != 1 {
		t.Errorf("expected netTab=1, got %d", got.netTab)
	}
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyTab})
	got = u.(AppModel)
	if got.netTab != 2 {
		t.Errorf("expected netTab=2 after Tab, got %d", got.netTab)
	}

	// Cycle filter with 'f'
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	got = u.(AppModel)
	if got.netFilter != 1 {
		t.Errorf("expected netFilter=1, got %d", got.netFilter)
	}

	// Toggle DNS with 'd'
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	got = u.(AppModel)
	if !got.netResolveDNS || cmd == nil {
		t.Errorf("expected netResolveDNS=true and refresh cmd on 'd'")
	}

	// Switch container with Right arrow
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyRight})
	got = u.(AppModel)
	if got.cursor != 1 || cmd == nil {
		t.Fatalf("expected cursor=1 and fetch cmd on Right, got cursor=%d cmd=%v", got.cursor, cmd)
	}
	res = cmd()
	u, _ = got.Update(res)
	got = u.(AppModel)
	if got.netReport == nil || got.netReport.Name != "api" {
		t.Fatalf("expected api network report after Right, got %+v", got.netReport)
	}

	// ResumeForOverlay preserves viewNetwork & active tab
	sc := vtscreen.New(100, 30)
	resumed := got.ResumeForOverlay(t.TempDir(), sc.Snapshot(), 100, 30)
	if resumed.state != viewNetwork || resumed.netTab != 2 {
		t.Fatalf("expected ResumeForOverlay to preserve viewNetwork tab 2, got state=%d tab=%d", resumed.state, resumed.netTab)
	}

	// Esc returns to viewMenu
	u, _ = resumed.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewMenu {
		t.Fatalf("expected Esc to return to viewMenu, got %d", got.state)
	}

	// From Containers, 'w' opens viewNetwork and Esc returns to viewContainers
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyF2})
	got = u.(AppModel)
	u, cmd = got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
	got = u.(AppModel)
	if got.state != viewNetwork || cmd == nil {
		t.Fatalf("expected 'w' in Containers to open viewNetwork")
	}
	u, _ = got.Update(tea.KeyMsg{Type: tea.KeyEsc})
	got = u.(AppModel)
	if got.state != viewContainers {
		t.Fatalf("expected Esc to return to viewContainers, got %d", got.state)
	}
}

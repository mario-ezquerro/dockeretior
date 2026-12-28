package tui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

const (
	maxNotepadFileSize = 5 << 20 // 5 MiB
	maxNotepadUndo     = 50
	notepadTabWidth    = 4
)

type notepadModal int

const (
	npModalNone notepadModal = iota
	npModalHelp
	npModalOpen
	npModalSaveAs
	npModalSearch
	npModalGoto
	npModalConfirmDiscard
)

type notepadSnapshot struct {
	lines [][]rune
	row   int
	col   int
}

type notepadDirEntry struct {
	Name  string
	Path  string
	IsDir bool
	Size  int64
}

// NotepadModel is a built-in Norton Commander / Borland SideKick text editor.
type NotepadModel struct {
	lines            [][]rune
	row              int
	col              int
	scrollY          int
	scrollX          int
	filePath         string
	baseDir          string
	fileMode         os.FileMode
	dirty            bool
	readOnly         bool
	statusMsg        string
	clipboard        string
	lastSearch       string
	undoStack        []notepadSnapshot
	modal            notepadModal
	modalInput       []rune
	modalInputCursor int
	pendingAction    string
	browseDir        string
	browseEntries    []notepadDirEntry
	browseCursor     int
	browseFocusList  bool
}

// defaultNotepadPath returns ~/.dockeretior/notepad.txt (or empty if home is unknown).
func defaultNotepadPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".dockeretior", "notepad.txt")
}

// NewNotepad initializes a NotepadModel bound to ~/.dockeretior/notepad.txt.
// If that scratchpad already exists and is valid text, it is loaded immediately.
func NewNotepad(baseDir string) *NotepadModel {
	if baseDir == "" {
		baseDir, _ = os.Getwd()
	}
	n := &NotepadModel{
		lines:    [][]rune{{}},
		baseDir:  baseDir,
		fileMode: 0600,
	}
	defPath := defaultNotepadPath()
	if defPath != "" {
		n.filePath = defPath
		if info, err := os.Stat(defPath); err == nil && !info.IsDir() {
			if err := n.OpenFile(defPath); err != nil {
				n.filePath = defPath
				n.lines = [][]rune{{}}
				n.statusMsg = fmt.Sprintf("Nota nueva (%s): %v", defPath, err)
			} else {
				n.statusMsg = fmt.Sprintf("Cargado: %s", defPath)
			}
		} else {
			n.statusMsg = fmt.Sprintf("Bloc de notas: %s (F2 Guardar, F3 Abrir)", defPath)
		}
	} else {
		n.statusMsg = "Bloc de notas listo (F2 Guardar, F3 Abrir)"
	}
	return n
}

// FilePath returns the currently associated file path.
func (n *NotepadModel) FilePath() string {
	if n == nil {
		return ""
	}
	return n.filePath
}

// Dirty reports whether the buffer has unsaved edits.
func (n *NotepadModel) Dirty() bool {
	if n == nil {
		return false
	}
	return n.dirty
}

// SetBaseDir updates the base directory used for relative paths and the F3 browser.
func (n *NotepadModel) SetBaseDir(dir string) {
	if n == nil || dir == "" {
		return
	}
	n.baseDir = dir
}

func (n *NotepadModel) resolvePath(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	} else if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = home
		}
	}
	if !filepath.IsAbs(p) && n.baseDir != "" {
		p = filepath.Join(n.baseDir, p)
	}
	return filepath.Clean(p)
}

func cloneLines(src [][]rune) [][]rune {
	out := make([][]rune, len(src))
	for i, line := range src {
		cp := make([]rune, len(line))
		copy(cp, line)
		out[i] = cp
	}
	return out
}

func (n *NotepadModel) pushUndo() {
	snap := notepadSnapshot{
		lines: cloneLines(n.lines),
		row:   n.row,
		col:   n.col,
	}
	n.undoStack = append(n.undoStack, snap)
	if len(n.undoStack) > maxNotepadUndo {
		n.undoStack = n.undoStack[len(n.undoStack)-maxNotepadUndo:]
	}
}

func (n *NotepadModel) undo() {
	if len(n.undoStack) == 0 {
		n.statusMsg = "Nada que deshacer."
		return
	}
	last := n.undoStack[len(n.undoStack)-1]
	n.undoStack = n.undoStack[:len(n.undoStack)-1]
	n.lines = last.lines
	n.row = last.row
	n.col = last.col
	n.dirty = true
	n.clampCursor()
	n.statusMsg = "↩ Cambio deshecho."
}

func (n *NotepadModel) clampCursor() {
	if len(n.lines) == 0 {
		n.lines = [][]rune{{}}
	}
	if n.row < 0 {
		n.row = 0
	}
	if n.row >= len(n.lines) {
		n.row = len(n.lines) - 1
	}
	if n.col < 0 {
		n.col = 0
	}
	if n.col > len(n.lines[n.row]) {
		n.col = len(n.lines[n.row])
	}
}

// OpenFile loads a UTF-8 text file into the buffer (or prepares a new file if it does not exist yet).
func (n *NotepadModel) OpenFile(path string) error {
	resolved := n.resolvePath(path)
	if resolved == "" {
		return fmt.Errorf("ruta de archivo vacía")
	}

	info, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			n.lines = [][]rune{{}}
			n.row = 0
			n.col = 0
			n.scrollY = 0
			n.scrollX = 0
			n.undoStack = nil
			n.filePath = resolved
			n.fileMode = 0644
			if def := defaultNotepadPath(); def != "" && resolved == filepath.Clean(def) {
				n.fileMode = 0600
			}
			n.dirty = false
			n.readOnly = false
			n.statusMsg = fmt.Sprintf("Archivo nuevo: %s (F2 para crear)", resolved)
			return nil
		}
		return err
	}

	if info.IsDir() {
		return fmt.Errorf("'%s' es un directorio", resolved)
	}
	if info.Size() > maxNotepadFileSize {
		return fmt.Errorf("archivo demasiado grande (%d bytes; máx. 5 MiB)", info.Size())
	}

	data, err := os.ReadFile(resolved)
	if err != nil {
		return err
	}
	checkLen := len(data)
	if checkLen > 8192 {
		checkLen = 8192
	}
	if bytes.IndexByte(data[:checkLen], 0) >= 0 {
		return fmt.Errorf("archivo binario no soportado")
	}

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	rawLines := strings.Split(text, "\n")
	if len(rawLines) == 0 {
		rawLines = []string{""}
	}
	parsed := make([][]rune, len(rawLines))
	for i, l := range rawLines {
		parsed[i] = []rune(l)
	}

	n.lines = parsed
	n.row = 0
	n.col = 0
	n.scrollY = 0
	n.scrollX = 0
	n.undoStack = nil
	n.filePath = resolved
	n.fileMode = info.Mode().Perm()
	if n.fileMode == 0 {
		n.fileMode = 0644
	}
	n.dirty = false
	n.readOnly = false
	n.statusMsg = fmt.Sprintf("✔ Abierto: %s (%d líneas)", resolved, len(n.lines))
	return nil
}

// Content returns the current buffer joined with Unix newlines.
func (n *NotepadModel) Content() string {
	parts := make([]string, len(n.lines))
	for i, l := range n.lines {
		parts[i] = string(l)
	}
	return strings.Join(parts, "\n")
}

// Save writes the current buffer to n.filePath.
func (n *NotepadModel) Save() error {
	if n.filePath == "" {
		return fmt.Errorf("sin ruta de destino; usa F6 Guardar como")
	}
	return n.SaveAs(n.filePath)
}

// SaveAs writes the buffer to path atomically (with fallback to os.WriteFile), preserving permissions.
func (n *NotepadModel) SaveAs(path string) error {
	resolved := n.resolvePath(path)
	if resolved == "" {
		return fmt.Errorf("ruta de destino vacía")
	}

	dir := filepath.Dir(resolved)
	if def := defaultNotepadPath(); def != "" && dir == filepath.Dir(def) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}

	mode := n.fileMode
	if info, err := os.Stat(resolved); err == nil && !info.IsDir() {
		if info.Mode().Perm() != 0 {
			mode = info.Mode().Perm()
		}
	} else if mode == 0 {
		if def := defaultNotepadPath(); def != "" && resolved == filepath.Clean(def) {
			mode = 0600
		} else {
			mode = 0644
		}
	}

	data := []byte(n.Content())
	writeErr := atomicWriteFile(resolved, data, mode)
	if writeErr != nil {
		if err := os.WriteFile(resolved, data, mode); err != nil {
			return err
		}
	}

	n.filePath = resolved
	n.fileMode = mode
	n.dirty = false
	n.statusMsg = fmt.Sprintf("✔ Guardado: %s (%d bytes)", resolved, len(data))
	return nil
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".dockeretior-np-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (n *NotepadModel) resetBuffer() {
	n.lines = [][]rune{{}}
	n.row = 0
	n.col = 0
	n.scrollY = 0
	n.scrollX = 0
	n.undoStack = nil
	n.filePath = ""
	n.fileMode = 0644
	n.dirty = false
	n.statusMsg = "Nuevo documento vacío (usa F6 para guardar como)."
}

func (n *NotepadModel) loadBrowseDir(dir string) {
	resolved := n.resolvePath(dir)
	if resolved == "" {
		resolved, _ = os.Getwd()
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		n.statusMsg = fmt.Sprintf("Error leyendo carpeta: %v", err)
		return
	}

	var list []notepadDirEntry
	parent := filepath.Dir(resolved)
	if parent != resolved {
		list = append(list, notepadDirEntry{Name: "..", Path: parent, IsDir: true})
	}

	var dirs []notepadDirEntry
	var files []notepadDirEntry
	for _, e := range entries {
		full := filepath.Join(resolved, e.Name())
		if e.IsDir() {
			dirs = append(dirs, notepadDirEntry{Name: e.Name() + "/", Path: full, IsDir: true})
		} else {
			var sz int64
			if info, iErr := e.Info(); iErr == nil {
				sz = info.Size()
			}
			files = append(files, notepadDirEntry{Name: e.Name(), Path: full, IsDir: false, Size: sz})
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
	sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name) })

	list = append(list, dirs...)
	list = append(list, files...)
	n.browseDir = resolved
	n.browseEntries = list
	n.browseCursor = 0
}

func (n *NotepadModel) openBrowserModal() {
	startDir := n.baseDir
	if n.filePath != "" {
		cand := filepath.Dir(n.filePath)
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			startDir = cand
		}
	}
	if startDir == "" {
		startDir, _ = os.Getwd()
	}
	n.modal = npModalOpen
	n.modalInput = []rune(startDir + string(os.PathSeparator))
	n.modalInputCursor = len(n.modalInput)
	n.browseFocusList = true
	n.loadBrowseDir(startDir)
}

func (n *NotepadModel) openModalInput(m notepadModal, initial string) {
	n.modal = m
	n.modalInput = []rune(initial)
	n.modalInputCursor = len(n.modalInput)
}

func (n *NotepadModel) searchForward(query string) bool {
	if query == "" {
		n.statusMsg = "Introduce texto a buscar."
		return false
	}
	n.lastSearch = query
	qRunes := []rune(strings.ToLower(query))
	if len(qRunes) == 0 {
		return false
	}

	totalLines := len(n.lines)
	for offset := 0; offset <= totalLines; offset++ {
		rIdx := (n.row + offset) % totalLines
		lineLower := []rune(strings.ToLower(string(n.lines[rIdx])))
		startCol := 0
		if offset == 0 {
			startCol = n.col + 1
		}
		if offset == totalLines {
			// Wrapped full circle: only search prefix up to current col
			if n.col < len(lineLower) {
				lineLower = lineLower[:n.col]
			}
		}
		if startCol < 0 || startCol > len(lineLower) {
			continue
		}
		if pos := findRunesSubslice(lineLower[startCol:], qRunes); pos >= 0 {
			n.row = rIdx
			n.col = startCol + pos
			n.statusMsg = fmt.Sprintf("Encontrado %q en línea %d, col %d.", query, n.row+1, n.col+1)
			return true
		}
	}
	n.statusMsg = fmt.Sprintf("Sin coincidencias para %q.", query)
	return false
}

func findRunesSubslice(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	limit := len(haystack) - len(needle)
	for i := 0; i <= limit; i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// Update processes keyboard input for Notepad and returns exitRequested=true when closing.
func (n *NotepadModel) Update(msg tea.KeyMsg, bodyHeight int) bool {
	if bodyHeight < 3 {
		bodyHeight = 3
	}

	if n.modal != npModalNone {
		exit := n.updateModal(msg)
		n.ensureCursorVisible(bodyHeight, 70)
		return exit
	}

	key := strings.ToLower(msg.String())

	// Function keys & Ctrl shortcuts
	switch {
	case msg.Type == tea.KeyF1 || key == "f1":
		n.modal = npModalHelp
		return false
	case msg.Type == tea.KeyF2 || key == "f2" || msg.Type == tea.KeyCtrlS || key == "ctrl+s":
		if n.filePath == "" {
			n.openModalInput(npModalSaveAs, "")
			return false
		}
		if err := n.Save(); err != nil {
			n.statusMsg = fmt.Sprintf("❌ Error guardando: %v", err)
		}
		return false
	case msg.Type == tea.KeyF3 || key == "f3" || msg.Type == tea.KeyCtrlO || key == "ctrl+o":
		if n.dirty {
			n.pendingAction = "open"
			n.modal = npModalConfirmDiscard
			return false
		}
		n.openBrowserModal()
		return false
	case msg.Type == tea.KeyF4 || key == "f4":
		if n.dirty {
			n.pendingAction = "new"
			n.modal = npModalConfirmDiscard
			return false
		}
		n.resetBuffer()
		return false
	case msg.Type == tea.KeyF5 || key == "f5" || msg.Type == tea.KeyCtrlF || key == "ctrl+f":
		n.openModalInput(npModalSearch, n.lastSearch)
		return false
	case msg.Type == tea.KeyCtrlN || key == "ctrl+n":
		if n.lastSearch != "" {
			n.searchForward(n.lastSearch)
			n.ensureCursorVisible(bodyHeight, 70)
		} else {
			n.openModalInput(npModalSearch, "")
		}
		return false
	case msg.Type == tea.KeyF6 || key == "f6":
		n.openModalInput(npModalSaveAs, n.filePath)
		return false
	case msg.Type == tea.KeyF7 || key == "f7" || msg.Type == tea.KeyCtrlG || key == "ctrl+g":
		n.openModalInput(npModalGoto, strconv.Itoa(n.row+1))
		return false
	case msg.Type == tea.KeyF8 || key == "f8" || msg.Type == tea.KeyCtrlY || key == "ctrl+y":
		n.deleteCurrentLine()
		n.ensureCursorVisible(bodyHeight, 70)
		return false
	case msg.Type == tea.KeyF9 || key == "f9" || msg.Type == tea.KeyCtrlZ || key == "ctrl+z":
		n.undo()
		n.ensureCursorVisible(bodyHeight, 70)
		return false
	case msg.Type == tea.KeyCtrlC || key == "ctrl+c":
		// Inside Notepad, Ctrl+C copies current line instead of quitting!
		n.clipboard = string(n.lines[n.row])
		n.statusMsg = fmt.Sprintf("Copiada línea %d (%d chars).", n.row+1, len(n.lines[n.row]))
		return false
	case msg.Type == tea.KeyCtrlV || key == "ctrl+v":
		if n.clipboard != "" {
			n.pushUndo()
			n.insertTextAtCursor(n.clipboard)
			n.dirty = true
			n.statusMsg = "Texto pegado."
			n.ensureCursorVisible(bodyHeight, 70)
		}
		return false
	case msg.Type == tea.KeyCtrlD || key == "ctrl+d":
		n.pushUndo()
		dup := make([]rune, len(n.lines[n.row]))
		copy(dup, n.lines[n.row])
		n.lines = append(n.lines[:n.row+1], append([][]rune{dup}, n.lines[n.row+1:]...)...)
		n.row++
		n.dirty = true
		n.statusMsg = fmt.Sprintf("Línea duplicada (%d).", n.row+1)
		n.ensureCursorVisible(bodyHeight, 70)
		return false
	case msg.Type == tea.KeyF10 || key == "f10" || msg.Type == tea.KeyEsc || key == "esc":
		if n.dirty {
			n.pendingAction = "exit"
			n.modal = npModalConfirmDiscard
			return false
		}
		return true
	}

	// Cursor navigation
	switch {
	case msg.Type == tea.KeyUp || key == "up":
		if n.row > 0 {
			n.row--
			n.clampCursor()
		}
	case msg.Type == tea.KeyDown || key == "down":
		if n.row < len(n.lines)-1 {
			n.row++
			n.clampCursor()
		}
	case msg.Type == tea.KeyLeft || key == "left":
		if n.col > 0 {
			n.col--
		} else if n.row > 0 {
			n.row--
			n.col = len(n.lines[n.row])
		}
	case msg.Type == tea.KeyRight || key == "right":
		if n.col < len(n.lines[n.row]) {
			n.col++
		} else if n.row < len(n.lines)-1 {
			n.row++
			n.col = 0
		}
	case msg.Type == tea.KeyHome || key == "home" || msg.Type == tea.KeyCtrlA || key == "ctrl+a":
		n.col = 0
	case msg.Type == tea.KeyEnd || key == "end" || msg.Type == tea.KeyCtrlE || key == "ctrl+e":
		n.col = len(n.lines[n.row])
	case msg.Type == tea.KeyPgUp || key == "pgup":
		n.row = max(0, n.row-bodyHeight)
		n.clampCursor()
	case msg.Type == tea.KeyPgDown || key == "pgdown":
		n.row = min(len(n.lines)-1, n.row+bodyHeight)
		n.clampCursor()
	case key == "ctrl+home":
		n.row = 0
		n.col = 0
	case key == "ctrl+end":
		n.row = len(n.lines) - 1
		n.col = len(n.lines[n.row])

	// Text mutation
	case msg.Type == tea.KeySpace:
		n.pushUndo()
		n.insertRunesAtCursor([]rune{' '})
		n.dirty = true
	case msg.Type == tea.KeyTab:
		n.pushUndo()
		n.insertRunesAtCursor([]rune{' ', ' '})
		n.dirty = true
	case msg.Type == tea.KeyEnter:
		n.pushUndo()
		line := n.lines[n.row]
		indentEnd := 0
		for indentEnd < n.col && indentEnd < len(line) && (line[indentEnd] == ' ' || line[indentEnd] == '\t') {
			indentEnd++
		}
		indent := make([]rune, indentEnd)
		copy(indent, line[:indentEnd])

		left := make([]rune, n.col)
		copy(left, line[:n.col])
		right := make([]rune, len(indent)+len(line[n.col:]))
		copy(right, indent)
		copy(right[len(indent):], line[n.col:])

		n.lines[n.row] = left
		n.lines = append(n.lines[:n.row+1], append([][]rune{right}, n.lines[n.row+1:]...)...)
		n.row++
		n.col = len(indent)
		n.dirty = true
	case msg.Type == tea.KeyBackspace:
		if n.col > 0 {
			n.pushUndo()
			line := n.lines[n.row]
			n.lines[n.row] = append(line[:n.col-1], line[n.col:]...)
			n.col--
			n.dirty = true
		} else if n.row > 0 {
			n.pushUndo()
			prevLen := len(n.lines[n.row-1])
			n.lines[n.row-1] = append(n.lines[n.row-1], n.lines[n.row]...)
			n.lines = append(n.lines[:n.row], n.lines[n.row+1:]...)
			n.row--
			n.col = prevLen
			n.dirty = true
		}
	case msg.Type == tea.KeyDelete:
		line := n.lines[n.row]
		if n.col < len(line) {
			n.pushUndo()
			n.lines[n.row] = append(line[:n.col], line[n.col+1:]...)
			n.dirty = true
		} else if n.row < len(n.lines)-1 {
			n.pushUndo()
			n.lines[n.row] = append(line, n.lines[n.row+1]...)
			n.lines = append(n.lines[:n.row+1], n.lines[n.row+2:]...)
			n.dirty = true
		}
	case msg.Type == tea.KeyRunes:
		if len(msg.Runes) > 0 {
			n.pushUndo()
			n.insertTextAtCursor(string(msg.Runes))
			n.dirty = true
		}
	}

	n.ensureCursorVisible(bodyHeight, 70)
	return false
}

func (n *NotepadModel) deleteCurrentLine() {
	n.pushUndo()
	n.clipboard = string(n.lines[n.row])
	if len(n.lines) == 1 {
		n.lines[0] = []rune{}
		n.col = 0
	} else {
		n.lines = append(n.lines[:n.row], n.lines[n.row+1:]...)
		if n.row >= len(n.lines) {
			n.row = len(n.lines) - 1
		}
		n.clampCursor()
	}
	n.dirty = true
	n.statusMsg = "Línea borrada (guardada en portapapeles; F9 deshacer)."
}

func (n *NotepadModel) insertRunesAtCursor(rs []rune) {
	line := n.lines[n.row]
	updated := make([]rune, 0, len(line)+len(rs))
	updated = append(updated, line[:n.col]...)
	updated = append(updated, rs...)
	updated = append(updated, line[n.col:]...)
	n.lines[n.row] = updated
	n.col += len(rs)
}

func (n *NotepadModel) insertTextAtCursor(text string) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	parts := strings.Split(norm, "\n")
	if len(parts) == 1 {
		n.insertRunesAtCursor([]rune(parts[0]))
		return
	}
	line := n.lines[n.row]
	prefix := make([]rune, n.col)
	copy(prefix, line[:n.col])
	suffix := make([]rune, len(line[n.col:]))
	copy(suffix, line[n.col:])

	newRows := make([][]rune, len(parts))
	newRows[0] = append(prefix, []rune(parts[0])...)
	for i := 1; i < len(parts)-1; i++ {
		newRows[i] = []rune(parts[i])
	}
	lastPart := []rune(parts[len(parts)-1])
	newRows[len(parts)-1] = append(lastPart, suffix...)

	tail := n.lines[n.row+1:]
	combined := make([][]rune, 0, n.row+len(newRows)+len(tail))
	combined = append(combined, n.lines[:n.row]...)
	combined = append(combined, newRows...)
	combined = append(combined, tail...)
	n.lines = combined
	n.row += len(newRows) - 1
	n.col = len(lastPart)
}

func (n *NotepadModel) updateModal(msg tea.KeyMsg) bool {
	key := strings.ToLower(msg.String())

	switch n.modal {
	case npModalHelp:
		if msg.Type == tea.KeyEsc || msg.Type == tea.KeyF1 || msg.Type == tea.KeyEnter || key == "q" || key == "esc" || key == "f1" {
			n.modal = npModalNone
		}
		return false

	case npModalConfirmDiscard:
		switch key {
		case "s", "y", "enter":
			if n.filePath == "" {
				n.modal = npModalSaveAs
				n.modalInput = nil
				n.modalInputCursor = 0
				return false
			}
			if err := n.Save(); err != nil {
				n.modal = npModalNone
				n.statusMsg = fmt.Sprintf("❌ Error guardando: %v", err)
				return false
			}
			return n.runPendingAction()
		case "n", "d":
			n.dirty = false
			return n.runPendingAction()
		case "esc":
			n.modal = npModalNone
			n.pendingAction = ""
			n.statusMsg = "Cancelado."
		}
		return false

	case npModalOpen:
		if msg.Type == tea.KeyEsc || key == "esc" {
			n.modal = npModalNone
			return false
		}
		if msg.Type == tea.KeyTab || key == "tab" {
			n.browseFocusList = !n.browseFocusList
			return false
		}
		if n.browseFocusList {
			switch {
			case msg.Type == tea.KeyUp || key == "up" || key == "k":
				if n.browseCursor > 0 {
					n.browseCursor--
				}
			case msg.Type == tea.KeyDown || key == "down" || key == "j":
				if n.browseCursor < len(n.browseEntries)-1 {
					n.browseCursor++
				}
			case msg.Type == tea.KeyPgUp || key == "pgup":
				n.browseCursor = max(0, n.browseCursor-8)
			case msg.Type == tea.KeyPgDown || key == "pgdown":
				if len(n.browseEntries) > 0 {
					n.browseCursor = min(len(n.browseEntries)-1, n.browseCursor+8)
				}
			case msg.Type == tea.KeyEnter:
				if len(n.browseEntries) > 0 && n.browseCursor < len(n.browseEntries) {
					entry := n.browseEntries[n.browseCursor]
					if entry.IsDir {
						n.loadBrowseDir(entry.Path)
						n.modalInput = []rune(n.browseDir + string(os.PathSeparator))
						n.modalInputCursor = len(n.modalInput)
					} else {
						if err := n.OpenFile(entry.Path); err != nil {
							n.statusMsg = fmt.Sprintf("❌ No se pudo abrir: %v", err)
						}
						n.modal = npModalNone
					}
				}
			}
			return false
		}
		// Path input focused inside Open modal
		if msg.Type == tea.KeyEnter {
			target := strings.TrimSpace(string(n.modalInput))
			resolved := n.resolvePath(target)
			if info, err := os.Stat(resolved); err == nil && info.IsDir() {
				n.loadBrowseDir(resolved)
				n.browseFocusList = true
				return false
			}
			if err := n.OpenFile(target); err != nil {
				n.statusMsg = fmt.Sprintf("❌ Error abriendo: %v", err)
			}
			n.modal = npModalNone
			return false
		}
		n.handleModalLineEdit(msg)
		return false

	case npModalSaveAs:
		if msg.Type == tea.KeyEsc || key == "esc" {
			n.modal = npModalNone
			n.pendingAction = ""
			return false
		}
		if msg.Type == tea.KeyEnter {
			target := strings.TrimSpace(string(n.modalInput))
			if err := n.SaveAs(target); err != nil {
				n.statusMsg = fmt.Sprintf("❌ Error guardando: %v", err)
				n.modal = npModalNone
				return false
			}
			n.modal = npModalNone
			if n.pendingAction != "" {
				return n.runPendingAction()
			}
			return false
		}
		n.handleModalLineEdit(msg)
		return false

	case npModalSearch:
		if msg.Type == tea.KeyEsc || key == "esc" {
			n.modal = npModalNone
			return false
		}
		if msg.Type == tea.KeyEnter {
			query := string(n.modalInput)
			n.modal = npModalNone
			n.searchForward(query)
			return false
		}
		n.handleModalLineEdit(msg)
		return false

	case npModalGoto:
		if msg.Type == tea.KeyEsc || key == "esc" {
			n.modal = npModalNone
			return false
		}
		if msg.Type == tea.KeyEnter {
			raw := strings.TrimSpace(string(n.modalInput))
			n.modal = npModalNone
			lineNum, err := strconv.Atoi(raw)
			if err != nil {
				n.statusMsg = fmt.Sprintf("Número de línea inválido: %q", raw)
				return false
			}
			if lineNum < 1 {
				lineNum = 1
			}
			if lineNum > len(n.lines) {
				lineNum = len(n.lines)
			}
			n.row = lineNum - 1
			n.col = 0
			n.statusMsg = fmt.Sprintf("Saltado a línea %d.", lineNum)
			return false
		}
		n.handleModalLineEdit(msg)
		return false
	}

	return false
}

func (n *NotepadModel) runPendingAction() bool {
	act := n.pendingAction
	n.pendingAction = ""
	n.modal = npModalNone
	switch act {
	case "exit":
		return true
	case "new":
		n.resetBuffer()
		return false
	case "open":
		n.openBrowserModal()
		return false
	}
	return false
}

func (n *NotepadModel) handleModalLineEdit(msg tea.KeyMsg) {
	switch msg.Type {
	case tea.KeyLeft:
		if n.modalInputCursor > 0 {
			n.modalInputCursor--
		}
	case tea.KeyRight:
		if n.modalInputCursor < len(n.modalInput) {
			n.modalInputCursor++
		}
	case tea.KeyHome:
		n.modalInputCursor = 0
	case tea.KeyEnd:
		n.modalInputCursor = len(n.modalInput)
	case tea.KeyBackspace:
		if n.modalInputCursor > 0 {
			n.modalInput = append(n.modalInput[:n.modalInputCursor-1], n.modalInput[n.modalInputCursor:]...)
			n.modalInputCursor--
		}
	case tea.KeyDelete:
		if n.modalInputCursor < len(n.modalInput) {
			n.modalInput = append(n.modalInput[:n.modalInputCursor], n.modalInput[n.modalInputCursor+1:]...)
		}
	case tea.KeySpace:
		n.insertModalRunes([]rune{' '})
	case tea.KeyRunes:
		if len(msg.Runes) > 0 {
			n.insertModalRunes(msg.Runes)
		}
	}
}

func (n *NotepadModel) insertModalRunes(rs []rune) {
	out := make([]rune, 0, len(n.modalInput)+len(rs))
	out = append(out, n.modalInput[:n.modalInputCursor]...)
	out = append(out, rs...)
	out = append(out, n.modalInput[n.modalInputCursor:]...)
	n.modalInput = out
	n.modalInputCursor += len(rs)
}

func runeDisplayWidth(line []rune, upTo int) int {
	if upTo > len(line) {
		upTo = len(line)
	}
	col := 0
	for i := 0; i < upTo; i++ {
		if line[i] == '\t' {
			col += notepadTabWidth - (col % notepadTabWidth)
		} else {
			col += runewidth.RuneWidth(line[i])
		}
	}
	return col
}

func (n *NotepadModel) ensureCursorVisible(bodyHeight, textWidth int) {
	if bodyHeight < 1 {
		bodyHeight = 1
	}
	if textWidth < 10 {
		textWidth = 10
	}
	if n.row < n.scrollY {
		n.scrollY = n.row
	}
	if n.row >= n.scrollY+bodyHeight {
		n.scrollY = n.row - bodyHeight + 1
	}
	if n.scrollY < 0 {
		n.scrollY = 0
	}

	curDisp := runeDisplayWidth(n.lines[n.row], n.col)
	if curDisp < n.scrollX {
		n.scrollX = curDisp
	}
	if curDisp >= n.scrollX+textWidth {
		n.scrollX = curDisp - textWidth + 1
	}
	if n.scrollX < 0 {
		n.scrollX = 0
	}
}

// View renders the Norton Commander / Borland SideKick Notepad at exact width x height.
func (n *NotepadModel) View(width, height int) string {
	if width < 50 {
		width = 80
	}
	if height < 15 {
		height = 24
	}

	// Row 1: Top bar
	dispName := "(sin título)"
	if n.filePath != "" {
		dispName = n.filePath
		maxPath := width - 38
		if maxPath < 12 {
			maxPath = 12
		}
		if runewidth.StringWidth(dispName) > maxPath {
			dispName = ".." + dispName[max(0, len(dispName)-(maxPath-2)):]
		}
	}
	modBadge := ""
	if n.dirty {
		modBadge = " [*MOD*]"
	}
	leftTop := fmt.Sprintf(" NOTEPAD │ %s%s", dispName, modBadge)
	rightTop := fmt.Sprintf("Lín %d/%d  Col %d ", n.row+1, len(n.lines), n.col+1)
	padTop := width - runewidth.StringWidth(leftTop) - runewidth.StringWidth(rightTop)
	topText := leftTop
	if padTop > 0 {
		topText += makeSpaces(padTop) + rightTop
	} else {
		topText += " " + rightTop
	}
	headerLine := ncFillSpan(topText, width, ncTopBarStyle)

	// Bottom function bar (Norton Commander F1..F10)
	bottomBar := RenderNCFunctionBar([]BottomBarItem{
		{Key: "F1", Label: "Ayuda"},
		{Key: "F2", Label: "Guardar"},
		{Key: "F3", Label: "Abrir"},
		{Key: "F4", Label: "Nuevo"},
		{Key: "F5", Label: "Buscar"},
		{Key: "F6", Label: "GuardCom"},
		{Key: "F7", Label: "IrLín"},
		{Key: "F8", Label: "BorLín"},
		{Key: "F9", Label: "Deshac"},
		{Key: "F10", Label: "Salir"},
	}, width)

	// Optional modal overlay
	if n.modal != npModalNone {
		modalBox := n.renderModal(width)
		return fitModalFrameBg(headerLine, modalBox, bottomBar, width, height, NCBlue)
	}

	// Body height = height - header(1) - status(1) - fnBar(1)
	boxHeight := height - 3
	if boxHeight < 5 {
		boxHeight = 5
	}
	contentCap := boxHeight - 2
	gutterWidth := 7 // "%4d │ "
	textWidth := width - 4 - gutterWidth
	if textWidth < 10 {
		textWidth = 10
	}

	n.ensureCursorVisible(contentCap, textWidth)

	gutterStyle := lipgloss.NewStyle().Foreground(NCGray).Background(NCBlue)
	textStyle := lipgloss.NewStyle().Foreground(NCWhite).Background(NCBlue)
	cursorStyle := lipgloss.NewStyle().Bold(true).Foreground(NCBlack).Background(NCYellow)
	searchStyle := lipgloss.NewStyle().Foreground(NCBlack).Background(NCBrightCyan)

	var qLower []rune
	if n.lastSearch != "" {
		qLower = []rune(strings.ToLower(n.lastSearch))
	}

	editorLines := make([]string, 0, contentCap)
	for i := 0; i < contentCap; i++ {
		lineIdx := n.scrollY + i
		if lineIdx >= len(n.lines) {
			editorLines = append(editorLines, gutterStyle.Render("     │ "))
			continue
		}
		gutter := gutterStyle.Render(fmt.Sprintf("%4d │ ", lineIdx+1))
		rendered := n.renderEditorLine(n.lines[lineIdx], lineIdx == n.row, n.col, n.scrollX, textWidth, qLower, textStyle, cursorStyle, searchStyle)
		editorLines = append(editorLines, gutter+rendered)
	}

	boxTitle := "EDITOR DE TEXTO"
	if n.filePath != "" {
		boxTitle = filepath.Base(n.filePath)
		if n.dirty {
			boxTitle += " *"
		}
	}
	box := DrawDoubleBox(boxTitle, editorLines, width, boxHeight, NCYellow, NCBrightCyan, NCBlue)

	statusText := n.statusMsg
	if statusText == "" {
		statusText = "[Ctrl+S Guardar] [Ctrl+O Abrir] [Ctrl+F Buscar] [Ctrl+Z Deshacer] [Ctrl+C/V Copiar/Pegar]"
	}
	statusLine := ncFillSpan(" "+statusText, width, ncStatusBarStyle)

	return headerLine + "\n" + box + "\n" + statusLine + "\n" + bottomBar
}

func (n *NotepadModel) renderEditorLine(
	line []rune,
	isCurrent bool,
	cursorCol int,
	scrollX int,
	textWidth int,
	qLower []rune,
	textStyle, cursorStyle, searchStyle lipgloss.Style,
) string {
	// Identify search match rune ranges
	var matchMask []bool
	if len(qLower) > 0 && len(line) >= len(qLower) {
		lower := []rune(strings.ToLower(string(line)))
		matchMask = make([]bool, len(line))
		idx := 0
		for idx <= len(lower)-len(qLower) {
			pos := findRunesSubslice(lower[idx:], qLower)
			if pos < 0 {
				break
			}
			for j := 0; j < len(qLower); j++ {
				matchMask[idx+pos+j] = true
			}
			idx += pos + max(1, len(qLower))
		}
	}

	var sb strings.Builder
	dispCol := 0
	emitted := 0
	cursorDrawn := false

	emitCell := func(ch string, w int, st lipgloss.Style) {
		if w <= 0 {
			return
		}
		if dispCol+w <= scrollX {
			dispCol += w
			return
		}
		if emitted+w > textWidth {
			dispCol += w
			return
		}
		sb.WriteString(st.Render(ch))
		dispCol += w
		emitted += w
	}

	for i, r := range line {
		atCursor := isCurrent && i == cursorCol
		isMatch := len(matchMask) > i && matchMask[i]
		st := textStyle
		if isMatch {
			st = searchStyle
		}
		if atCursor {
			st = cursorStyle
			cursorDrawn = true
		}

		if r == '\t' {
			tw := notepadTabWidth - (dispCol % notepadTabWidth)
			for t := 0; t < tw; t++ {
				cellSt := textStyle
				if isMatch {
					cellSt = searchStyle
				}
				if atCursor && t == 0 {
					cellSt = cursorStyle
				}
				emitCell(" ", 1, cellSt)
			}
		} else {
			rw := runewidth.RuneWidth(r)
			if rw <= 0 {
				rw = 1
			}
			emitCell(string(r), rw, st)
		}
	}

	if isCurrent && !cursorDrawn && cursorCol >= len(line) {
		emitCell(" ", 1, cursorStyle)
	}
	if emitted < textWidth {
		sb.WriteString(textStyle.Render(makeSpaces(textWidth - emitted)))
	}
	return sb.String()
}

func (n *NotepadModel) renderModal(width int) string {
	wStyle := lipgloss.NewStyle().Foreground(NCWhite).Background(NCBlue)
	yStyle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCBlue)
	cStyle := lipgloss.NewStyle().Foreground(NCBrightCyan).Background(NCBlue)
	selStyle := ncSelectedBarStyle

	boxW := min(68, max(44, width-6))
	innerW := boxW - 4

	switch n.modal {
	case npModalHelp:
		row := func(k, d string) string {
			return wStyle.Render(" ") + yStyle.Render(fmt.Sprintf("%-14s", k)) + wStyle.Render(" : "+d)
		}
		lines := []string{
			yStyle.Render("NOTEPAD - ATAJOS DE TECLADO (NORTON / SIDEKICK)"),
			ncDividerSentinel,
			row("F1", "Mostrar esta ayuda"),
			row("F2 / Ctrl+S", "Guardar cambios"),
			row("F3 / Ctrl+O", "Abrir archivo (explorador Norton; Tab cambia foco)"),
			row("F4", "Nuevo documento en blanco"),
			row("F5 / Ctrl+F", "Buscar texto (Ctrl+N repetir búsqueda)"),
			row("F6", "Guardar como..."),
			row("F7 / Ctrl+G", "Ir a número de línea"),
			row("F8 / Ctrl+Y", "Borrar línea actual (y copiarla)"),
			row("F9 / Ctrl+Z", "Deshacer último cambio"),
			row("Ctrl+C / Ctrl+V", "Copiar / Pegar línea actual"),
			row("Ctrl+D", "Duplicar línea actual"),
			row("F10 / Esc", "Salir del Notepad (pregunta si hay cambios)"),
			ncDividerSentinel,
			ncDimStyle.Render("Pulsa [Esc], [Enter] o [F1] para continuar."),
		}
		return DrawDoubleBox("AYUDA DEL NOTEPAD", lines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)

	case npModalConfirmDiscard:
		name := "(sin título)"
		if n.filePath != "" {
			name = filepath.Base(n.filePath)
		}
		rText := lipgloss.NewStyle().Foreground(NCWhite).Background(NCRedBg)
		rTitle := lipgloss.NewStyle().Bold(true).Foreground(NCYellow).Background(NCRedBg)
		rBtn := lipgloss.NewStyle().Bold(true).Foreground(NCBlack).Background(NCCyan)
		lines := []string{
			rTitle.Render("CAMBIOS SIN GUARDAR"),
			rText.Render(fmt.Sprintf("¿Guardar cambios en %q antes de continuar?", name)),
			"",
			rText.Render(" ") + rBtn.Render("[s / Enter]") + rText.Render(" Guardar   ") +
				rBtn.Render("[n]") + rText.Render(" Descartar   ") +
				rBtn.Render("[Esc]") + rText.Render(" Cancelar"),
		}
		return DrawDoubleBox("ATENCIÓN", lines, min(62, boxW), 0, NCYellow, NCWhite, NCRedBg)

	case npModalSaveAs:
		lines := []string{
			yStyle.Render("Ruta de archivo para guardar:"),
			n.renderInputField(innerW, true),
			"",
			ncDimStyle.Render("[Enter: Guardar]  [Esc: Cancelar]"),
		}
		return DrawDoubleBox("GUARDAR COMO (F6)", lines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)

	case npModalSearch:
		lines := []string{
			yStyle.Render("Texto a buscar (insensible a mayúsculas):"),
			n.renderInputField(innerW, true),
			"",
			ncDimStyle.Render("[Enter: Buscar]  [Ctrl+N: Siguiente]  [Esc: Cancelar]"),
		}
		return DrawDoubleBox("BUSCAR (F5)", lines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)

	case npModalGoto:
		lines := []string{
			yStyle.Render(fmt.Sprintf("Ir a línea (1..%d):", len(n.lines))),
			n.renderInputField(min(20, innerW), true),
			"",
			ncDimStyle.Render("[Enter: Saltar]  [Esc: Cancelar]"),
		}
		return DrawDoubleBox("IR A LÍNEA (F7)", lines, min(48, boxW), 0, NCYellow, NCBrightCyan, NCBlue)

	case npModalOpen:
		focusHint := "[Tab: Ir a lista]"
		if n.browseFocusList {
			focusHint = "[Tab: Editar ruta]"
		}
		lines := []string{
			cStyle.Render("Ruta: ") + n.renderInputField(max(12, innerW-6), !n.browseFocusList),
			ncDividerSentinel,
			ncDimStyle.Render(truncateString("Dir: "+n.browseDir, innerW)),
		}
		maxRows := 9
		start := 0
		if n.browseCursor >= maxRows {
			start = n.browseCursor - maxRows + 1
		}
		end := min(len(n.browseEntries), start+maxRows)
		for i := start; i < end; i++ {
			e := n.browseEntries[i]
			meta := "[DIR]"
			if !e.IsDir {
				meta = formatCompactSize(e.Size)
			}
			label := fmt.Sprintf(" %-*s %8s ", max(10, innerW-12), truncateString(e.Name, max(10, innerW-12)), meta)
			if i == n.browseCursor && n.browseFocusList {
				lines = append(lines, ncFillSpan(label, innerW, selStyle))
			} else if e.IsDir {
				lines = append(lines, ncFillSpan(label, innerW, yStyle))
			} else {
				lines = append(lines, ncFillSpan(label, innerW, wStyle))
			}
		}
		if len(n.browseEntries) == 0 {
			lines = append(lines, ncDimStyle.Render("  (Directorio vacío)"))
		}
		lines = append(lines, ncDividerSentinel)
		lines = append(lines, ncDimStyle.Render(fmt.Sprintf("[Enter: Abrir] %s [Esc: Cancelar]", focusHint)))
		return DrawDoubleBox("ABRIR ARCHIVO (F3)", lines, boxW, 0, NCYellow, NCBrightCyan, NCBlue)
	}

	return ""
}

func (n *NotepadModel) renderInputField(fieldWidth int, focused bool) string {
	if fieldWidth < 4 {
		fieldWidth = 4
	}
	baseStyle := lipgloss.NewStyle().Foreground(NCBlack).Background(NCCyan)
	if !focused {
		baseStyle = lipgloss.NewStyle().Foreground(NCWhite).Background(NCDarkBlue)
	}
	curStyle := lipgloss.NewStyle().Bold(true).Foreground(NCBlack).Background(NCYellow)

	text := n.modalInput
	start := 0
	if n.modalInputCursor >= fieldWidth-1 {
		start = n.modalInputCursor - (fieldWidth - 2)
	}
	var sb strings.Builder
	emitted := 0
	cursorDrawn := false
	for i := start; i < len(text) && emitted < fieldWidth; i++ {
		if focused && i == n.modalInputCursor {
			sb.WriteString(curStyle.Render(string(text[i])))
			cursorDrawn = true
		} else {
			sb.WriteString(baseStyle.Render(string(text[i])))
		}
		emitted += max(1, runewidth.RuneWidth(text[i]))
	}
	if focused && !cursorDrawn && emitted < fieldWidth {
		sb.WriteString(curStyle.Render(" "))
		emitted++
	}
	if emitted < fieldWidth {
		sb.WriteString(baseStyle.Render(makeSpaces(fieldWidth - emitted)))
	}
	return sb.String()
}

func formatCompactSize(b int64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%dB", b)
	}
}

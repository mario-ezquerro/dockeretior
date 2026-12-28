package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func sendRunes(n *NotepadModel, s string) {
	for _, r := range s {
		if r == ' ' {
			n.Update(tea.KeyMsg{Type: tea.KeySpace}, 10)
		} else {
			n.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, 10)
		}
	}
}

func TestNotepadEditingUTF8UndoAndLineOps(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.txt")
	n := NewNotepad(dir)
	if err := n.OpenFile(target); err != nil {
		t.Fatalf("OpenFile new target failed: %v", err)
	}

	// UTF-8 Spanish text + space + tab + enter auto-indent
	n.Update(tea.KeyMsg{Type: tea.KeyTab}, 10)
	sendRunes(n, "españa 10€ árbol")
	n.Update(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	sendRunes(n, "segunda")

	if got := n.Content(); got != "  españa 10€ árbol\n  segunda" {
		t.Fatalf("unexpected buffer content: %q", got)
	}
	if !n.Dirty() {
		t.Fatalf("expected buffer to be marked dirty")
	}

	// Backspace joins line back if at start
	n.Update(tea.KeyMsg{Type: tea.KeyHome}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyBackspace}, 10)
	if got := n.Content(); got != "  españa 10€ árbol  segunda" {
		t.Fatalf("unexpected content after line join: %q", got)
	}

	// Undo restores the split line
	n.Update(tea.KeyMsg{Type: tea.KeyF9}, 10)
	if got := n.Content(); got != "  españa 10€ árbol\n  segunda" {
		t.Fatalf("undo did not restore split line: %q", got)
	}

	// F8 deletes current line and saves to clipboard
	n.Update(tea.KeyMsg{Type: tea.KeyF8}, 10)
	if got := n.Content(); got != "  españa 10€ árbol" {
		t.Fatalf("F8 delete line failed: %q", got)
	}

	// Ctrl+C must NOT exit Notepad; it copies current line
	if exit := n.Update(tea.KeyMsg{Type: tea.KeyCtrlC}, 10); exit {
		t.Fatalf("Ctrl+C inside Notepad must not request exit")
	}
	if n.clipboard != "  españa 10€ árbol" {
		t.Fatalf("expected clipboard to hold current line, got %q", n.clipboard)
	}

	// Enter + Ctrl+V pastes line
	n.Update(tea.KeyMsg{Type: tea.KeyEnd}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyHome}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyCtrlV}, 10)
	if !strings.Contains(n.Content(), "\n  españa 10€ árbol") {
		t.Fatalf("paste failed: %q", n.Content())
	}

	// Delete key joins line from end
	n.row = 0
	n.col = len(n.lines[0])
	n.Update(tea.KeyMsg{Type: tea.KeyDelete}, 10)
	if len(n.lines) != 1 {
		t.Fatalf("expected Delete at EOL to join lines, got %d lines", len(n.lines))
	}
}

func TestNotepadSearchGotoAndSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.conf")
	if err := os.WriteFile(path, []byte("alpha=1\nbeta=2\ngamma=3\nBETA=4\n"), 0640); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	n := NewNotepad(dir)
	if err := n.OpenFile(path); err != nil {
		t.Fatalf("OpenFile: %v", err)
	}

	// Search with F5 (case-insensitive)
	n.Update(tea.KeyMsg{Type: tea.KeyF5}, 10)
	for _, r := range "beta" {
		n.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, 10)
	}
	n.Update(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	if n.row != 1 || n.col != 0 {
		t.Fatalf("expected first match at (1,0), got (%d,%d)", n.row, n.col)
	}

	// Repeat search with Ctrl+N
	n.Update(tea.KeyMsg{Type: tea.KeyCtrlN}, 10)
	if n.row != 3 || n.col != 0 {
		t.Fatalf("expected second match at (3,0), got (%d,%d)", n.row, n.col)
	}

	// Wrap around with Ctrl+N
	n.Update(tea.KeyMsg{Type: tea.KeyCtrlN}, 10)
	if n.row != 1 || n.col != 0 {
		t.Fatalf("expected wrapped match at (1,0), got (%d,%d)", n.row, n.col)
	}

	// Go to line 3 with F7
	n.Update(tea.KeyMsg{Type: tea.KeyF7}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyBackspace}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}}, 10)
	n.Update(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	if n.row != 2 {
		t.Fatalf("expected row=2 (line 3), got %d", n.row)
	}

	// Edit + Save (F2) preserves file contents and permissions
	n.Update(tea.KeyMsg{Type: tea.KeyEnd}, 10)
	sendRunes(n, " # ok")
	n.Update(tea.KeyMsg{Type: tea.KeyF2}, 10)
	if n.Dirty() {
		t.Fatalf("expected dirty=false after F2 save")
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved: %v", err)
	}
	if !strings.Contains(string(saved), "gamma=3 # ok") {
		t.Fatalf("unexpected saved content: %q", string(saved))
	}

	// Save As (F6)
	other := filepath.Join(dir, "copy.conf")
	n.Update(tea.KeyMsg{Type: tea.KeyF6}, 10)
	n.modalInput = []rune(other)
	n.modalInputCursor = len(n.modalInput)
	n.Update(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	if n.FilePath() != other {
		t.Fatalf("expected FilePath=%s, got %s", other, n.FilePath())
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("SaveAs file missing: %v", err)
	}
}

func TestNotepadOpenValidationAndUnsavedGuard(t *testing.T) {
	dir := t.TempDir()
	binFile := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binFile, []byte{'a', 'b', 0x00, 'c'}, 0644); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	bigFile := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(bigFile, make([]byte, maxNotepadFileSize+1), 0644); err != nil {
		t.Fatalf("write big file: %v", err)
	}
	textFile := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(textFile, []byte("hola mundo"), 0644); err != nil {
		t.Fatalf("write ok file: %v", err)
	}

	n := NewNotepad(dir)
	if err := n.OpenFile(binFile); err == nil {
		t.Errorf("expected binary file to be rejected")
	}
	if err := n.OpenFile(bigFile); err == nil {
		t.Errorf("expected oversized file to be rejected")
	}
	if err := n.OpenFile(dir); err == nil {
		t.Errorf("expected directory to be rejected")
	}

	// Browse modal opens textFile via cursor
	if err := n.OpenFile(textFile); err != nil {
		t.Fatalf("OpenFile ok.txt: %v", err)
	}
	n.Update(tea.KeyMsg{Type: tea.KeyF3}, 10)
	if n.modal != npModalOpen {
		t.Fatalf("expected npModalOpen on F3")
	}
	found := false
	for i, e := range n.browseEntries {
		if e.Name == "ok.txt" {
			n.browseCursor = i
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected ok.txt in browser entries")
	}
	n.Update(tea.KeyMsg{Type: tea.KeyEnter}, 10)
	if n.modal != npModalNone || n.Content() != "hola mundo" {
		t.Fatalf("expected browser Enter to load ok.txt, modal=%d content=%q", n.modal, n.Content())
	}

	// Unsaved guard: cancel, discard, and save-and-exit
	sendRunes(n, "!")
	if exit := n.Update(tea.KeyMsg{Type: tea.KeyF10}, 10); exit || n.modal != npModalConfirmDiscard {
		t.Fatalf("expected confirm discard dialog on F10 when dirty")
	}
	// Cancel with Esc
	n.Update(tea.KeyMsg{Type: tea.KeyEsc}, 10)
	if n.modal != npModalNone || !n.Dirty() {
		t.Fatalf("expected Esc to cancel discard modal and keep dirty=true")
	}
	// Save and exit with Enter
	n.Update(tea.KeyMsg{Type: tea.KeyEsc}, 10)
	if exit := n.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}}, 10); !exit {
		t.Fatalf("expected 's' in confirm modal to save and exit")
	}
	saved, _ := os.ReadFile(textFile)
	if string(saved) != "!hola mundo" {
		t.Fatalf("unexpected saved content after save-and-exit: %q", string(saved))
	}

	// Discard and exit
	sendRunes(n, "x")
	n.Update(tea.KeyMsg{Type: tea.KeyF10}, 10)
	if exit := n.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}, 10); !exit {
		t.Fatalf("expected 'n' in confirm modal to discard and exit")
	}
}

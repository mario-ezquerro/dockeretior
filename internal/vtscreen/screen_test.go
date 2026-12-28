package vtscreen

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

func stripEsc(s string) string {
	var sb strings.Builder
	inEsc := false
	for _, r := range s {
		if r == '\x1b' {
			inEsc = true
			continue
		}
		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func TestScreenTextScrollAndCursor(t *testing.T) {
	sc := New(20, 4)
	_, _ = sc.Write([]byte("line1\r\nline2\r\nline3\r\nline4\r\nline5"))

	sn := sc.Snapshot()
	if got := strings.TrimSpace(sn.RenderLine(0)); got != "line2" {
		t.Errorf("row 0 after scroll = %q, want line2", got)
	}
	if got := strings.TrimSpace(sn.RenderLine(3)); got != "line5" {
		t.Errorf("row 3 after scroll = %q, want line5", got)
	}

	// Cursor positioning + erase to EOL + OSC title ignored
	_, _ = sc.Write([]byte("\x1b]0;Window Title\x07\x1b[2;1Hhello\x1b[K"))
	sn = sc.Snapshot()
	if got := strings.TrimSpace(sn.RenderLine(1)); got != "hello" {
		t.Errorf("row 1 after CSI H/K = %q, want hello", got)
	}
	_, _ = sc.Write([]byte("\x1b[2J\x1b[1;1Hclean"))
	sn = sc.Snapshot()
	if got := strings.TrimSpace(sn.RenderLine(0)); got != "clean" {
		t.Errorf("row 0 after 2J = %q, want clean", got)
	}
	if got := strings.TrimSpace(sn.RenderLine(3)); got != "" {
		t.Errorf("row 3 after 2J should be blank, got %q", got)
	}
}

func TestScreenStreamingUTF8AndSGR(t *testing.T) {
	sc := New(20, 3)
	payload := []byte("\x1b[32mñ\x1b[38;5;208m€\x1b[38;2;10;20;30m界\x1b[0m!")
	// Feed 1 byte at a time to exercise streaming UTF-8 and CSI splits.
	for _, b := range payload {
		_, _ = sc.Write([]byte{b})
	}
	sn := sc.Snapshot()
	line := sn.RenderLine(0)
	if !strings.Contains(line, "\x1b[0;32m") || !strings.Contains(line, "\x1b[0;38;5;208m") || !strings.Contains(line, "\x1b[0;38;2;10;20;30m") {
		t.Errorf("missing expected SGR sequences in %q", line)
	}
	if !strings.HasSuffix(stripEsc(line), strings.Repeat(" ", 20-5)) || !strings.HasPrefix(stripEsc(line), "ñ€界!") {
		t.Errorf("unexpected rendered text: %q", stripEsc(line))
	}
	if w := runewidth.StringWidth(stripEsc(line)); w != 20 {
		t.Errorf("expected exact width 20, got %d", w)
	}

	// RenderRange slicing across wide rune '界' (cols 2..4) must stay exact width and not bleed ANSI.
	left := sn.RenderRange(0, 0, 3)
	if w := runewidth.StringWidth(stripEsc(left)); w != 3 {
		t.Errorf("left split width = %d, want 3 (%q)", w, left)
	}
	if !strings.HasSuffix(left, "\x1b[0m") {
		t.Errorf("expected left slice to reset SGR to prevent bleed: %q", left)
	}
	right := sn.RenderRange(0, 3, 6)
	if w := runewidth.StringWidth(stripEsc(right)); w != 3 {
		t.Errorf("right split width = %d, want 3 (%q)", w, right)
	}
}

func TestScreenAltScreenRestore(t *testing.T) {
	sc := New(20, 3)
	_, _ = sc.Write([]byte("user@host:~$ ls\r\nfile.txt"))
	_, _ = sc.Write([]byte("\x1b[?1049h\x1b[1;1HALT SCREEN"))
	if got := strings.TrimSpace(sc.Snapshot().RenderLine(0)); got != "ALT SCREEN" {
		t.Fatalf("expected ALT SCREEN, got %q", got)
	}
	_, _ = sc.Write([]byte("\x1b[?1049l"))
	sn := sc.Snapshot()
	if got := strings.TrimSpace(sn.RenderLine(0)); got != "user@host:~$ ls" {
		t.Fatalf("primary row 0 not restored: %q", got)
	}
	if got := strings.TrimSpace(sn.RenderLine(1)); got != "file.txt" {
		t.Fatalf("primary row 1 not restored: %q", got)
	}
}

package main

import (
	"io"
	"sync"
	"testing"
)

func TestIsTriggerSequence(t *testing.T) {
	positives := []struct {
		name string
		seq  []byte
	}{
		{"Ctrl+Backslash", []byte{0x1c}},
		{"Ctrl+Space", []byte{0x00}},
		{"Ctrl+Bracket", []byte{0x1d}},
		{"Ctrl+Alt+Space ESC+NUL", []byte{0x1b, 0x00}},
		{"Ctrl+Alt+Space ESC+Space", []byte{0x1b, 0x20}},
		{"Ctrl+Alt+Space ESC+NBSP", []byte{0x1b, 0xc2, 0xa0}},
		{"F12 standard", []byte{0x1b, '[', '2', '4', '~'}},
	}
	for _, tc := range positives {
		if !isTriggerSequence(tc.seq) {
			t.Errorf("expected %s (%v) to match trigger sequence", tc.name, tc.seq)
		}
	}

	negatives := []struct {
		name string
		seq  []byte
	}{
		{"empty", nil},
		{"plain char", []byte{'a'}},
		{"F1 VT sequence (must NOT trigger)", []byte{0x1b, '[', '1', '1', '~'}},
		{"F4 SS3 sequence (must NOT trigger)", []byte{0x1b, 'O', 'S'}},
		{"Arrow up", []byte{0x1b, '[', 'A'}},
		{"Ctrl+C", []byte{0x03}},
	}
	for _, tc := range negatives {
		if isTriggerSequence(tc.seq) {
			t.Errorf("expected %s (%v) NOT to match trigger sequence", tc.name, tc.seq)
		}
	}
}

func TestChanReaderConcurrent(t *testing.T) {
	r := newChanReader(8)

	var wg sync.WaitGroup
	var got []byte
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 4)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				got = append(got, buf[:n]...)
			}
			if err == io.EOF {
				return
			}
			if err != nil {
				t.Errorf("unexpected read error: %v", err)
				return
			}
		}
	}()

	if _, err := r.Write([]byte("hello ")); err != nil {
		t.Fatalf("write 1 failed: %v", err)
	}
	if _, err := r.Write([]byte("world")); err != nil {
		t.Fatalf("write 2 failed: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
	if _, err := r.Write([]byte("after")); err != io.ErrClosedPipe {
		t.Errorf("expected ErrClosedPipe after close, got %v", err)
	}

	wg.Wait()
	if string(got) != "hello world" {
		t.Errorf("got %q, want %q", string(got), "hello world")
	}
}

func TestResolveRunMode(t *testing.T) {
	cases := []struct {
		name           string
		sup, tuiF      bool
		cont, np       bool
		active, isTTY  bool
		want           string
	}{
		{"default interactive TTY becomes resident supervisor", false, false, false, false, false, true, "supervisor"},
		{"already active inside supervisor opens direct TUI", false, false, false, false, true, true, "tui"},
		{"non-TTY falls back to tui", false, false, false, false, false, false, "tui"},
		{"explicit --tui overrides default", false, true, false, false, false, true, "tui"},
		{"explicit --containers opens direct tui", false, false, true, false, false, true, "tui"},
		{"explicit --supervisor forces supervisor", true, false, false, false, true, false, "supervisor"},
		{"explicit --notepad always opens notepad", true, true, true, true, true, true, "notepad"},
	}
	for _, tc := range cases {
		got := resolveRunMode(tc.sup, tc.tuiF, tc.cont, tc.np, tc.active, tc.isTTY)
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStripSSHBlock(t *testing.T) {
	in := "export PATH=$PATH:/bin\n" + sshBlockStart + "\nexec dockeretior\n" + sshBlockEnd + "\necho done\n"
	out, changed := stripSSHBlock(in)
	if !changed {
		t.Fatalf("expected block to be stripped")
	}
	if out != "export PATH=$PATH:/bin\necho done\n" {
		t.Fatalf("unexpected result: %q", out)
	}
	if _, again := stripSSHBlock(out); again {
		t.Fatalf("expected second strip to be no-op")
	}
}

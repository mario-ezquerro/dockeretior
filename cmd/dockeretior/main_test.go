package main

import (
	"bytes"
	"io"
	"strings"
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

func TestResolveTelemetryAddr(t *testing.T) {
	cases := []struct {
		name                           string
		pTel, pTeli, mAddr, eP, eAddr  string
		wantAddr                       string
		wantExplicit                   bool
		wantErr                        bool
	}{
		{"default", "", "", "", "", "", ":8080", false, false},
		{"env metrics addr", "", "", "", "", ":9001", ":9001", false, false},
		{"env port overrides env addr", "", "", "", "9002", ":9001", ":9002", false, false},
		{"metrics-addr overrides env", "", "", "127.0.0.1:9003", "9002", ":9001", "127.0.0.1:9003", true, false},
		{"port-telemetri alias overrides metrics-addr", "", "9090", "127.0.0.1:9003", "", "", ":9090", true, false},
		{"port-telemetry highest precedence", "9100", "9090", ":8080", "", "", ":9100", true, false},
		{"invalid port returns error", "99999", "", "", "", "", "", true, true},
	}
	for _, tc := range cases {
		addr, exp, err := resolveTelemetryAddr(tc.pTel, tc.pTeli, tc.mAddr, tc.eP, tc.eAddr)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s: expected error, got addr=%q", tc.name, addr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tc.name, err)
			continue
		}
		if addr != tc.wantAddr || exp != tc.wantExplicit {
			t.Errorf("%s: got (%q, %t), want (%q, %t)", tc.name, addr, exp, tc.wantAddr, tc.wantExplicit)
		}
	}
}

func TestPromptPortFallback(t *testing.T) {
	var out bytes.Buffer
	got, ok := promptPortFallback(strings.NewReader("\n"), &out, ":8080", ":8081")
	if !ok || got != ":8081" {
		t.Errorf("empty enter: got (%q, %t), want (:8081, true)", got, ok)
	}
	got, ok = promptPortFallback(strings.NewReader("s\n"), &out, ":8080", ":8081")
	if !ok || got != ":8081" {
		t.Errorf("'s': got (%q, %t), want (:8081, true)", got, ok)
	}
	got, ok = promptPortFallback(strings.NewReader("9090\n"), &out, ":8080", ":8081")
	if !ok || got != ":9090" {
		t.Errorf("custom port: got (%q, %t), want (:9090, true)", got, ok)
	}
	out.Reset()
	got, ok = promptPortFallback(strings.NewReader("invalid\n9191\n"), &out, ":8080", ":8081")
	if !ok || got != ":9191" || !strings.Contains(out.String(), "❌") {
		t.Errorf("retry invalid then valid: got (%q, %t) out=%q", got, ok, out.String())
	}
	got, ok = promptPortFallback(strings.NewReader("n\n"), &out, ":8080", ":8081")
	if ok {
		t.Errorf("'n' should cancel, got (%q, %t)", got, ok)
	}
}

func TestBuildCleanShellEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"DOCKERETIOR_ACTIVE=1",
		"DOCKERETIOR_DISABLE=0",
		"HOME=/home/rocky",
		"DOCKERETIOR_ACTIVE=yes",
	}
	got := buildCleanShellEnv(in)

	var activeCount, disableCount int
	var hasPath, hasHome, hasDisableOne bool
	for _, kv := range got {
		switch {
		case strings.HasPrefix(kv, "DOCKERETIOR_ACTIVE="):
			activeCount++
		case strings.HasPrefix(kv, "DOCKERETIOR_DISABLE="):
			disableCount++
			if kv == "DOCKERETIOR_DISABLE=1" {
				hasDisableOne = true
			}
		case kv == "PATH=/usr/bin:/bin":
			hasPath = true
		case kv == "HOME=/home/rocky":
			hasHome = true
		}
	}
	if activeCount != 0 {
		t.Errorf("expected DOCKERETIOR_ACTIVE stripped, got %d entries in %v", activeCount, got)
	}
	if disableCount != 1 || !hasDisableOne {
		t.Errorf("expected single DOCKERETIOR_DISABLE=1, got %v", got)
	}
	if !hasPath || !hasHome {
		t.Errorf("expected PATH and HOME preserved, got %v", got)
	}
}

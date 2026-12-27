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

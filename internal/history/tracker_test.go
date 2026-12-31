package history

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryRecordingAndTrends(t *testing.T) {
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "test_history.json")

	store := LoadHistory(storePath)

	snap1 := Snapshot{
		Timestamp:   time.Now().Add(-10 * time.Minute),
		DockerBytes: 10 * 1024 * 1024 * 1024, // 10 GB
		Containers: map[string]ContainerSample{
			"postgres": {
				ID:           "cid1",
				Name:         "postgres",
				MemoryBytes:  200 * 1024 * 1024,
				CPUPercent:   2.5,
				RestartCount: 0,
				State:        "running",
			},
			"api": {
				ID:           "cid2",
				Name:         "api",
				MemoryBytes:  100 * 1024 * 1024,
				CPUPercent:   1.0,
				RestartCount: 1,
				State:        "running",
			},
		},
	}
	if err := store.RecordSnapshot(snap1); err != nil {
		t.Fatalf("failed to record snap1: %v", err)
	}

	snap2 := Snapshot{
		Timestamp:   time.Now(),
		DockerBytes: 15 * 1024 * 1024 * 1024, // +5 GB (+50%)
		Containers: map[string]ContainerSample{
			"postgres": {
				ID:           "cid1",
				Name:         "postgres",
				MemoryBytes:  320 * 1024 * 1024, // +60% > 50MB
				CPUPercent:   3.0,
				RestartCount: 0,
				State:        "running",
			},
			"api": {
				ID:           "cid2",
				Name:         "api",
				MemoryBytes:  102 * 1024 * 1024,
				CPUPercent:   1.2,
				RestartCount: 5,
				State:        "running",
			},
		},
	}
	if err := store.RecordSnapshot(snap2); err != nil {
		t.Fatalf("failed to record snap2: %v", err)
	}

	info, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("stat failed: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected history file perm 0600, got %o", info.Mode().Perm())
	}
	if err := os.Chmod(storePath, 0644); err != nil {
		t.Fatal(err)
	}
	store = LoadHistory(storePath)
	info, err = os.Stat(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected loaded history file perm 0600, got %o", info.Mode().Perm())
	}

	trends1 := store.AnalyzeTrends()
	trends2 := store.AnalyzeTrends()
	if len(trends1) != 3 || len(trends2) != 3 {
		t.Fatalf("expected 3 trend findings, got %d / %d", len(trends1), len(trends2))
	}
	for i := range trends1 {
		if trends1[i].Target != trends2[i].Target || trends1[i].Metric != trends2[i].Metric {
			t.Errorf("non-deterministic trend ordering at %d: %+v vs %+v", i, trends1[i], trends2[i])
		}
	}
	// Sorted order after disk: "api" before "postgres"
	if trends1[1].Target != "api" || trends1[2].Target != "postgres" {
		t.Errorf("expected deterministic order [disk, api, postgres], got [%s, %s, %s]",
			trends1[0].Target, trends1[1].Target, trends1[2].Target)
	}
}

func TestHistoryPruningAndFormatBytes(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "prune_history.json")
	store := LoadHistory(storePath)
	for i := 0; i < 505; i++ {
		if err := store.RecordSnapshot(Snapshot{
			Timestamp:   time.Now().Add(time.Duration(i) * time.Second),
			DockerBytes: int64(i),
			Containers:  map[string]ContainerSample{"c": {Name: fmt.Sprintf("c%d", i)}},
		}); err != nil {
			t.Fatalf("record %d failed: %v", i, err)
		}
	}
	if len(store.Snapshots) != 500 {
		t.Errorf("expected 500 retained snapshots, got %d", len(store.Snapshots))
	}
	// Ensure huge uint64 never panics
	if got := formatBytes(math.MaxUint64); got == "" {
		t.Errorf("expected non-empty formatted bytes")
	}
}

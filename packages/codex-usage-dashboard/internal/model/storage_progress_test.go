package model

import (
	"testing"
	"time"
)

func TestStorageIndexProgressValidation(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Minute)
	counter := int64(123)
	negative := int64(-1)
	future := now.Add(time.Second)
	for _, test := range []struct {
		name     string
		progress StorageIndexProgress
		valid    bool
	}{
		{"initial indexing", StorageIndexProgress{State: "indexing", StartedAt: &started, UpdatedAt: now}, true},
		{"counters", StorageIndexProgress{State: "exporting", StartedAt: &started, UpdatedAt: now, Files: &counter, Directories: &counter, AllocatedBytes: &counter}, true},
		{"interrupted heartbeat", StorageIndexProgress{State: "interrupted", StartedAt: &started, UpdatedAt: now}, true},
		{"waiting lock", StorageIndexProgress{State: "waiting", UpdatedAt: now}, true},
		{"failed before start", StorageIndexProgress{State: "failed", UpdatedAt: now}, true},
		{"unknown state", StorageIndexProgress{State: "secret-file-name", UpdatedAt: now}, false},
		{"missing start", StorageIndexProgress{State: "indexing", UpdatedAt: now}, false},
		{"future start", StorageIndexProgress{State: "indexing", StartedAt: &future, UpdatedAt: now}, false},
		{"missing heartbeat", StorageIndexProgress{State: "failed"}, false},
		{"negative counter", StorageIndexProgress{State: "indexing", StartedAt: &started, UpdatedAt: now, Files: &negative}, false},
		{"waiting has counters", StorageIndexProgress{State: "waiting", UpdatedAt: now, Files: &counter}, false},
		{"waiting has start", StorageIndexProgress{State: "waiting", StartedAt: &started, UpdatedAt: now}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.progress.Validate(); (err == nil) != test.valid {
				t.Fatalf("progress validation=%v wantvalid%v", err, test.valid)
			}
		})
	}
}

func TestLiveProgressDoesNotInventCompletedStorageTotals(t *testing.T) {
	now := time.Now().UTC()
	progress := &StorageIndexProgress{State: "indexing", StartedAt: &now, UpdatedAt: now}
	root := StorageRoot{Label: "home", Path: "/home/codex", Scanner: "duc", State: "unavailable", IndexProgress: progress}
	snapshot := StorageSnapshot{SchemaVersion: 1, Username: "codex", ObservedAt: now, Roots: []StorageRoot{root}}
	if err := snapshot.Validate(); err != nil {
		t.Fatal(err)
	}
	snapshot.Roots[0].Scanner = ""
	if err := snapshot.Validate(); err == nil {
		t.Fatal("legacy root accepted live Duc progress")
	}
	snapshot.Roots[0].Scanner = "duc"
	snapshot.Roots[0].AllocatedBytes = 123
	if err := snapshot.Validate(); err == nil {
		t.Fatal("live progress allowed invented unavailable-root totals")
	}
}

package hub

import (
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func TestDucFreshnessUsesIndexCompletionNotPublication(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	indexedAt := now.Add(-6 * time.Hour)
	roots := []model.StorageRoot{{Scanner: "duc", IndexedAt: &indexedAt}}
	if storageReportStale(roots, now, now, now, storageStaleAfter) {
		t.Fatal("six-hour cached index unexpectedly stale")
	}
	indexedAt = now.Add(-15 * time.Hour)
	if !storageReportStale(roots, now, now, now, storageStaleAfter) {
		t.Fatal("new publication incorrectly refreshed old index")
	}
	roots[0].IndexedAt = nil
	if !storageReportStale(roots, now, now, now, storageStaleAfter) {
		t.Fatal("missing index treated as fresh")
	}
}

func TestStorageIndexTimestampsAndCloning(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	indexedAt := now.Add(time.Hour)
	roots := []model.StorageRoot{{Scanner: "duc", IndexedAt: &indexedAt}}
	if storageTimesValid(roots, now, now) {
		t.Fatal("future index timestamp accepted")
	}
	indexedAt = now.Add(-48 * time.Hour)
	if !storageTimesValid(roots, now, now) {
		t.Fatal("stale cached measurement must remain representable")
	}
	snapshot := model.StorageSnapshot{Roots: roots}
	cloned := cloneStorageSnapshot(snapshot)
	*cloned.Roots[0].IndexedAt = now
	if snapshot.Roots[0].IndexedAt.Equal(now) {
		t.Fatal("index timestamp pointer aliased across snapshot clone")
	}
}

package hub

import (
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func TestStorageProgressExpiresOnPublicCopyWithoutChangingCachedMeasurement(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	indexed := now.Add(-6 * time.Hour)
	started := now.Add(-time.Hour)
	heartbeat := now.Add(-31 * time.Second)
	files, dirs, allocated := int64(123), int64(45), int64(6789)
	snapshot := model.StorageSnapshot{ObservedAt: now, Roots: []model.StorageRoot{{Scanner: "duc", IndexedAt: &indexed, IndexProgress: &model.StorageIndexProgress{State: "indexing", StartedAt: &started, UpdatedAt: heartbeat, Files: &files, Directories: &dirs, AllocatedBytes: &allocated}, AllocatedBytes: 1000}}}
	public := cloneStorageSnapshot(snapshot)
	expireStorageIndexProgress(public.Roots, now)
	if public.Roots[0].IndexProgress.State != "interrupted" || snapshot.Roots[0].IndexProgress.State != "indexing" || !public.Roots[0].IndexedAt.Equal(indexed) || public.Roots[0].AllocatedBytes != 1000 {
		t.Fatal("expired progress mutated stored heartbeat or committed totals")
	}
	*public.Roots[0].IndexProgress.Files = 999
	*public.Roots[0].IndexProgress.Directories = 999
	*public.Roots[0].IndexProgress.AllocatedBytes = 999
	*public.Roots[0].IndexProgress.StartedAt = now
	if files != 123 || dirs != 45 || allocated != 6789 || !started.Equal(now.Add(-time.Hour)) {
		t.Fatal("progress counter/time pointers aliased across clone")
	}
	if storageReportStale(public.Roots, now, now, now, storageStaleAfter) {
		t.Fatal("missed live heartbeat incorrectly expired recent committed index")
	}
}

func TestStorageProgressHeartbeatTimeAndTerminalStates(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Hour)
	for _, state := range []string{"indexing", "exporting", "waiting", "failed"} {
		roots := []model.StorageRoot{{Scanner: "duc", IndexProgress: &model.StorageIndexProgress{State: state, StartedAt: &started, UpdatedAt: now.Add(-time.Minute)}}}
		expireStorageIndexProgress(roots, now)
		want := state
		if state == "indexing" || state == "exporting" {
			want = "interrupted"
		}
		if roots[0].IndexProgress.State != want {
			t.Fatalf("state%q expiredto%q want%q", state, roots[0].IndexProgress.State, want)
		}
	}
	roots := []model.StorageRoot{{Scanner: "duc", IndexProgress: &model.StorageIndexProgress{State: "indexing", StartedAt: &started, UpdatedAt: now}}}
	expireStorageIndexProgress(roots, now)
	if roots[0].IndexProgress.State != "indexing" || !storageTimesValid(roots, now, now) {
		t.Fatal("fresh heartbeat not active/accepted")
	}
	roots[0].IndexProgress.UpdatedAt = now.Add(10 * time.Minute)
	if storageTimesValid(roots, now, now) {
		t.Fatal("future heartbeat accepted")
	}
	roots[0].IndexProgress.UpdatedAt = now.Add(-time.Minute)
	if storageTimesValid(roots, now.Add(-time.Hour), now) {
		t.Fatal("heartbeat far newer than publication accepted")
	}
}

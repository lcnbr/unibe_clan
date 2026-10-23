package hub

import (
	"codex-usage-dashboard/internal/model"
	"testing"
	"time"
)

func testSharedQuota(now time.Time) model.SharedFilesystemQuotaSnapshot {
	s := model.SharedFilesystemQuotaSnapshot(testCommonQuota(now))
	s.Scope = "shared"
	s.Roots[0].Label, s.Roots[0].Path, s.Roots[0].Dataset = "shared", "/shared", "tank/shared"
	snapshotBytes := int64(12)
	s.Roots[0].SnapshotBytes = &snapshotBytes
	return s
}

func TestSharedHostAccountingAuthorizationIsolationAndCopies(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}, {Username: "external", UID: 124}}, time.Minute)
	state.now = func() time.Time { return now }
	if state.StorageStatus().Shared != nil {
		t.Fatal("invented unconfigured shared dataset report")
	}
	snapshot := testSharedQuota(now)
	for _, uid := range []uint32{123, 124, 999} {
		if state.ApplySharedFilesystemQuota(uid, snapshot) == nil {
			t.Fatal("non-root host accounting accepted")
		}
	}
	if state.ApplyCommonFilesystemQuota(0, model.CommonFilesystemQuotaSnapshot(snapshot)) == nil {
		t.Fatal("shared overwrote common stream")
	}
	if state.ApplySharedFilesystemQuota(0, model.SharedFilesystemQuotaSnapshot(testCommonQuota(now))) == nil {
		t.Fatal("common overwrote shared stream")
	}
	if err := state.ApplySharedFilesystemQuota(0, snapshot); err != nil {
		t.Fatal(err)
	}
	status := state.StorageStatus()
	if len(status.Users) != 2 || status.Common != nil || status.Users[0].FilesystemQuota != nil || status.Shared == nil || status.Shared.QuotaStale {
		t.Fatal("shared host data changed account/common state")
	}
	*snapshot.Roots[0].SnapshotBytes = 999
	*status.Shared.FilesystemQuota.Roots[0].SnapshotBytes = 888
	if *state.StorageStatus().Shared.FilesystemQuota.Roots[0].SnapshotBytes != 12 {
		t.Fatal("shared snapshot component aliases input/output")
	}
	for _, observed := range []time.Time{now.Add(-time.Second), now.Add(2 * time.Minute), now.Add(-25 * time.Hour)} {
		if state.ApplySharedFilesystemQuota(0, testSharedQuota(observed)) == nil {
			t.Fatal("invalid or out-of-order timestamp accepted")
		}
	}
	now = now.Add(6 * time.Minute)
	if err := state.ApplyCommonFilesystemQuota(0, testCommonQuota(now)); err != nil {
		t.Fatal(err)
	}
	status = state.StorageStatus()
	if !status.Shared.QuotaStale || status.Common.QuotaStale {
		t.Fatal("shared freshness is not independent")
	}
}

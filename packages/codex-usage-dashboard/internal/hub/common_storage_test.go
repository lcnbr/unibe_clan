package hub

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func testCommonStorage(now time.Time) model.CommonStorageSnapshot {
	root := testStorageSnapshot("codex", now).Roots[0]
	root.Label, root.Path = "common", "/common"
	return model.CommonStorageSnapshot{SchemaVersion: 1, Scope: "common", ObservedAt: now, Roots: []model.StorageRoot{root}}
}

func testCommonQuota(now time.Time) model.CommonFilesystemQuotaSnapshot {
	root := testFilesystemQuota("codex", now).Roots[0]
	root.Label, root.Path, root.Dataset = "common", "/common", "tank/common"
	return model.CommonFilesystemQuotaSnapshot{SchemaVersion: 1, Scope: "common", ObservedAt: now, Roots: []model.FilesystemQuotaRoot{root}}
}

func TestCommonHostFeedRequiresDedicatedScannerAndRootQuota(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	state.now = func() time.Time { return now }
	if state.StorageStatus().Common != nil {
		t.Fatal("common feature appears when unconfigured")
	}
	for _, uid := range []uint32{0, 123} {
		if state.SetCommonStorageUID(uid) == nil {
			t.Fatal("root or account UID accepted as common scanner")
		}
	}
	if state.ApplyCommonStorage(456, testCommonStorage(now)) == nil {
		t.Fatal("unregistered scanner accepted")
	}
	if err := state.SetCommonStorageUID(456); err != nil {
		t.Fatal(err)
	}
	if state.SetCommonStorageUID(457) == nil {
		t.Fatal("scanner UID can be reconfigured")
	}
	for _, uid := range []uint32{0, 123, 999} {
		if state.ApplyCommonStorage(uid, testCommonStorage(now)) == nil {
			t.Fatal("wrong common scanner peer accepted")
		}
	}
	for _, uid := range []uint32{123, 456, 999} {
		if state.ApplyCommonFilesystemQuota(uid, testCommonQuota(now)) == nil {
			t.Fatal("non-root common quota accepted")
		}
	}
	before := state.Status().Revision
	scan := testCommonStorage(now)
	if err := state.ApplyCommonStorage(456, scan); err != nil {
		t.Fatal(err)
	}
	if err := state.ApplyCommonFilesystemQuota(0, testCommonQuota(now)); err != nil {
		t.Fatal(err)
	}
	status := state.StorageStatus()
	if len(status.Users) != 1 || status.Users[0].Storage != nil || status.Users[0].FilesystemQuota != nil || status.Common == nil || status.Common.Stale || status.Common.QuotaStale || status.Common.Path != "/common" || state.Status().Revision != before {
		t.Fatal("common host feed modified account state")
	}
	scan.Roots[0].Directories[0].Name = "mutated-input"
	if state.StorageStatus().Common.Storage.Roots[0].Directories[0].Name != ".codex" {
		t.Fatal("common scanner input aliases state")
	}
	status.Common.Storage.Roots[0].Directories[0].Name = "mutated-output"
	*status.Common.FilesystemQuota.Roots[0].UsedBytes = 999
	if state.StorageStatus().Common.Storage.Roots[0].Directories[0].Name != ".codex" || *state.StorageStatus().Common.FilesystemQuota.Roots[0].UsedBytes != 40 {
		t.Fatal("common response aliases state")
	}
}

func TestCommonTimestampAndIndependentFreshness(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	state.now = func() time.Time { return now }
	_ = state.SetCommonStorageUID(456)
	for _, observed := range []time.Time{now.Add(6 * time.Minute), now.Add(-25 * time.Hour)} {
		if state.ApplyCommonStorage(456, testCommonStorage(observed)) == nil {
			t.Fatal("invalid common scan timestamp accepted")
		}
	}
	for _, observed := range []time.Time{now.Add(2 * time.Minute), now.Add(-25 * time.Hour)} {
		if state.ApplyCommonFilesystemQuota(0, testCommonQuota(observed)) == nil {
			t.Fatal("invalid common quota timestamp accepted")
		}
	}
	_ = state.ApplyCommonStorage(456, testCommonStorage(now))
	_ = state.ApplyCommonFilesystemQuota(0, testCommonQuota(now))
	if state.ApplyCommonStorage(456, testCommonStorage(now.Add(-time.Second))) == nil || state.ApplyCommonFilesystemQuota(0, testCommonQuota(now.Add(-time.Second))) == nil {
		t.Fatal("out-of-order common observations accepted")
	}
	now = now.Add(6 * time.Minute)
	common := state.StorageStatus().Common
	if common.Stale || !common.QuotaStale {
		t.Fatal("common quota freshness depends on directory scan")
	}
	now = now.Add(30 * time.Minute)
	if state.StorageStatus().Common.Stale {
		t.Fatal("hourly common scan marked stale using account scan threshold")
	}
	now = now.Add(85 * time.Minute)
	if !state.StorageStatus().Common.Stale {
		t.Fatal("common scan never becomes stale")
	}
}

func TestCommonStorageSocketRoutesOnlyRegisteredPeer(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("dedicated common scanner is deliberately non-root")
	}
	uid := uint32(os.Getuid())
	state, _ := New([]Identity{{Username: "codex", UID: uid + 1}}, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	socket := filepath.Join(t.TempDir(), "storage.sock")
	server := &IngestServer{Hub: state, Storage: true, SocketPath: socket, ReadTimeout: time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if info, err := os.Lstat(socket); err == nil && info.Mode().Perm() == 0660 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("common socket did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	payload, _ := json.Marshal(testCommonStorage(time.Now().UTC()))
	if reply := sendPayload(t, socket, payload); reply["error"] != "rejected" {
		t.Fatal("unregistered common scanner not rejected")
	}
	if err := state.SetCommonStorageUID(uid); err != nil {
		t.Fatal(err)
	}
	if reply := sendPayload(t, socket, payload); reply["ok"] != true {
		t.Fatalf("registered scanner rejected: %#v", reply)
	}
	quotaPayload, _ := json.Marshal(testCommonQuota(time.Now().UTC()))
	if reply := sendPayload(t, socket, quotaPayload); reply["error"] != "invalid_payload" {
		t.Fatal("metadata scanner could send common quota")
	}
	if state.StorageStatus().Common.FilesystemQuota != nil {
		t.Fatal("metadata socket modified authoritative common quota")
	}
}

func TestCommonDemoDoesNotAuthorizeAccountScanner(t *testing.T) {
	state, err := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	state.SeedDemo()
	common := state.StorageStatus().Common
	if common == nil || common.Storage == nil || common.FilesystemQuota == nil || common.Storage.Validate() != nil || common.FilesystemQuota.Validate() != nil {
		t.Fatal("common demo fixtures invalid or absent")
	}
	if state.ApplyCommonStorage(123, testCommonStorage(time.Now().UTC())) == nil {
		t.Fatal("demo grants account peer common scanner authority")
	}
}

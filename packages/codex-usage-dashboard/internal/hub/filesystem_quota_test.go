package hub

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func testFilesystemQuota(username string, observedAt time.Time) model.FilesystemQuotaSnapshot {
	used, quota, available := int64(40), int64(50), int64(7)
	return model.FilesystemQuotaSnapshot{SchemaVersion: 1, Username: username, ObservedAt: observedAt,
		Roots: []model.FilesystemQuotaRoot{{Label: "home", Path: "/home/" + username, State: "ok", Dataset: "tank/home/" + username,
			Scope: "dataset", UsedBytes: &used, QuotaBytes: &quota, AvailableBytes: &available, FilesystemAvailableBytes: &available, QuotaKind: "refquota"}}}
}

func TestFilesystemQuotaRootOnlyIndependentAndDeepClone(t *testing.T) {
	now := time.Now().UTC()
	state, err := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	state.now = func() time.Time { return now }
	snapshot := testFilesystemQuota("codex", now)
	for _, uid := range []uint32{123, 999} {
		if state.ApplyFilesystemQuota(uid, snapshot) == nil {
			t.Fatal("non-root peer accepted as authoritative")
		}
	}
	if state.ApplyFilesystemQuota(0, testFilesystemQuota("unknown", now)) == nil {
		t.Fatal("unknown inventory user accepted")
	}
	spoof := testFilesystemQuota("codex", now)
	spoof.Roots[0].Path = "/home/someone"
	if state.ApplyFilesystemQuota(0, spoof) == nil {
		t.Fatal("cross-user path accepted")
	}
	before := state.Status()
	if err := state.ApplyFilesystemQuota(0, snapshot); err != nil {
		t.Fatal(err)
	}
	if state.Status().Revision != before.Revision {
		t.Fatal("filesystem quota changed OpenAI quota feed")
	}
	user := state.StorageStatus().Users[0]
	if user.Storage != nil || user.FilesystemQuota == nil || user.QuotaStale || !user.Stale || *user.FilesystemQuota.Roots[0].UsedBytes != 40 {
		t.Fatal("authoritative quota depends on a directory scan")
	}
	*snapshot.Roots[0].UsedBytes = 999
	if *state.StorageStatus().Users[0].FilesystemQuota.Roots[0].UsedBytes != 40 {
		t.Fatal("quota aliases input")
	}
	*user.FilesystemQuota.Roots[0].QuotaBytes = 999
	if *state.StorageStatus().Users[0].FilesystemQuota.Roots[0].QuotaBytes != 50 {
		t.Fatal("quota aliases output")
	}
	if err := state.ApplyStorage(123, testStorageSnapshot("codex", now)); err != nil {
		t.Fatal(err)
	}
	if *state.StorageStatus().Users[0].FilesystemQuota.Roots[0].UsedBytes != 40 {
		t.Fatal("user directory snapshot overwrote authoritative accounting")
	}
}

func TestFilesystemQuotaTimestampAndIndependentFreshness(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	state.now = func() time.Time { return now }
	for _, observed := range []time.Time{now.Add(2 * time.Minute), now.Add(-25 * time.Hour)} {
		if state.ApplyFilesystemQuota(0, testFilesystemQuota("codex", observed)) == nil {
			t.Fatal("invalid observation timestamp accepted")
		}
	}
	if err := state.ApplyFilesystemQuota(0, testFilesystemQuota("codex", now)); err != nil {
		t.Fatal(err)
	}
	if state.ApplyFilesystemQuota(0, testFilesystemQuota("codex", now.Add(-time.Second))) == nil {
		t.Fatal("out-of-order quota snapshot accepted")
	}
	if err := state.ApplyStorage(123, testStorageSnapshot("codex", now)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Minute)
	user := state.StorageStatus().Users[0]
	if !user.QuotaStale || user.Stale {
		t.Fatal("filesystem quota freshness not independent of directory scan")
	}
}

func TestFilesystemQuotaSocketRejectsNonRootBeforePayload(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("non-root peer rejection exercised by ordinary test user")
	}
	state, _ := New([]Identity{{Username: "codex", UID: uint32(os.Getuid())}}, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	socket := filepath.Join(t.TempDir(), "filesystem-quota.sock")
	server := &IngestServer{Hub: state, FilesystemQuota: true, SocketPath: socket, ReadTimeout: time.Second}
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
		if info, err := os.Lstat(socket); err == nil && info.Mode().Perm() == 0o660 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("filesystem quota socket did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Do not send a payload or EOF: authentication must reject immediately,
	// before waiting for buffering, JSON decoding, or the read timeout.
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	var reply map[string]any
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		t.Fatalf("root-only socket waited for a non-root payload: %v", err)
	}
	if reply["error"] != "root_peer_required" {
		t.Fatalf("non-root rejected too late: %#v", reply)
	}
	if state.StorageStatus().Users[0].FilesystemQuota != nil {
		t.Fatal("non-root peer changed authoritative accounting")
	}
}

func TestStorageSocketCannotWriteFilesystemQuota(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: uint32(os.Getuid())}}, time.Minute)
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
		if _, err := os.Lstat(socket); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("storage socket did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	payload, _ := json.Marshal(testFilesystemQuota("codex", time.Now().UTC()))
	if reply := sendPayload(t, socket, payload); reply["error"] != "invalid_payload" {
		t.Fatal("directory collector ingested authoritative quota fields")
	}
	if state.StorageStatus().Users[0].FilesystemQuota != nil {
		t.Fatal("directory socket changed trusted quota")
	}
}

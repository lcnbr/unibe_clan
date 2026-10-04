package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func testStorageSnapshot(username string, now time.Time) model.StorageSnapshot {
	return model.StorageSnapshot{
		SchemaVersion: model.StorageSchemaVersion, Username: username, ObservedAt: now,
		Roots: []model.StorageRoot{{
			Label: "home", Path: "/home/" + username, State: "ok", Complete: true,
			AllocatedBytes: 1024, ApparentBytes: 4096, Entries: 3,
			Directories: []model.StorageDirectory{{Name: ".codex", Path: ".codex", AllocatedBytes: 512, ApparentBytes: 2048, Directories: []model.StorageDirectory{}}},
		}},
	}
}

func TestStorageIndependentOfQuotaAndIncludesSignedOutUsers(t *testing.T) {
	now := time.Now().UTC()
	state, err := New([]Identity{{Username: "codex", UID: 123}, {Username: "codex-dummy-0", UID: 124, ExpectedEmail: "anchor@example.com"}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	state.now = func() time.Time { return now }
	before := state.Status()
	if err := state.ApplyStorage(123, testStorageSnapshot("codex", now)); err != nil {
		t.Fatal(err)
	}
	after := state.Status()
	if before.Revision != after.Revision || after.UnassignedUsers[0].State != before.UnassignedUsers[0].State {
		t.Fatal("storage modified quota/account feed")
	}
	storage := state.StorageStatus()
	if len(storage.Users) != 2 || storage.Users[0].Username != "codex" || storage.Users[0].Storage == nil || storage.Users[0].Stale || storage.Users[0].Account != nil {
		t.Fatalf("signed-out storage unavailable: %#v", storage)
	}
	if storage.Users[1].Role != model.UserRoleAnchor || storage.Users[1].Storage != nil || !storage.Users[1].Stale || storage.Users[1].Account != nil {
		t.Fatal("awaiting anchor must remain visible and unknown")
	}
}

func TestStorageDoesNotClaimExpectedAnchorEmailIsCurrentLogin(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "anchor", UID: 123, ExpectedEmail: "expected@example.com"}}, time.Minute)
	state.now = func() time.Time { return now }
	wrong := testSnapshot("anchor", now, 1)
	email := "wrong@example.com"
	wrong.Account.Email = &email
	if err := state.Apply(123, wrong); err != nil {
		t.Fatal(err)
	}
	if state.StorageStatus().Users[0].Account != nil {
		t.Fatal("configured anchor mapping was misreported as current login")
	}
	now = now.Add(time.Second)
	correct := testSnapshot("anchor", now, 1)
	expected := "expected@example.com"
	correct.Account.Email = &expected
	if err := state.Apply(123, correct); err != nil {
		t.Fatal(err)
	}
	if got := state.StorageStatus().Users[0].Account; got == nil || got.Email == nil || *got.Email != expected {
		t.Fatal("fresh correct anchor mapping missing")
	}
	now = now.Add(2 * time.Minute)
	if state.StorageStatus().Users[0].Account != nil {
		t.Fatal("stale login misreported as current")
	}
}

func TestStoragePeerValidationTimestampAndDeepClone(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	state.now = func() time.Time { return now }
	snapshot := testStorageSnapshot("codex", now)
	if err := state.ApplyStorage(999, snapshot); err == nil {
		t.Fatal("untrusted UID accepted")
	}
	spoof := testStorageSnapshot("someone", now)
	if err := state.ApplyStorage(123, spoof); err == nil {
		t.Fatal("spoofed user accepted")
	}
	future := testStorageSnapshot("codex", now.Add(6*time.Minute))
	if err := state.ApplyStorage(123, future); err == nil {
		t.Fatal("future timestamp accepted")
	}
	old := testStorageSnapshot("codex", now.Add(-25*time.Hour))
	if err := state.ApplyStorage(123, old); err == nil {
		t.Fatal("too-old timestamp accepted")
	}
	invalid := testStorageSnapshot("codex", now)
	invalid.Roots[0].Path = "/home/someone"
	if err := state.ApplyStorage(123, invalid); err == nil {
		t.Fatal("cross-user storage path accepted")
	}
	if err := state.ApplyStorage(123, snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot.Roots[0].Directories[0].Name = "mutated-input"
	got := state.StorageStatus()
	if got.Users[0].Storage.Roots[0].Directories[0].Name != ".codex" {
		t.Fatal("snapshot aliased input")
	}
	got.Users[0].Storage.Roots[0].Directories[0].Name = "mutated-output"
	if state.StorageStatus().Users[0].Storage.Roots[0].Directories[0].Name != ".codex" {
		t.Fatal("snapshot aliased response")
	}
	prior := testStorageSnapshot("codex", now.Add(-time.Second))
	if err := state.ApplyStorage(123, prior); err == nil {
		t.Fatal("out-of-order observation accepted")
	}
	now = now.Add(36 * time.Minute)
	if !state.StorageStatus().Users[0].Stale {
		t.Fatal("old scan not marked stale independently of quota")
	}
}

func TestStorageMappingTracksAccountChangesWithoutMovingFilesystem(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	state.now = func() time.Time { return now }
	if err := state.ApplyStorage(123, testStorageSnapshot("codex", now)); err != nil {
		t.Fatal(err)
	}
	quota := testSnapshot("codex", now, 30)
	if err := state.Apply(123, quota); err != nil {
		t.Fatal(err)
	}
	first := state.StorageStatus().Users[0]
	if first.Account == nil || first.Account.Email == nil {
		t.Fatal("current OpenAI mapping missing")
	}
	email := "different@example.com"
	quota.Account.Email = &email
	quota.ObservedAt = now.Add(time.Second)
	if err := state.Apply(123, quota); err != nil {
		t.Fatal(err)
	}
	second := state.StorageStatus().Users[0]
	if second.Account == nil || *second.Account.Email != email || second.Storage.Roots[0].AllocatedBytes != first.Storage.Roots[0].AllocatedBytes {
		t.Fatal("storage moved or lost across login change")
	}
}

func TestStorageHTTPReadOnlyCachedEndpoint(t *testing.T) {
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	if err := state.ApplyStorage(123, testStorageSnapshot("codex", now)); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state}))
	defer server.Close()
	response, err := http.Get(server.URL + "/api/v1/storage?path=/etc/shadow")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || response.Header.Get("Cache-Control") != "no-store" || strings.Contains(string(payload), "/etc/shadow") {
		t.Fatal("storage endpoint browsed request path or lost security headers")
	}
	var storage StorageResponse
	if err := json.Unmarshal(payload, &storage); err != nil || len(storage.Users) != 1 || storage.Users[0].Storage == nil {
		t.Fatal("invalid cached storage response")
	}
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/storage", strings.NewReader(`{"path":"/"}`))
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 405 || response.Header.Get("Allow") != "GET" {
		t.Fatal("storage endpoint allows mutations")
	}
}

func TestStorageIngestRejectsSpoofAndUnknownFieldsWithoutQuotaWrites(t *testing.T) {
	uid := uint32(os.Getuid())
	now := time.Now().UTC()
	state, _ := New([]Identity{{Username: "codex", UID: uid}}, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	socket := filepath.Join(t.TempDir(), "storage.sock")
	ingest := &IngestServer{Hub: state, SocketPath: socket, Storage: true, ReadTimeout: time.Second, MaxPayload: 256 << 10}
	errC := make(chan error, 1)
	go func() { errC <- ingest.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-errC; err != nil {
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
	snapshot := testStorageSnapshot("codex", now)
	valid, _ := json.Marshal(snapshot)
	if reply := sendPayload(t, socket, valid); reply["ok"] != true {
		t.Fatalf("valid storage rejected: %#v", reply)
	}
	spoof, _ := json.Marshal(testStorageSnapshot("someone", now))
	if reply := sendPayload(t, socket, spoof); reply["error"] != "rejected" {
		t.Fatal("storage spoof accepted")
	}
	unknown := append(append([]byte{}, valid[:len(valid)-1]...), []byte(`,"accessToken":"secret-sentinel"}`)...)
	if reply := sendPayload(t, socket, unknown); reply["error"] != "invalid_payload" {
		t.Fatal("unknown storage fields accepted")
	}
	if reply := sendPayload(t, socket, append(valid, valid...)); reply["error"] != "invalid_payload" {
		t.Fatal("multiple storage values accepted")
	}
	if state.Status().UnassignedUsers[0].State != model.StateUnavailable {
		t.Fatal("storage ingest modified quota state")
	}
}

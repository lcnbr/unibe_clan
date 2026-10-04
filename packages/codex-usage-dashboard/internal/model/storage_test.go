package model

import (
	"strings"
	"testing"
	"time"
)

func storageFixture() StorageSnapshot {
	return StorageSnapshot{SchemaVersion: StorageSchemaVersion, Username: "codex-1", ObservedAt: time.Now().UTC(), Roots: []StorageRoot{{Label: "home", Path: "/home/codex-1", State: "ok", Complete: true, AllocatedBytes: 8192, ApparentBytes: 16384, Entries: 3, Directories: []StorageDirectory{{Name: ".codex", Path: ".codex", AllocatedBytes: 4096, ApparentBytes: 8192, Directories: []StorageDirectory{}}}}}}
}

func TestStorageSnapshotValidation(t *testing.T) {
	if err := storageFixture().Validate(); err != nil {
		t.Fatal(err)
	}
	tests := map[string]func(*StorageSnapshot){
		"version":             func(s *StorageSnapshot) { s.SchemaVersion++ },
		"username":            func(s *StorageSnapshot) { s.Username = "../codex" },
		"cross-user":          func(s *StorageSnapshot) { s.Roots[0].Path = "/home/codex-2" },
		"nonconventional":     func(s *StorageSnapshot) { s.Roots[0].Path = "/tmp/codex-1" },
		"duplicate-root":      func(s *StorageSnapshot) { s.Roots = append(s.Roots, s.Roots[0]) },
		"unknown-label":       func(s *StorageSnapshot) { s.Roots[0].Label = "system" },
		"zero-time":           func(s *StorageSnapshot) { s.ObservedAt = time.Time{} },
		"negative":            func(s *StorageSnapshot) { s.Roots[0].AllocatedBytes = -1 },
		"unsafe-integer":      func(s *StorageSnapshot) { s.Roots[0].ApparentBytes = MaxStorageBytes + 1 },
		"partial-complete":    func(s *StorageSnapshot) { s.Roots[0].State = "partial" },
		"ok-skipped":          func(s *StorageSnapshot) { s.Roots[0].SkippedEntries = 1 },
		"unknown-scan-limit":  func(s *StorageSnapshot) { s.Roots[0].ScanLimit = "invented" },
		"complete-limit":      func(s *StorageSnapshot) { s.Roots[0].ScanLimit = "entry_limit" },
		"unavailable-data":    func(s *StorageSnapshot) { s.Roots[0].State = "unavailable"; s.Roots[0].Complete = false },
		"traversal":           func(s *StorageSnapshot) { s.Roots[0].Directories[0].Name = ".." },
		"absolute-path":       func(s *StorageSnapshot) { s.Roots[0].Directories[0].Path = "/.codex" },
		"path-mismatch":       func(s *StorageSnapshot) { s.Roots[0].Directories[0].Path = "other" },
		"control-character":   func(s *StorageSnapshot) { s.Roots[0].Directories[0].Name = "secret\n" },
		"invisible-character": func(s *StorageSnapshot) { s.Roots[0].Directories[0].Name = "secret\u202e" },
		"invalid-utf8":        func(s *StorageSnapshot) { s.Roots[0].Directories[0].Name = string([]byte{0xff}) },
		"overlong-name":       func(s *StorageSnapshot) { s.Roots[0].Directories[0].Name = strings.Repeat("a", 256) },
		"duplicate-child": func(s *StorageSnapshot) {
			s.Roots[0].Directories = append(s.Roots[0].Directories, s.Roots[0].Directories[0])
		},
		"child-exceeds-parent": func(s *StorageSnapshot) { s.Roots[0].Directories[0].AllocatedBytes = 8193 },
		"too-many-siblings":    func(s *StorageSnapshot) { s.Roots[0].Directories = make([]StorageDirectory, 9) },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			fixture := storageFixture()
			mutate(&fixture)
			if fixture.Validate() == nil {
				t.Fatal("invalid storage accepted")
			}
		})
	}
	for _, state := range []string{"partial", "unavailable"} {
		fixture := storageFixture()
		fixture.Roots[0] = StorageRoot{Label: "shared", Path: "/shared/codex-1", State: state, SkippedEntries: 1, Directories: []StorageDirectory{}}
		if err := fixture.Validate(); err != nil {
			t.Fatalf("valid %s: %v", state, err)
		}
	}
}

func TestStorageScanLimitReasons(t *testing.T) {
	for _, reason := range []string{"entry_limit", "time_limit", "cancelled"} {
		fixture := storageFixture()
		fixture.Roots[0].State = "partial"
		fixture.Roots[0].Complete = false
		fixture.Roots[0].ScanLimit = reason
		if err := fixture.Validate(); err != nil {
			t.Fatalf("valid scan limit %s: %v", reason, err)
		}
	}
}

func TestStorageTreeDepthAndGlobalBound(t *testing.T) {
	fixture := storageFixture()
	parent := &fixture.Roots[0].Directories[0]
	for i := 2; i <= 5; i++ {
		parent.Directories = []StorageDirectory{{Name: "nested", Path: parent.Path + "/nested", AllocatedBytes: 1, ApparentBytes: 1}}
		parent = &parent.Directories[0]
	}
	if fixture.Validate() == nil {
		t.Fatal("fifth-level directory accepted")
	}
	fixture = storageFixture()
	fixture.Roots[0].AllocatedBytes = 100000
	fixture.Roots[0].ApparentBytes = 100000
	fixture.Roots[0].Directories = nil
	for i := 0; i < 8; i++ {
		name := string(rune('a' + i))
		child := StorageDirectory{Name: name, Path: name, AllocatedBytes: 1000, ApparentBytes: 1000}
		for j := 0; j < 8; j++ {
			sub := string(rune('a' + j))
			grand := StorageDirectory{Name: sub, Path: name + "/" + sub, AllocatedBytes: 100, ApparentBytes: 100}
			for k := 0; k < 2; k++ {
				leaf := string(rune('a' + k))
				grand.Directories = append(grand.Directories, StorageDirectory{Name: leaf, Path: grand.Path + "/" + leaf, AllocatedBytes: 1, ApparentBytes: 1})
			}
			child.Directories = append(child.Directories, grand)
		}
		fixture.Roots[0].Directories = append(fixture.Roots[0].Directories, child)
	}
	if fixture.Validate() == nil {
		t.Fatal("more than 128 global nodes accepted")
	}
}

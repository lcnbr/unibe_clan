package model

import (
	"testing"
	"time"
)

func commonStorageFixture() CommonStorageSnapshot {
	root := storageFixture().Roots[0]
	root.Label, root.Path = "common", "/common"
	return CommonStorageSnapshot{SchemaVersion: 1, Scope: "common", ObservedAt: time.Now().UTC(), Roots: []StorageRoot{root}}
}

func commonQuotaFixture() CommonFilesystemQuotaSnapshot {
	used, free := int64(100), int64(200)
	root := FilesystemQuotaRoot{Label: "common", Path: "/common", State: "ok", Dataset: "tank/common", Scope: "dataset", UsedBytes: &used, AvailableBytes: &free, FilesystemAvailableBytes: &free, QuotaKind: "none"}
	return CommonFilesystemQuotaSnapshot{SchemaVersion: 1, Scope: "common", ObservedAt: time.Now().UTC(), Roots: []FilesystemQuotaRoot{root}}
}

func TestCommonObservationsBoundedAndDistinctFromAccounts(t *testing.T) {
	if err := commonStorageFixture().Validate(); err != nil {
		t.Fatal(err)
	}
	if err := commonQuotaFixture().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*CommonStorageSnapshot){
		"scope":        func(s *CommonStorageSnapshot) { s.Scope = "user" },
		"home":         func(s *CommonStorageSnapshot) { s.Roots[0].Path = "/home/codex" },
		"subpath":      func(s *CommonStorageSnapshot) { s.Roots[0].Path = "/common/project" },
		"label":        func(s *CommonStorageSnapshot) { s.Roots[0].Label = "home" },
		"duplicate":    func(s *CommonStorageSnapshot) { s.Roots = append(s.Roots, s.Roots[0]) },
		"traversal":    func(s *CommonStorageSnapshot) { s.Roots[0].Directories[0].Path = "../elsewhere" },
		"inconsistent": func(s *CommonStorageSnapshot) { s.Roots[0].Complete = false },
	} {
		t.Run(name, func(t *testing.T) {
			s := commonStorageFixture()
			mutate(&s)
			if s.Validate() == nil {
				t.Fatal("invalid common storage accepted")
			}
		})
	}
	for name, mutate := range map[string]func(*CommonFilesystemQuotaSnapshot){
		"scope":             func(s *CommonFilesystemQuotaSnapshot) { s.Scope = "user" },
		"home":              func(s *CommonFilesystemQuotaSnapshot) { s.Roots[0].Path = "/home/codex" },
		"user-accounting":   func(s *CommonFilesystemQuotaSnapshot) { s.Roots[0].Scope = "user" },
		"dataset-injection": func(s *CommonFilesystemQuotaSnapshot) { s.Roots[0].Dataset = "tank/common@snap" },
		"negative":          func(s *CommonFilesystemQuotaSnapshot) { v := int64(-1); s.Roots[0].UsedBytes = &v },
		"unavailable-data":  func(s *CommonFilesystemQuotaSnapshot) { s.Roots[0].State = "unavailable" },
	} {
		t.Run(name, func(t *testing.T) {
			s := commonQuotaFixture()
			mutate(&s)
			if s.Validate() == nil {
				t.Fatal("invalid common quota accepted")
			}
		})
	}
	user := storageFixture()
	user.Roots = commonStorageFixture().Roots
	if user.Validate() == nil {
		t.Fatal("normal account snapshot accepted common root")
	}
}

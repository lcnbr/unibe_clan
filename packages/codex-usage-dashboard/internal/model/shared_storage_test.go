package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func sharedQuotaFixture() SharedFilesystemQuotaSnapshot {
	s := SharedFilesystemQuotaSnapshot(commonQuotaFixture())
	s.Scope = "shared"
	s.Roots[0].Label, s.Roots[0].Path, s.Roots[0].Dataset = "shared", "/shared", "tank/shared"
	return s
}

func TestSharedDatasetSnapshotsStaySeparateFromAccountsAndCommon(t *testing.T) {
	s := sharedQuotaFixture()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if CommonFilesystemQuotaSnapshot(s).Validate() == nil {
		t.Fatal("shared report accepted as common")
	}
	if SharedFilesystemQuotaSnapshot(commonQuotaFixture()).Validate() == nil {
		t.Fatal("common report accepted as shared")
	}
	for name, mutate := range map[string]func(*SharedFilesystemQuotaSnapshot){
		"scope":           func(s *SharedFilesystemQuotaSnapshot) { s.Scope = "user" },
		"user-path":       func(s *SharedFilesystemQuotaSnapshot) { s.Roots[0].Path = "/shared/codex" },
		"user-accounting": func(s *SharedFilesystemQuotaSnapshot) { s.Roots[0].Scope = "user" },
		"duplicate":       func(s *SharedFilesystemQuotaSnapshot) { s.Roots = append(s.Roots, s.Roots[0]) },
		"snapshot-name":   func(s *SharedFilesystemQuotaSnapshot) { s.Roots[0].Dataset = "tank/shared@snap" },
	} {
		t.Run(name, func(t *testing.T) {
			s := sharedQuotaFixture()
			mutate(&s)
			if s.Validate() == nil {
				t.Fatal("invalid shared dataset report accepted")
			}
		})
	}
	zero := int64(0)
	s.Roots[0].SnapshotBytes = &zero
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(s)
	if !strings.Contains(string(encoded), `"snapshotBytes":0`) {
		t.Fatal("observed zero omitted")
	}
	account := FilesystemQuotaSnapshot{SchemaVersion: 1, Username: "codex", ObservedAt: s.ObservedAt, Roots: s.Roots}
	account.Roots[0].Path, account.Roots[0].Scope = "/shared/codex", "user"
	if account.Validate() == nil {
		t.Fatal("dataset snapshot bytes attributed to a user")
	}
}

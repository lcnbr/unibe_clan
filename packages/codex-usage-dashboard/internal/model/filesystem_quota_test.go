package model

import (
	"testing"
	"time"
)

func validFilesystemQuota() FilesystemQuotaSnapshot {
	used, quota, available := int64(40), int64(50), int64(10)
	return FilesystemQuotaSnapshot{SchemaVersion: 1, Username: "codex", ObservedAt: time.Now(), Roots: []FilesystemQuotaRoot{{
		Label: "home", Path: "/home/codex", State: "ok", Dataset: "tank/home/codex", Scope: "dataset",
		UsedBytes: &used, QuotaBytes: &quota, AvailableBytes: &available, FilesystemAvailableBytes: &available, QuotaKind: "refquota",
	}}}
}

func TestFilesystemQuotaValidation(t *testing.T) {
	if err := validFilesystemQuota().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*FilesystemQuotaSnapshot){
		"cross-user":              func(s *FilesystemQuotaSnapshot) { s.Roots[0].Path = "/home/someone" },
		"cross-user-dataset":      func(s *FilesystemQuotaSnapshot) { s.Roots[0].Dataset = "tank/home/someone" },
		"unsafe-dataset":          func(s *FilesystemQuotaSnapshot) { s.Roots[0].Dataset = "-o" },
		"snapshot-not-dataset":    func(s *FilesystemQuotaSnapshot) { s.Roots[0].Dataset = "tank/home/codex@snap" },
		"scope":                   func(s *FilesystemQuotaSnapshot) { s.Roots[0].Scope = "user" },
		"missing-used":            func(s *FilesystemQuotaSnapshot) { s.Roots[0].UsedBytes = nil },
		"unsafe-number":           func(s *FilesystemQuotaSnapshot) { n := MaxStorageBytes + 1; s.Roots[0].UsedBytes = &n },
		"negative":                func(s *FilesystemQuotaSnapshot) { n := int64(-1); s.Roots[0].AvailableBytes = &n },
		"invalid-kind":            func(s *FilesystemQuotaSnapshot) { s.Roots[0].QuotaKind = "guess" },
		"zero-quota":              func(s *FilesystemQuotaSnapshot) { n := int64(0); s.Roots[0].QuotaBytes = &n },
		"unlimited-with-limit":    func(s *FilesystemQuotaSnapshot) { s.Roots[0].QuotaKind = "none" },
		"unavailable-not-zero":    func(s *FilesystemQuotaSnapshot) { s.Roots[0].State = "unavailable" },
		"free-exceeds-filesystem": func(s *FilesystemQuotaSnapshot) { n := int64(11); s.Roots[0].AvailableBytes = &n },
	} {
		t.Run(name, func(t *testing.T) {
			s := validFilesystemQuota()
			mutate(&s)
			if s.Validate() == nil {
				t.Fatal("invalid filesystem quota accepted")
			}
		})
	}
	unknown := validFilesystemQuota()
	unknown.Roots[0] = FilesystemQuotaRoot{Label: "home", Path: "/home/codex", State: "unavailable", Dataset: "tank/home/codex", Scope: "dataset", QuotaKind: "none"}
	if err := unknown.Validate(); err != nil {
		t.Fatal(err)
	}
	unlimited := validFilesystemQuota()
	unlimited.Roots[0].QuotaKind, unlimited.Roots[0].QuotaBytes = "none", nil
	if err := unlimited.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidZFSDataset(t *testing.T) {
	for _, dataset := range []string{"tank/home", "zroot/home/codex-1", "tank/shared"} {
		if !ValidZFSDataset(dataset) {
			t.Fatalf("valid dataset %q rejected", dataset)
		}
	}
	for _, dataset := range []string{"", "/tank", "-r", "tank/../home", "tank//home", "tank/home@snapshot", "tank/home#bookmark", "tank/home with space", "tank/"} {
		if ValidZFSDataset(dataset) {
			t.Fatalf("unsafe dataset %q accepted", dataset)
		}
	}
}

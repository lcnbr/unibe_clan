package model

import (
	"errors"
	"time"
)

// Common observations are host-level data, not a synthetic Linux account.
// Directory metadata is supplied only by a dedicated unprivileged scanner;
// authoritative ZFS figures arrive independently from the root-only broker.
type CommonStorageSnapshot struct {
	SchemaVersion int           `json:"schemaVersion"`
	Scope         string        `json:"scope"`
	ObservedAt    time.Time     `json:"observedAt"`
	Roots         []StorageRoot `json:"roots"`
}

type CommonFilesystemQuotaSnapshot struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Scope         string                `json:"scope"`
	ObservedAt    time.Time             `json:"observedAt"`
	Roots         []FilesystemQuotaRoot `json:"roots"`
}

// SharedFilesystemQuotaSnapshot measures the entire /shared dataset. Snapshot
// blocks belong to the dataset and must never be assigned to individual users.
type SharedFilesystemQuotaSnapshot CommonFilesystemQuotaSnapshot

func validCommonObservation(scope string, observedAt time.Time) bool {
	return scope == "common" && !observedAt.IsZero() && observedAt.Year() >= 2000 && observedAt.Year() <= 3000
}

func (s CommonStorageSnapshot) Validate() error {
	if s.SchemaVersion != StorageSchemaVersion || !validCommonObservation(s.Scope, s.ObservedAt) || len(s.Roots) != 1 || s.Roots[0].Label != "common" || s.Roots[0].Path != "/common" {
		return errors.New("invalid common storage scope")
	}
	nodes := 0
	return validateStorageRoot(s.Roots[0], &nodes)
}

func (s CommonFilesystemQuotaSnapshot) Validate() error {
	return validateHostFilesystemQuota(s.SchemaVersion, s.Scope, s.ObservedAt, s.Roots, "common")
}

func (s SharedFilesystemQuotaSnapshot) Validate() error {
	return validateHostFilesystemQuota(s.SchemaVersion, s.Scope, s.ObservedAt, s.Roots, "shared")
}

func validateHostFilesystemQuota(version int, scope string, observedAt time.Time, roots []FilesystemQuotaRoot, label string) error {
	if version != FilesystemQuotaSchemaVersion || scope != label || observedAt.IsZero() || observedAt.Year() < 2000 || observedAt.Year() > 3000 || len(roots) != 1 {
		return errors.New("invalid host filesystem quota scope")
	}
	root := roots[0]
	if root.Label != label || root.Path != "/"+label || root.Scope != "dataset" || !ValidZFSDataset(root.Dataset) {
		return errors.New("invalid host filesystem quota root")
	}
	return validateFilesystemQuotaRoot(root)
}

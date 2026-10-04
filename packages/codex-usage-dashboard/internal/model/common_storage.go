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
	if s.SchemaVersion != FilesystemQuotaSchemaVersion || !validCommonObservation(s.Scope, s.ObservedAt) || len(s.Roots) != 1 {
		return errors.New("invalid common filesystem quota scope")
	}
	root := s.Roots[0]
	if root.Label != "common" || root.Path != "/common" || root.Scope != "dataset" || !ValidZFSDataset(root.Dataset) {
		return errors.New("invalid common filesystem quota root")
	}
	return validateFilesystemQuotaRoot(root)
}

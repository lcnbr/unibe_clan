package model

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

const FilesystemQuotaSchemaVersion = 1

// FilesystemQuotaSnapshot is trusted filesystem accounting, collected from
// ZFS properties by a separate privileged service. It is not a directory sum.
type FilesystemQuotaSnapshot struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Username      string                `json:"username"`
	ObservedAt    time.Time             `json:"observedAt"`
	Roots         []FilesystemQuotaRoot `json:"roots"`
}

type FilesystemQuotaRoot struct {
	Label                    string `json:"label"`
	Path                     string `json:"path"`
	State                    string `json:"state"`
	Dataset                  string `json:"dataset"`
	Scope                    string `json:"scope"`
	UsedBytes                *int64 `json:"usedBytes"`
	QuotaBytes               *int64 `json:"quotaBytes"`
	AvailableBytes           *int64 `json:"availableBytes"`
	FilesystemAvailableBytes *int64 `json:"filesystemAvailableBytes"`
	QuotaKind                string `json:"quotaKind"`
	// Host dataset ZFS usage components. Absent on account quota reports and
	// older observations; nil means unknown, while zero is observed.
	DatasetBytes      *int64 `json:"datasetBytes,omitempty"`
	SnapshotBytes     *int64 `json:"snapshotBytes,omitempty"`
	ChildDatasetBytes *int64 `json:"childDatasetBytes,omitempty"`
	ReservationBytes  *int64 `json:"reservationBytes,omitempty"`
}

var zfsDatasetPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]*(/[A-Za-z0-9_][A-Za-z0-9_.:-]*)*$`)

// ValidZFSDataset accepts only filesystem dataset names, never snapshots,
// command switches, property expressions, or values needing shell quoting.
func ValidZFSDataset(dataset string) bool {
	return len(dataset) <= 256 && zfsDatasetPattern.MatchString(dataset) && !strings.Contains(dataset, "//")
}

func (s FilesystemQuotaSnapshot) Validate() error {
	if s.SchemaVersion != FilesystemQuotaSchemaVersion || !storageUsernamePattern.MatchString(s.Username) {
		return errors.New("invalid filesystem quota schema or username")
	}
	if s.ObservedAt.IsZero() || s.ObservedAt.Year() < 2000 || s.ObservedAt.Year() > 3000 {
		return errors.New("invalid filesystem quota observation time")
	}
	if len(s.Roots) == 0 || len(s.Roots) > MaxStorageRoots {
		return errors.New("invalid filesystem quota roots")
	}
	labels := make(map[string]bool, len(s.Roots))
	for _, root := range s.Roots {
		expectedScope := "dataset"
		expectedPath := "/home/" + s.Username
		if root.Label == "shared" {
			expectedScope = "user"
			expectedPath = "/shared/" + s.Username
		} else if root.Label != "home" {
			return errors.New("unknown filesystem quota root")
		}
		if labels[root.Label] || root.Path != expectedPath || root.Scope != expectedScope || !ValidZFSDataset(root.Dataset) {
			return errors.New("invalid or cross-user filesystem quota root")
		}
		if root.Label == "home" && !strings.HasSuffix(root.Dataset, "/"+s.Username) {
			return errors.New("cross-user filesystem quota dataset")
		}
		labels[root.Label] = true
		if err := validateFilesystemQuotaRoot(root); err != nil {
			return err
		}
	}
	return nil
}

func validateFilesystemQuotaRoot(root FilesystemQuotaRoot) error {
	components := []*int64{root.DatasetBytes, root.SnapshotBytes, root.ChildDatasetBytes, root.ReservationBytes}
	for _, number := range append([]*int64{root.UsedBytes, root.QuotaBytes, root.AvailableBytes, root.FilesystemAvailableBytes}, components...) {
		if number != nil && !storageNumbersValid(*number) {
			return errors.New("invalid filesystem quota number")
		}
	}
	for _, number := range components {
		if number != nil && ((root.Label != "common" && !(root.Label == "shared" && root.Path == "/shared")) || root.Scope != "dataset" || root.State == "unavailable") {
			return errors.New("filesystem usage components require available host dataset accounting")
		}
	}
	if root.State == "unavailable" {
		if root.UsedBytes != nil || root.QuotaBytes != nil || root.AvailableBytes != nil || root.FilesystemAvailableBytes != nil || root.QuotaKind != "none" {
			return errors.New("unavailable filesystem quota contains observations")
		}
		return nil
	}
	if root.State != "ok" || root.UsedBytes == nil || root.AvailableBytes == nil || root.FilesystemAvailableBytes == nil {
		return errors.New("invalid filesystem quota state")
	}
	switch root.QuotaKind {
	case "none":
		if root.QuotaBytes != nil {
			return errors.New("unlimited filesystem quota has a limit")
		}
	case "refquota", "quota":
		if root.Scope != "dataset" || root.QuotaBytes == nil || *root.QuotaBytes == 0 {
			return errors.New("invalid dataset quota limit")
		}
	case "userquota":
		if root.Scope != "user" || root.QuotaBytes == nil || *root.QuotaBytes == 0 {
			return errors.New("invalid user quota limit")
		}
	default:
		return errors.New("unknown filesystem quota kind")
	}
	if *root.AvailableBytes > *root.FilesystemAvailableBytes {
		return errors.New("filesystem quota availability exceeds filesystem availability")
	}
	return nil
}

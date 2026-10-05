package model

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	StorageSchemaVersion     = 1
	MaxStorageRoots          = 2
	MaxStorageDirectoryNodes = 128
	MaxStorageDirectoryDepth = 4
	MaxStorageSiblings       = 8
	MaxStorageBytes          = int64(9_007_199_254_740_991)
)

// StorageSnapshot contains only aggregated inode metadata. Directory names
// are public to the same audience as the dashboard; file names, credentials,
// file contents, and per-file sizes are deliberately absent.
type StorageSnapshot struct {
	SchemaVersion int           `json:"schemaVersion"`
	Username      string        `json:"username"`
	ObservedAt    time.Time     `json:"observedAt"`
	Roots         []StorageRoot `json:"roots"`
}

type StorageRoot struct {
	Label          string                `json:"label"`
	Path           string                `json:"path"`
	Scanner        string                `json:"scanner,omitempty"`
	IndexedAt      *time.Time            `json:"indexedAt,omitempty"`
	IndexProgress  *StorageIndexProgress `json:"indexProgress,omitempty"`
	State          string                `json:"state"`
	AllocatedBytes int64                 `json:"allocatedBytes"`
	ApparentBytes  int64                 `json:"apparentBytes"`
	Entries        int64                 `json:"entries"`
	SkippedEntries int64                 `json:"skippedEntries"`
	Complete       bool                  `json:"complete"`
	ScanLimit      string                `json:"scanLimit,omitempty"`
	Directories    []StorageDirectory    `json:"directories"`
}

// StorageIndexProgress is live activity, never a replacement for the last
// committed directory totals. Counters are accepted metadata so far; Duc does
// not know the total work ahead and no percentage or estimated finish exists.
type StorageIndexProgress struct {
	State          string     `json:"state"`
	StartedAt      *time.Time `json:"startedAt,omitempty"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	Files          *int64     `json:"files,omitempty"`
	Directories    *int64     `json:"directories,omitempty"`
	AllocatedBytes *int64     `json:"allocatedBytes,omitempty"`
}

type StorageDirectory struct {
	Name              string             `json:"name"`
	Path              string             `json:"path"`
	AllocatedBytes    int64              `json:"allocatedBytes"`
	ApparentBytes     int64              `json:"apparentBytes"`
	Directories       []StorageDirectory `json:"directories"`
	ChildrenTruncated bool               `json:"childrenTruncated"`
}

var storageUsernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,63}$`)

func (s StorageSnapshot) Validate() error {
	if s.SchemaVersion != StorageSchemaVersion || !storageUsernamePattern.MatchString(s.Username) {
		return errors.New("invalid storage schema or username")
	}
	if s.ObservedAt.IsZero() || s.ObservedAt.Year() < 2000 || s.ObservedAt.Year() > 3000 {
		return errors.New("invalid storage observation time")
	}
	if len(s.Roots) == 0 || len(s.Roots) > MaxStorageRoots {
		return errors.New("invalid storage roots")
	}
	labels := make(map[string]bool, len(s.Roots))
	nodes := 0
	for _, root := range s.Roots {
		var expected string
		switch root.Label {
		case "home":
			expected = "/home/" + s.Username
		case "shared":
			expected = "/shared/" + s.Username
		default:
			return errors.New("unknown storage root")
		}
		if labels[root.Label] || root.Path != expected {
			return errors.New("invalid or cross-user storage root")
		}
		labels[root.Label] = true
		if err := validateStorageRoot(root, &nodes); err != nil {
			return err
		}
	}
	return nil
}

func validateStorageRoot(root StorageRoot, nodes *int) error {
	if root.Scanner != "" && root.Scanner != "duc" {
		return errors.New("invalid storage scanner")
	}
	if root.Scanner == "duc" {
		if root.State != "unavailable" && root.IndexedAt == nil {
			return errors.New("Duc storage root has no index completion time")
		}
		if root.IndexedAt != nil && (root.IndexedAt.IsZero() || root.IndexedAt.Year() < 2000 || root.IndexedAt.Year() > 3000) {
			return errors.New("invalid storage index completion time")
		}
	} else if root.IndexedAt != nil {
		return errors.New("index completion time requires Duc scanner")
	}
	if root.IndexProgress != nil {
		if root.Scanner != "duc" || root.IndexProgress.Validate() != nil {
			return errors.New("invalid storage index progress")
		}
	}
	if !storageNumbersValid(root.AllocatedBytes, root.ApparentBytes, root.Entries, root.SkippedEntries) {
		return errors.New("invalid storage totals")
	}
	if root.ScanLimit != "" && root.ScanLimit != "entry_limit" && root.ScanLimit != "time_limit" && root.ScanLimit != "cancelled" {
		return errors.New("invalid storage scan limit")
	}
	if root.ScanLimit != "" && root.State == "ok" {
		return errors.New("complete storage root has a scan limit")
	}
	switch root.State {
	case "ok":
		if !root.Complete || root.SkippedEntries != 0 {
			return errors.New("inconsistent complete storage root")
		}
	case "partial":
		if root.Complete {
			return errors.New("inconsistent partial storage root")
		}
	case "unavailable":
		if root.Complete || root.AllocatedBytes != 0 || root.ApparentBytes != 0 || root.Entries != 0 || len(root.Directories) != 0 {
			return errors.New("unavailable storage root contains observations")
		}
	default:
		return errors.New("invalid storage root state")
	}
	return validateStorageChildren(root.Directories, "", 1, root.AllocatedBytes, root.ApparentBytes, nodes)
}

func (p StorageIndexProgress) Validate() error {
	switch p.State {
	case "indexing", "exporting", "interrupted":
		if p.StartedAt == nil {
			return errors.New("active index progress requires a start time")
		}
	case "waiting", "failed":
	default:
		return errors.New("invalid index progress state")
	}
	if p.UpdatedAt.IsZero() || p.UpdatedAt.Year() < 2000 || p.UpdatedAt.Year() > 3000 {
		return errors.New("invalid index progress heartbeat time")
	}
	if p.StartedAt != nil && (p.StartedAt.IsZero() || p.StartedAt.Year() < 2000 || p.StartedAt.Year() > 3000 || p.StartedAt.After(p.UpdatedAt)) {
		return errors.New("invalid index progress start time")
	}
	for _, value := range []*int64{p.Files, p.Directories, p.AllocatedBytes} {
		if value != nil && !storageNumbersValid(*value) {
			return errors.New("invalid index progress counter")
		}
	}
	if p.State == "waiting" && (p.StartedAt != nil || p.Files != nil || p.Directories != nil || p.AllocatedBytes != nil) {
		return errors.New("waiting index has active counters")
	}
	return nil
}

func storageNumbersValid(values ...int64) bool {
	for _, value := range values {
		if value < 0 || value > MaxStorageBytes {
			return false
		}
	}
	return true
}

func validateStorageChildren(children []StorageDirectory, parent string, depth int, allocated, apparent int64, nodes *int) error {
	if len(children) > MaxStorageSiblings || (len(children) > 0 && depth > MaxStorageDirectoryDepth) {
		return errors.New("storage directory tree exceeds bounds")
	}
	names := make(map[string]bool, len(children))
	var allocatedSum, apparentSum int64
	for _, child := range children {
		*nodes++
		if *nodes > MaxStorageDirectoryNodes {
			return errors.New("too many storage directory nodes")
		}
		if !utf8.ValidString(child.Name) || len(child.Name) > 255 || child.Name == "." || child.Name == ".." || strings.Contains(child.Name, "/") {
			return errors.New("invalid storage directory name")
		}
		if err := validateText("storage directory name", child.Name, 255, false); err != nil {
			return err
		}
		if names[child.Name] {
			return errors.New("duplicate storage directory name")
		}
		names[child.Name] = true
		expected := child.Name
		if parent != "" {
			expected = parent + "/" + child.Name
		}
		if child.Path != expected || len(child.Path) > 1024 || path.Clean(child.Path) != child.Path || path.IsAbs(child.Path) {
			return errors.New("invalid storage directory path")
		}
		if !storageNumbersValid(child.AllocatedBytes, child.ApparentBytes) {
			return errors.New("invalid directory totals")
		}
		// Subtract before addition to prevent overflow and reject inconsistent
		// child sums, including fabricated overlapping paths.
		if child.AllocatedBytes > allocated-allocatedSum || child.ApparentBytes > apparent-apparentSum {
			return fmt.Errorf("storage child totals exceed parent")
		}
		allocatedSum += child.AllocatedBytes
		apparentSum += child.ApparentBytes
		if err := validateStorageChildren(child.Directories, child.Path, depth+1, child.AllocatedBytes, child.ApparentBytes, nodes); err != nil {
			return err
		}
	}
	return nil
}

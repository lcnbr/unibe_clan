package hub

import (
	"errors"
	"time"

	"codex-usage-dashboard/internal/model"
)

const filesystemQuotaStaleAfter = 5 * time.Minute

type filesystemQuotaObservation struct {
	snapshot model.FilesystemQuotaSnapshot
	seenAt   time.Time
}

type commonFilesystemQuotaObservation struct {
	snapshot model.CommonFilesystemQuotaSnapshot
	seenAt   time.Time
}

type sharedFilesystemQuotaObservation struct {
	snapshot model.SharedFilesystemQuotaSnapshot
	seenAt   time.Time
}

func (h *Hub) ApplySharedFilesystemQuota(uid uint32, snapshot model.SharedFilesystemQuotaSnapshot) error {
	if uid != 0 || snapshot.Validate() != nil {
		return errors.New("shared dataset accounting requires root and a valid host snapshot")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UTC()
	if snapshot.ObservedAt.After(now.Add(time.Minute)) || snapshot.ObservedAt.Before(now.Add(-24*time.Hour)) {
		return errors.New("shared filesystem quota timestamp outside allowed range")
	}
	if h.sharedFilesystemQuota != nil && snapshot.ObservedAt.Before(h.sharedFilesystemQuota.snapshot.ObservedAt) {
		return errors.New("out-of-order shared filesystem quota snapshot")
	}
	h.sharedFilesystemQuota = &sharedFilesystemQuotaObservation{snapshot: cloneSharedFilesystemQuotaSnapshot(snapshot), seenAt: now}
	return nil
}

func cloneSharedFilesystemQuotaSnapshot(snapshot model.SharedFilesystemQuotaSnapshot) model.SharedFilesystemQuotaSnapshot {
	return model.SharedFilesystemQuotaSnapshot(cloneCommonFilesystemQuotaSnapshot(model.CommonFilesystemQuotaSnapshot(snapshot)))
}

// ApplyCommonFilesystemQuota is a distinct host stream. It neither creates an
// inventory account nor permits a directory scanner to overwrite ZFS totals.
func (h *Hub) ApplyCommonFilesystemQuota(uid uint32, snapshot model.CommonFilesystemQuotaSnapshot) error {
	if uid != 0 {
		return errors.New("common filesystem quota requires root peer")
	}
	if snapshot.Validate() != nil {
		return errors.New("invalid common filesystem quota snapshot")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UTC()
	if snapshot.ObservedAt.After(now.Add(time.Minute)) || snapshot.ObservedAt.Before(now.Add(-24*time.Hour)) {
		return errors.New("common filesystem quota timestamp outside allowed range")
	}
	if h.commonFilesystemQuota != nil && snapshot.ObservedAt.Before(h.commonFilesystemQuota.snapshot.ObservedAt) {
		return errors.New("out-of-order common filesystem quota snapshot")
	}
	h.commonFilesystemQuota = &commonFilesystemQuotaObservation{snapshot: cloneCommonFilesystemQuotaSnapshot(snapshot), seenAt: now}
	return nil
}

func cloneCommonFilesystemQuotaSnapshot(snapshot model.CommonFilesystemQuotaSnapshot) model.CommonFilesystemQuotaSnapshot {
	copy := snapshot
	copy.Roots = cloneFilesystemQuotaSnapshot(model.FilesystemQuotaSnapshot{Roots: snapshot.Roots}).Roots
	return copy
}

// ApplyFilesystemQuota accepts only root's independent ZFS accounting stream.
// User-owned directory collectors cannot alter these authoritative figures.
func (h *Hub) ApplyFilesystemQuota(uid uint32, snapshot model.FilesystemQuotaSnapshot) error {
	if uid != 0 {
		return errors.New("filesystem quota requires root peer")
	}
	if err := snapshot.Validate(); err != nil {
		return errors.New("invalid filesystem quota snapshot")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.entries[snapshot.Username]; !exists {
		return errors.New("unknown filesystem quota user")
	}
	now := h.now().UTC()
	if snapshot.ObservedAt.After(now.Add(time.Minute)) || snapshot.ObservedAt.Before(now.Add(-24*time.Hour)) {
		return errors.New("filesystem quota timestamp outside allowed range")
	}
	if h.filesystemQuota == nil {
		h.filesystemQuota = make(map[string]filesystemQuotaObservation, len(h.order))
	}
	if prior, exists := h.filesystemQuota[snapshot.Username]; exists && snapshot.ObservedAt.Before(prior.snapshot.ObservedAt) {
		return errors.New("out-of-order filesystem quota snapshot")
	}
	h.filesystemQuota[snapshot.Username] = filesystemQuotaObservation{snapshot: cloneFilesystemQuotaSnapshot(snapshot), seenAt: now}
	return nil
}

func cloneFilesystemQuotaSnapshot(snapshot model.FilesystemQuotaSnapshot) model.FilesystemQuotaSnapshot {
	copy := snapshot
	copy.Roots = make([]model.FilesystemQuotaRoot, len(snapshot.Roots))
	for i, root := range snapshot.Roots {
		copy.Roots[i] = root
		copy.Roots[i].UsedBytes = cloneQuotaBytes(root.UsedBytes)
		copy.Roots[i].QuotaBytes = cloneQuotaBytes(root.QuotaBytes)
		copy.Roots[i].AvailableBytes = cloneQuotaBytes(root.AvailableBytes)
		copy.Roots[i].FilesystemAvailableBytes = cloneQuotaBytes(root.FilesystemAvailableBytes)
		copy.Roots[i].DatasetBytes = cloneQuotaBytes(root.DatasetBytes)
		copy.Roots[i].SnapshotBytes = cloneQuotaBytes(root.SnapshotBytes)
		copy.Roots[i].ChildDatasetBytes = cloneQuotaBytes(root.ChildDatasetBytes)
		copy.Roots[i].ReservationBytes = cloneQuotaBytes(root.ReservationBytes)
	}
	return copy
}

func cloneQuotaBytes(number *int64) *int64 {
	if number == nil {
		return nil
	}
	copy := *number
	return &copy
}

func (h *Hub) seedFilesystemQuotaDemo(username string, index int, observedAt time.Time) {
	const gib = int64(1 << 30)
	used, limit, free := int64(index+1)*8*gib, 50*gib, 42*gib-int64(index)*8*gib
	if free < 0 {
		free = 0
	}
	sharedUsed, sharedFree := int64(index+1)*16*gib, 500*gib
	snapshot := model.FilesystemQuotaSnapshot{SchemaVersion: model.FilesystemQuotaSchemaVersion, Username: username, ObservedAt: observedAt,
		Roots: []model.FilesystemQuotaRoot{
			{Label: "home", Path: "/home/" + username, State: "ok", Dataset: "demo/home/" + username, Scope: "dataset", UsedBytes: &used, QuotaBytes: &limit, AvailableBytes: &free, FilesystemAvailableBytes: &free, QuotaKind: "refquota"},
			{Label: "shared", Path: "/shared/" + username, State: "ok", Dataset: "demo/shared", Scope: "user", UsedBytes: &sharedUsed, AvailableBytes: &sharedFree, FilesystemAvailableBytes: &sharedFree, QuotaKind: "none"},
		}}
	if index%3 == 2 {
		snapshot.Roots[1] = model.FilesystemQuotaRoot{Label: "shared", Path: "/shared/" + username, State: "unavailable", Dataset: "demo/shared", Scope: "user", QuotaKind: "none"}
	}
	_ = h.ApplyFilesystemQuota(0, snapshot)
}

package hub

import (
	"errors"
	"time"

	"codex-usage-dashboard/internal/model"
)

const (
	storageStaleAfter = 35 * time.Minute
	// /common is deliberately scanned hourly with five minutes of timer jitter
	// to bound work on the multi-terabyte host dataset. Account scans remain
	// every fifteen minutes and retain their independent freshness threshold.
	commonStorageStaleAfter  = 2 * time.Hour
	ducStorageStaleAfter     = 14 * time.Hour
	storageIndexHeartbeatTTL = 30 * time.Second
)

type storageObservation struct {
	snapshot model.StorageSnapshot
	seenAt   time.Time
}

type StorageUserStatus struct {
	Username        string                         `json:"username"`
	Role            model.UserRole                 `json:"role"`
	Account         *model.Account                 `json:"account,omitempty"`
	Storage         *model.StorageSnapshot         `json:"storage,omitempty"`
	Stale           bool                           `json:"stale"`
	LastSeenAt      *time.Time                     `json:"lastSeenAt,omitempty"`
	FilesystemQuota *model.FilesystemQuotaSnapshot `json:"filesystemQuota,omitempty"`
	QuotaStale      bool                           `json:"quotaStale"`
}

type StorageResponse struct {
	SchemaVersion int                  `json:"schemaVersion"`
	GeneratedAt   time.Time            `json:"generatedAt"`
	Demo          bool                 `json:"demo,omitempty"`
	Users         []StorageUserStatus  `json:"users"`
	Common        *CommonStorageStatus `json:"common,omitempty"`
	Shared        *SharedStorageStatus `json:"shared,omitempty"`
}

type SharedStorageStatus struct {
	Path            string                               `json:"path"`
	FilesystemQuota *model.SharedFilesystemQuotaSnapshot `json:"filesystemQuota"`
	QuotaStale      bool                                 `json:"quotaStale"`
}

type commonStorageObservation struct {
	snapshot model.CommonStorageSnapshot
	seenAt   time.Time
}

type CommonStorageStatus struct {
	Path            string                               `json:"path"`
	Storage         *model.CommonStorageSnapshot         `json:"storage,omitempty"`
	FilesystemQuota *model.CommonFilesystemQuotaSnapshot `json:"filesystemQuota,omitempty"`
	Stale           bool                                 `json:"stale"`
	QuotaStale      bool                                 `json:"quotaStale"`
	LastSeenAt      *time.Time                           `json:"lastSeenAt,omitempty"`
}

// SetCommonStorageUID registers a dedicated, non-account scanner before the
// server starts. It cannot make an ordinary account authoritative for /common.
func (h *Hub) SetCommonStorageUID(uid uint32) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if uid == 0 || h.commonStorageUID != nil {
		return errors.New("invalid or duplicate common storage scanner UID")
	}
	if _, account := h.byUID[uid]; account {
		return errors.New("common storage scanner must be a dedicated service UID")
	}
	copy := uid
	h.commonStorageUID = &copy
	return nil
}

func (h *Hub) ApplyCommonStorage(uid uint32, snapshot model.CommonStorageSnapshot) error {
	if snapshot.Validate() != nil {
		return errors.New("invalid common storage snapshot")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.commonStorageUID == nil || *h.commonStorageUID != uid {
		return errors.New("common storage peer identity mismatch")
	}
	now := h.now().UTC()
	if !storageTimesValid(snapshot.Roots, snapshot.ObservedAt, now) {
		return errors.New("common storage timestamp outside allowed range")
	}
	if h.commonStorage != nil && snapshot.ObservedAt.Before(h.commonStorage.snapshot.ObservedAt) {
		return errors.New("out-of-order common storage snapshot")
	}
	h.commonStorage = &commonStorageObservation{snapshot: cloneCommonStorageSnapshot(snapshot), seenAt: now}
	return nil
}

// ApplyStorage authenticates the independent filesystem observation to the
// Unix peer UID. It cannot change quota, account membership, goals, or history.
func (h *Hub) ApplyStorage(uid uint32, snapshot model.StorageSnapshot) error {
	if err := snapshot.Validate(); err != nil {
		return errors.New("invalid storage snapshot")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	username, trusted := h.byUID[uid]
	if !trusted || username != snapshot.Username {
		return errors.New("storage peer identity mismatch")
	}
	now := h.now().UTC()
	if !storageTimesValid(snapshot.Roots, snapshot.ObservedAt, now) {
		return errors.New("storage observation timestamp outside allowed range")
	}
	if h.storage == nil {
		h.storage = make(map[string]storageObservation, len(h.order))
	}
	if prior, exists := h.storage[username]; exists && snapshot.ObservedAt.Before(prior.snapshot.ObservedAt) {
		return errors.New("out-of-order storage snapshot")
	}
	h.storage[username] = storageObservation{snapshot: cloneStorageSnapshot(snapshot), seenAt: now}
	return nil
}

func (h *Hub) StorageStatus() StorageResponse {
	h.mu.RLock()
	defer h.mu.RUnlock()
	now := h.now().UTC()
	response := StorageResponse{SchemaVersion: model.StorageSchemaVersion, GeneratedAt: now, Demo: h.demo, Users: make([]StorageUserStatus, 0, len(h.order))}
	// Reuse the canonical public account/user mapping. Storage is tied to
	// Linux ownership, not to whichever OpenAI login collected the observation.
	accounts := make(map[string]*model.Account)
	for _, account := range h.statusLocked(now).Accounts {
		for _, user := range account.Users {
			accounts[user.Username] = account.Account
		}
	}
	for _, username := range h.order {
		stored := h.entries[username]
		role := model.UserRoleConsumer
		if stored.identity.ExpectedEmail != "" {
			role = model.UserRoleAnchor
		}
		account := accounts[username]
		// An anchor's configured email is not proof of its current login.
		// Do not label signed-out, stale or wrong-account observations as current.
		if stored.current.State != model.StateOK || entryStale(stored, now, h.staleAfter) ||
			(role == model.UserRoleAnchor && snapshotAccountKey(stored.current) != model.AccountKey(stored.identity.ExpectedEmail)) {
			account = nil
		}
		user := StorageUserStatus{Username: username, Role: role, Account: cloneAccount(account), Stale: true, QuotaStale: true}
		if observed, exists := h.storage[username]; exists {
			copied := cloneStorageSnapshot(observed.snapshot)
			expireStorageIndexProgress(copied.Roots, now)
			seenAt := observed.seenAt
			user.Storage = &copied
			user.LastSeenAt = &seenAt
			user.Stale = storageReportStale(copied.Roots, copied.ObservedAt, seenAt, now, storageStaleAfter)
		}
		if observed, exists := h.filesystemQuota[username]; exists {
			copied := cloneFilesystemQuotaSnapshot(observed.snapshot)
			user.FilesystemQuota = &copied
			user.QuotaStale = now.Sub(observed.seenAt) > filesystemQuotaStaleAfter || now.Sub(copied.ObservedAt) > filesystemQuotaStaleAfter
		}
		response.Users = append(response.Users, user)
	}
	if h.commonStorageUID != nil || h.commonStorage != nil || h.commonFilesystemQuota != nil {
		common := &CommonStorageStatus{Path: "/common", Stale: true, QuotaStale: true}
		if h.commonStorage != nil {
			copied := cloneCommonStorageSnapshot(h.commonStorage.snapshot)
			expireStorageIndexProgress(copied.Roots, now)
			seenAt := h.commonStorage.seenAt
			common.Storage, common.LastSeenAt = &copied, &seenAt
			common.Stale = storageReportStale(copied.Roots, copied.ObservedAt, seenAt, now, commonStorageStaleAfter)
		}
		if h.commonFilesystemQuota != nil {
			copied := cloneCommonFilesystemQuotaSnapshot(h.commonFilesystemQuota.snapshot)
			common.FilesystemQuota = &copied
			common.QuotaStale = now.Sub(h.commonFilesystemQuota.seenAt) > filesystemQuotaStaleAfter || now.Sub(copied.ObservedAt) > filesystemQuotaStaleAfter
		}
		response.Common = common
	}
	if h.sharedFilesystemQuota != nil {
		copied := cloneSharedFilesystemQuotaSnapshot(h.sharedFilesystemQuota.snapshot)
		response.Shared = &SharedStorageStatus{Path: "/shared", FilesystemQuota: &copied,
			QuotaStale: now.Sub(h.sharedFilesystemQuota.seenAt) > filesystemQuotaStaleAfter || now.Sub(copied.ObservedAt) > filesystemQuotaStaleAfter}
	}
	return response
}

func cloneCommonStorageSnapshot(snapshot model.CommonStorageSnapshot) model.CommonStorageSnapshot {
	copy := snapshot
	copy.Roots = cloneStorageSnapshot(model.StorageSnapshot{Roots: snapshot.Roots}).Roots
	return copy
}

func cloneStorageSnapshot(snapshot model.StorageSnapshot) model.StorageSnapshot {
	copy := snapshot
	copy.Roots = make([]model.StorageRoot, len(snapshot.Roots))
	for i, root := range snapshot.Roots {
		copy.Roots[i] = root
		if root.IndexedAt != nil {
			indexedAt := *root.IndexedAt
			copy.Roots[i].IndexedAt = &indexedAt
		}
		copy.Roots[i].IndexProgress = cloneStorageIndexProgress(root.IndexProgress)
		copy.Roots[i].Directories = cloneStorageDirectories(root.Directories)
	}
	return copy
}

func storageTimesValid(roots []model.StorageRoot, observedAt, now time.Time) bool {
	if observedAt.After(now.Add(5*time.Minute)) || observedAt.Before(now.Add(-24*time.Hour)) {
		return false
	}
	for _, root := range roots {
		if root.IndexedAt != nil && (root.IndexedAt.After(now.Add(5*time.Minute)) || root.IndexedAt.After(observedAt.Add(5*time.Minute))) {
			return false
		}
		if root.IndexProgress != nil && (root.IndexProgress.UpdatedAt.After(now.Add(5*time.Minute)) || root.IndexProgress.UpdatedAt.After(observedAt.Add(5*time.Minute))) {
			return false
		}
	}
	return true
}

func cloneStorageIndexProgress(progress *model.StorageIndexProgress) *model.StorageIndexProgress {
	if progress == nil {
		return nil
	}
	copy := *progress
	if progress.StartedAt != nil {
		startedAt := *progress.StartedAt
		copy.StartedAt = &startedAt
	}
	copyCounter := func(value *int64) *int64 {
		if value == nil {
			return nil
		}
		copied := *value
		return &copied
	}
	copy.Files, copy.Directories, copy.AllocatedBytes = copyCounter(progress.Files), copyCounter(progress.Directories), copyCounter(progress.AllocatedBytes)
	return &copy
}

// A missed final notification or killed worker must not leave an eternal
// running indicator. Derive this on public copies, preserving stored heartbeats
// and completed cache timestamps independently of live activity.
func expireStorageIndexProgress(roots []model.StorageRoot, now time.Time) {
	for i := range roots {
		progress := roots[i].IndexProgress
		if progress != nil && (progress.State == "indexing" || progress.State == "exporting") && now.Sub(progress.UpdatedAt) > storageIndexHeartbeatTTL {
			progress.State = "interrupted"
		}
	}
}

// Re-publishing a cached Duc report is a heartbeat, not a fresh measurement.
// Judge its age by successful index completion, independently for every root.
func storageReportStale(roots []model.StorageRoot, observedAt, seenAt, now time.Time, legacyTTL time.Duration) bool {
	for _, root := range roots {
		ttl, measuredAt := legacyTTL, observedAt
		if root.Scanner == "duc" {
			ttl = ducStorageStaleAfter
			if root.IndexedAt == nil {
				return true
			}
			measuredAt = *root.IndexedAt
		}
		if now.Sub(seenAt) > ttl || now.Sub(measuredAt) > ttl {
			return true
		}
	}
	return len(roots) == 0
}

func cloneStorageDirectories(directories []model.StorageDirectory) []model.StorageDirectory {
	copy := make([]model.StorageDirectory, len(directories))
	for i, directory := range directories {
		copy[i] = directory
		copy[i].Directories = cloneStorageDirectories(directory.Directories)
	}
	return copy
}

func (h *Hub) seedCommonStorageDemo(observedAt time.Time) {
	const gib = int64(1 << 30)
	snapshot := model.CommonStorageSnapshot{SchemaVersion: 1, Scope: "common", ObservedAt: observedAt,
		Roots: []model.StorageRoot{{Label: "common", Path: "/common", State: "partial", Complete: false,
			AllocatedBytes: 4096 * gib, ApparentBytes: 8192 * gib, Entries: 250000, SkippedEntries: 1, ScanLimit: "entry_limit",
			Directories: []model.StorageDirectory{
				{Name: "dev", Path: "dev", AllocatedBytes: 3072 * gib, ApparentBytes: 6144 * gib},
				{Name: "ben", Path: "ben", AllocatedBytes: 512 * gib, ApparentBytes: 1024 * gib},
				{Name: "nix", Path: "nix", AllocatedBytes: 256 * gib, ApparentBytes: 512 * gib},
			}}},
	}
	// SeedDemo is an explicit synthetic preview operation, not a live scan or
	// peer authorization change. It never grants an inventory account access.
	h.mu.Lock()
	h.commonStorage = &commonStorageObservation{snapshot: cloneCommonStorageSnapshot(snapshot), seenAt: h.now().UTC()}
	h.mu.Unlock()
	used, free := int64(5120*gib), int64(6144*gib)
	_ = h.ApplyCommonFilesystemQuota(0, model.CommonFilesystemQuotaSnapshot{SchemaVersion: 1, Scope: "common", ObservedAt: observedAt,
		Roots: []model.FilesystemQuotaRoot{{Label: "common", Path: "/common", State: "ok", Dataset: "demo/common", Scope: "dataset", UsedBytes: &used, AvailableBytes: &free, FilesystemAvailableBytes: &free, QuotaKind: "none"}},
	})
	sharedLive, sharedSnapshots := int64(6144*gib), int64(400*gib)
	sharedUsed := sharedLive + sharedSnapshots
	_ = h.ApplySharedFilesystemQuota(0, model.SharedFilesystemQuotaSnapshot{SchemaVersion: 1, Scope: "shared", ObservedAt: observedAt,
		Roots: []model.FilesystemQuotaRoot{{Label: "shared", Path: "/shared", State: "ok", Dataset: "demo/shared", Scope: "dataset", UsedBytes: &sharedUsed,
			DatasetBytes: &sharedLive, SnapshotBytes: &sharedSnapshots, AvailableBytes: &free, FilesystemAvailableBytes: &free, QuotaKind: "none"}},
	})
}

// Preview fixtures are synthetic; enabling demo never scans a user's files.
func (h *Hub) seedStorageDemo(uid uint32, username string, index int, observedAt time.Time) {
	const mib = int64(1 << 20)
	scale := int64(index + 1)
	root := model.StorageRoot{
		Label: "home", Path: "/home/" + username, State: "ok", Complete: true,
		AllocatedBytes: 16 * scale * mib, ApparentBytes: 64 * scale * mib, Entries: 432,
		Directories: []model.StorageDirectory{
			{Name: ".codex", Path: ".codex", AllocatedBytes: 8 * scale * mib, ApparentBytes: 32 * scale * mib,
				Directories: []model.StorageDirectory{
					{Name: "sessions", Path: ".codex/sessions", AllocatedBytes: 6 * scale * mib, ApparentBytes: 24 * scale * mib},
					{Name: "archived_sessions", Path: ".codex/archived_sessions", AllocatedBytes: scale * mib, ApparentBytes: 4 * scale * mib},
				}},
			{Name: "projects", Path: "projects", AllocatedBytes: 4 * scale * mib, ApparentBytes: 16 * scale * mib},
			{Name: ".cache", Path: ".cache", AllocatedBytes: 2 * scale * mib, ApparentBytes: 8 * scale * mib},
		},
	}
	shared := model.StorageRoot{Label: "shared", Path: "/shared/" + username, State: "ok", Complete: true,
		AllocatedBytes: 32 * scale * mib, ApparentBytes: 128 * scale * mib, Entries: 72,
		Directories: []model.StorageDirectory{{Name: "datasets", Path: "datasets", AllocatedBytes: 24 * scale * mib, ApparentBytes: 96 * scale * mib}},
	}
	if index%3 == 1 {
		shared.State = "partial"
		shared.Complete = false
		shared.SkippedEntries = 1
	}
	if index%3 == 2 {
		shared = model.StorageRoot{Label: "shared", Path: "/shared/" + username, State: "unavailable", SkippedEntries: 1}
	}
	_ = h.ApplyStorage(uid, model.StorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Username: username, ObservedAt: observedAt, Roots: []model.StorageRoot{root, shared}})
	h.seedFilesystemQuotaDemo(username, index, observedAt)
}

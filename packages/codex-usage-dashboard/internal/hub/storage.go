package hub

import (
	"errors"
	"time"

	"codex-usage-dashboard/internal/model"
)

const storageStaleAfter = 35 * time.Minute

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
	SchemaVersion int                 `json:"schemaVersion"`
	GeneratedAt   time.Time           `json:"generatedAt"`
	Demo          bool                `json:"demo,omitempty"`
	Users         []StorageUserStatus `json:"users"`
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
	if snapshot.ObservedAt.After(now.Add(5*time.Minute)) || snapshot.ObservedAt.Before(now.Add(-24*time.Hour)) {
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
			seenAt := observed.seenAt
			user.Storage = &copied
			user.LastSeenAt = &seenAt
			user.Stale = now.Sub(observed.seenAt) > storageStaleAfter || now.Sub(copied.ObservedAt) > storageStaleAfter
		}
		if observed, exists := h.filesystemQuota[username]; exists {
			copied := cloneFilesystemQuotaSnapshot(observed.snapshot)
			user.FilesystemQuota = &copied
			user.QuotaStale = now.Sub(observed.seenAt) > filesystemQuotaStaleAfter || now.Sub(copied.ObservedAt) > filesystemQuotaStaleAfter
		}
		response.Users = append(response.Users, user)
	}
	return response
}

func cloneStorageSnapshot(snapshot model.StorageSnapshot) model.StorageSnapshot {
	copy := snapshot
	copy.Roots = make([]model.StorageRoot, len(snapshot.Roots))
	for i, root := range snapshot.Roots {
		copy.Roots[i] = root
		copy.Roots[i].Directories = cloneStorageDirectories(root.Directories)
	}
	return copy
}

func cloneStorageDirectories(directories []model.StorageDirectory) []model.StorageDirectory {
	copy := make([]model.StorageDirectory, len(directories))
	for i, directory := range directories {
		copy[i] = directory
		copy[i].Directories = cloneStorageDirectories(directory.Directories)
	}
	return copy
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

package notices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"
	"unicode/utf8"
)

// Cache is refreshed independently of HTTP. Getters only inspect cached memory.
// refreshMu also prevents concurrent readers of successive published files from
// replacing a newer refresh with an older refresh result.
type Cache struct {
	path      string
	refreshMu sync.Mutex
	mu        sync.RWMutex
	snapshot  Snapshot
	failed    bool
}

// Open creates an initially unavailable cache, or a disabled cache for an empty
// path. The optional file is first read by Refresh or Run, never by a getter.
func Open(path string) *Cache {
	status := "unavailable"
	if path == "" {
		status = "disabled"
	}
	return &Cache{
		path:     path,
		snapshot: Snapshot{SchemaVersion: SchemaVersion, Status: status, Notices: []Notice{}},
	}
}

// Refresh atomically replaces cached data after fully validating a bounded file.
// Failures retain the last good data; Snapshot will expire notices as usual.
func (cache *Cache) Refresh(now time.Time) error {
	if cache == nil || cache.path == "" {
		return nil
	}
	cache.refreshMu.Lock()
	defer cache.refreshMu.Unlock()
	snapshot, err := readNoticeSnapshot(cache.path, now)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.failed = err != nil
	if err != nil {
		return noticeReadError(err)
	}
	cache.snapshot = copyNoticeSnapshot(snapshot)
	return nil
}

// Run refreshes immediately and then at the supplied interval until cancelled.
// An optional notice feed cannot interrupt dashboard monitoring.
func (cache *Cache) Run(ctx context.Context, interval time.Duration) {
	if cache == nil || cache.path == "" || ctx.Err() != nil {
		return
	}
	if interval <= 0 {
		interval = 15 * time.Second
	}
	_ = cache.Refresh(time.Now().UTC())
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			_ = cache.Refresh(now.UTC())
		}
	}
}

// Snapshot returns detached data with expiry and freshness evaluated at now.
// A nil cache has the same public response as explicitly disabling notices.
func (cache *Cache) Snapshot(now time.Time) Snapshot {
	if cache == nil {
		return Open("").Snapshot(now)
	}
	cache.mu.RLock()
	snapshot := copyNoticeSnapshot(cache.snapshot)
	failed := cache.failed
	cache.mu.RUnlock()
	active := make([]Notice, 0, len(snapshot.Notices))
	for _, notice := range snapshot.Notices {
		if notice.ExpiresAt.After(now) && (notice.ResetAt == nil || notice.ResetAt.After(now)) {
			active = append(active, notice)
		}
	}
	snapshot.Notices = active
	if failed {
		snapshot.Status = "unavailable"
	}
	if snapshot.Status == "disabled" {
		snapshot.Notices = []Notice{}
		snapshot.Stale = false
		return snapshot
	}
	freshAt := snapshot.UpdatedAt
	if snapshot.LastFetchedAt != nil {
		freshAt = *snapshot.LastFetchedAt
	}
	snapshot.Stale = failed || snapshot.Status == "unavailable" || freshAt.IsZero() || now.Sub(freshAt) >= StaleAfter
	return snapshot
}

func readNoticeSnapshot(path string, now time.Time) (Snapshot, error) {
	// Check before opening as well, so a misconfigured FIFO cannot block the
	// optional reader while waiting for a writer.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxNoticeFileBytes {
		return Snapshot{}, errors.New("invalid notice file")
	}
	file, err := os.Open(path)
	if err != nil {
		return Snapshot{}, errors.New("cannot open notice file")
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxNoticeFileBytes {
		return Snapshot{}, errors.New("invalid notice file")
	}
	payload, err := io.ReadAll(io.LimitReader(file, maxNoticeFileBytes+1))
	if err != nil || len(payload) > maxNoticeFileBytes {
		return Snapshot{}, errors.New("cannot read bounded notice file")
	}
	if !utf8.Valid(payload) || !json.Valid(payload) {
		return Snapshot{}, errors.New("invalid notice JSON")
	}
	if err := rejectNoticeDuplicateKeys(json.NewDecoder(bytes.NewReader(payload))); err != nil {
		return Snapshot{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var snapshot Snapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return Snapshot{}, errors.New("invalid notice JSON fields")
	}
	if err := validateNoticeSnapshot(snapshot, now); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

// encoding/json otherwise accepts duplicate keys, including conflicting source
// URLs. Refuse ambiguity before decoding into the public types.
func rejectNoticeDuplicateKeys(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return errors.New("invalid notice JSON")
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	keys := map[string]bool{}
	for decoder.More() {
		if delim == '{' {
			key, err := decoder.Token()
			if err != nil {
				return errors.New("invalid notice JSON")
			}
			name, ok := key.(string)
			if !ok || keys[name] {
				return errors.New("duplicate notice JSON field")
			}
			// Struct decoding also accepts case-insensitive aliases. Require
			// the exact contract spelling; DisallowUnknownFields below checks
			// which of these keys belongs to each nested object.
			switch name {
			case "schemaVersion", "updatedAt", "lastFetchedAt", "lastAnalyzedAt", "latestPostAt", "coverageSince",
				"status", "pendingPosts", "analyzedPosts", "notices", "stale",
				"id", "summary", "timing", "audience", "publishedAt", "expiresAt", "resetAt", "sources",
				"quote", "url":
			default:
				return errors.New("invalid notice JSON field")
			}
			keys[name] = true
		}
		if err := rejectNoticeDuplicateKeys(decoder); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	if err != nil {
		return errors.New("invalid notice JSON")
	}
	return nil
}

// Package notices reads the optional, independently collected reset notices.
package notices

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	SchemaVersion = 1
	// StaleAfter allows for the source feed's 40 minute cache lifetime and
	// delayed collector runs without presenting old coverage as current.
	StaleAfter            = 90 * time.Minute
	maxNoticeFileBytes    = 64 << 10
	noticeFutureTolerance = 5 * time.Minute
)

type Source struct {
	ID    string `json:"id"`
	Quote string `json:"quote"`
	URL   string `json:"url"`
}

type Notice struct {
	ID          string     `json:"id"`
	Summary     string     `json:"summary"`
	Timing      string     `json:"timing"`
	Audience    string     `json:"audience"`
	PublishedAt time.Time  `json:"publishedAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	ResetAt     *time.Time `json:"resetAt,omitempty"`
	Sources     []Source   `json:"sources"`
}

type Snapshot struct {
	SchemaVersion  int        `json:"schemaVersion"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	LastFetchedAt  *time.Time `json:"lastFetchedAt,omitempty"`
	LastAnalyzedAt *time.Time `json:"lastAnalyzedAt,omitempty"`
	LatestPostAt   *time.Time `json:"latestPostAt,omitempty"`
	CoverageSince  *time.Time `json:"coverageSince,omitempty"`
	Status         string     `json:"status"`
	PendingPosts   int        `json:"pendingPosts"`
	AnalyzedPosts  int        `json:"analyzedPosts"`
	Notices        []Notice   `json:"notices"`
	Stale          bool       `json:"stale"`
}

func validateNoticeSnapshot(snapshot Snapshot, now time.Time) error {
	if snapshot.SchemaVersion != SchemaVersion {
		return errors.New("unsupported reset notice schema")
	}
	switch snapshot.Status {
	case "ok", "pending", "unavailable", "disabled":
	default:
		return errors.New("invalid reset notice status")
	}
	if snapshot.PendingPosts < 0 || snapshot.AnalyzedPosts < 0 {
		return errors.New("invalid reset notice post counts")
	}
	if !validNoticeTime(snapshot.UpdatedAt) || snapshot.UpdatedAt.After(now.Add(noticeFutureTolerance)) {
		return errors.New("invalid reset notice update time")
	}
	for _, timestamp := range []*time.Time{snapshot.LastFetchedAt, snapshot.LastAnalyzedAt, snapshot.LatestPostAt, snapshot.CoverageSince} {
		if timestamp != nil && (!validNoticeTime(*timestamp) || timestamp.After(now.Add(noticeFutureTolerance))) {
			return errors.New("invalid reset notice coverage time")
		}
	}
	if snapshot.CoverageSince != nil && snapshot.LatestPostAt != nil && snapshot.CoverageSince.After(*snapshot.LatestPostAt) {
		return errors.New("invalid reset notice coverage range")
	}
	if len(snapshot.Notices) > 4 {
		return errors.New("too many reset notices")
	}
	seen := make(map[string]bool, len(snapshot.Notices))
	for _, notice := range snapshot.Notices {
		if err := validateReaderNotice(notice, now); err != nil {
			return err
		}
		if seen[notice.ID] {
			return errors.New("duplicate reset notice")
		}
		seen[notice.ID] = true
	}
	return nil
}

func validateReaderNotice(notice Notice, now time.Time) error {
	if !boundedNoticeText(notice.ID, 100) || !boundedNoticeText(notice.Summary, 180) ||
		!boundedNoticeText(notice.Timing, 160) || !boundedNoticeText(notice.Audience, 100) {
		return errors.New("invalid reset notice text")
	}
	if !validNoticeTime(notice.PublishedAt) || notice.PublishedAt.After(now.Add(noticeFutureTolerance)) ||
		!validNoticeTime(notice.ExpiresAt) || !notice.ExpiresAt.After(notice.PublishedAt) ||
		notice.ExpiresAt.After(notice.PublishedAt.Add(72*time.Hour)) {
		return errors.New("invalid reset notice lifetime")
	}
	if notice.ResetAt != nil && (!validNoticeTime(*notice.ResetAt) ||
		!notice.ResetAt.After(notice.PublishedAt) || notice.ResetAt.After(notice.ExpiresAt)) {
		return errors.New("invalid reset notice reset time")
	}
	if len(notice.Sources) < 1 || len(notice.Sources) > 4 {
		return errors.New("invalid reset notice sources")
	}
	seen := make(map[string]bool, len(notice.Sources))
	for _, source := range notice.Sources {
		if !validNoticeSourceID(source.ID) || !boundedNoticeText(source.Quote, 240) ||
			source.URL != "https://xxcancel.com/thsottiaux/status/"+source.ID || seen[source.ID] {
			return errors.New("invalid reset notice source")
		}
		seen[source.ID] = true
	}
	return nil
}

func boundedNoticeText(value string, limit int) bool {
	return utf8.ValidString(value) && strings.TrimSpace(value) != "" && !strings.ContainsRune(value, '\x00') && utf8.RuneCountInString(value) <= limit
}

func validNoticeSourceID(id string) bool {
	if len(id) < 10 || len(id) > 25 {
		return false
	}
	for _, digit := range id {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func validNoticeTime(value time.Time) bool {
	_, offset := value.Zone()
	return !value.IsZero() && value.Year() >= 1 && value.Year() <= 9999 && offset == 0
}

func copyNoticeTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := value.UTC()
	return &copy
}

func copyNoticeSnapshot(snapshot Snapshot) Snapshot {
	snapshot.UpdatedAt = snapshot.UpdatedAt.UTC()
	snapshot.LastFetchedAt = copyNoticeTime(snapshot.LastFetchedAt)
	snapshot.LastAnalyzedAt = copyNoticeTime(snapshot.LastAnalyzedAt)
	snapshot.LatestPostAt = copyNoticeTime(snapshot.LatestPostAt)
	snapshot.CoverageSince = copyNoticeTime(snapshot.CoverageSince)
	notices := make([]Notice, len(snapshot.Notices))
	for index, notice := range snapshot.Notices {
		notice.PublishedAt = notice.PublishedAt.UTC()
		notice.ExpiresAt = notice.ExpiresAt.UTC()
		notice.ResetAt = copyNoticeTime(notice.ResetAt)
		notice.Sources = append([]Source{}, notice.Sources...)
		notices[index] = notice
	}
	snapshot.Notices = notices
	return snapshot
}

// Keep validation errors independent of publisher-controlled field contents.
func noticeReadError(err error) error {
	return fmt.Errorf("reset notices unavailable: %w", err)
}

package notices_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"codex-usage-dashboard/internal/notices"
)

func cacheTestTime() time.Time {
	return time.Date(2026, time.October, 24, 12, 0, 0, 0, time.UTC)
}

func cacheTestSnapshot(now time.Time) notices.Snapshot {
	fetched, analyzed := now.Add(-time.Minute), now.Add(-2*time.Minute)
	latest, coverage := now.Add(-15*time.Minute), now.Add(-24*time.Hour)
	reset := now.Add(time.Hour)
	return notices.Snapshot{
		SchemaVersion: 1, UpdatedAt: now,
		LastFetchedAt: &fetched, LastAnalyzedAt: &analyzed,
		LatestPostAt: &latest, CoverageSince: &coverage,
		Status: "ok", PendingPosts: 0, AnalyzedPosts: 3,
		Notices: []notices.Notice{{
			ID: "codex-reset-2026-10-24", Summary: "Codex limits will reset.",
			Timing: "At 13:00 UTC", Audience: "Codex Pro users",
			PublishedAt: latest, ExpiresAt: now.Add(2 * time.Hour), ResetAt: &reset,
			Sources: []notices.Source{{
				ID: "1981732131234567890", Quote: "Codex limits will reset.",
				URL: "https://xxcancel.com/thsottiaux/status/1981732131234567890",
			}},
		}},
	}
}

func cacheTestJSON(t *testing.T, snapshot notices.Snapshot) []byte {
	t.Helper()
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return payload
}

func cacheTestWrite(t *testing.T, path string, payload []byte) {
	t.Helper()
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func cacheTestLoad(t *testing.T, now time.Time, snapshot notices.Snapshot) (*notices.Cache, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notices.json")
	cacheTestWrite(t, path, cacheTestJSON(t, snapshot))
	cache := notices.Open(path)
	if err := cache.Refresh(now); err != nil {
		t.Fatalf("refresh valid fixture: %v", err)
	}
	return cache, path
}

func cacheTestEmptyNoticesJSON(t *testing.T, snapshot notices.Snapshot) {
	t.Helper()
	payload := cacheTestJSON(t, snapshot)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["notices"]) != "[]" {
		t.Fatalf("empty notices JSON = %s, want []", fields["notices"])
	}
}

func TestCacheDisabledAndNilSnapshot(t *testing.T) {
	now := cacheTestTime()
	for name, cache := range map[string]*notices.Cache{"empty path": notices.Open(""), "nil receiver": nil} {
		t.Run(name, func(t *testing.T) {
			got := cache.Snapshot(now)
			if got.SchemaVersion != 1 || got.Status != "disabled" || got.Stale || len(got.Notices) != 0 {
				t.Fatalf("disabled snapshot: %#v", got)
			}
			cacheTestEmptyNoticesJSON(t, got)
		})
	}
	if err := notices.Open("").Refresh(now); err != nil {
		t.Fatalf("disabled refresh: %v", err)
	}
}

func TestCacheMissingAndMalformedAreUnavailable(t *testing.T) {
	now := cacheTestTime()
	for _, malformed := range []bool{false, true} {
		t.Run(fmt.Sprintf("malformed=%t", malformed), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "notices.json")
			if malformed {
				cacheTestWrite(t, path, []byte(`{"schemaVersion":`))
			}
			cache := notices.Open(path)
			if err := cache.Refresh(now); err == nil {
				t.Fatal("refresh accepted missing or malformed file")
			}
			got := cache.Snapshot(now)
			if got.SchemaVersion != 1 || got.Status != "unavailable" || !got.Stale || len(got.Notices) != 0 {
				t.Fatalf("unavailable snapshot: %#v", got)
			}
			cacheTestEmptyNoticesJSON(t, got)
		})
	}
}

func TestCacheSnapshotDoesNotReadFile(t *testing.T) {
	now := cacheTestTime()
	original := cacheTestSnapshot(now)
	cache, path := cacheTestLoad(t, now, original)
	want := cache.Snapshot(now)
	replacement := cacheTestSnapshot(now)
	replacement.Notices[0].Summary = "A corrected announcement."
	cacheTestWrite(t, path, cacheTestJSON(t, replacement))
	if got := cache.Snapshot(now); !reflect.DeepEqual(got, want) {
		t.Fatalf("getter read replacement before refresh: %#v", got)
	}
	if err := cache.Refresh(now); err != nil {
		t.Fatal(err)
	}
	if got := cache.Snapshot(now); got.Notices[0].Summary != replacement.Notices[0].Summary {
		t.Fatalf("explicit refresh did not replace cached data: %#v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got := cache.Snapshot(now)
	if got.Status != "ok" || got.Stale || got.Notices[0].Summary != replacement.Notices[0].Summary {
		t.Fatalf("getter observed removed file: %#v", got)
	}
}

func TestCacheSnapshotDeepCopiesEveryPointerAndSlice(t *testing.T) {
	now := cacheTestTime()
	want := cacheTestSnapshot(now)
	cache, _ := cacheTestLoad(t, now, want)
	got := cache.Snapshot(now)
	for _, pointer := range []*time.Time{got.LastFetchedAt, got.LastAnalyzedAt, got.LatestPostAt, got.CoverageSince, got.Notices[0].ResetAt} {
		*pointer = now.Add(-48 * time.Hour)
	}
	got.Notices[0].Sources[0].Quote = "mutated source"
	got.Notices[0].Sources = append(got.Notices[0].Sources, notices.Source{ID: "mutated"})
	got.Notices[0].Summary = "mutated notice"
	got.Notices = append(got.Notices, notices.Notice{ID: "mutated"})
	if actual := cache.Snapshot(now); !reflect.DeepEqual(actual, want) {
		t.Fatalf("caller mutated cached data:\n got: %#v\nwant: %#v", actual, want)
	}
	if want.Notices[0].Sources[0].Quote == "mutated source" || !want.LastFetchedAt.Equal(now.Add(-time.Minute)) {
		t.Fatal("independently returned snapshots share mutable data")
	}
}

func TestCacheExpiryIsDerivedWithoutMutatingCache(t *testing.T) {
	now := cacheTestTime()
	fixture := cacheTestSnapshot(now)
	fixture.Notices[0].ResetAt = nil
	fixture.Notices[0].ExpiresAt = now.Add(time.Minute)
	second := fixture.Notices[0]
	second.ID = "second-reset"
	second.ExpiresAt = now.Add(2 * time.Minute)
	fixture.Notices = append(fixture.Notices, second)
	cache, _ := cacheTestLoad(t, now, fixture)
	if got := cache.Snapshot(now.Add(time.Minute)); len(got.Notices) != 1 || got.Notices[0].ID != second.ID {
		t.Fatalf("notice remained active at exact expiration: %#v", got.Notices)
	}
	got := cache.Snapshot(now.Add(2 * time.Minute))
	if len(got.Notices) != 0 {
		t.Fatalf("expired notices returned: %#v", got.Notices)
	}
	cacheTestEmptyNoticesJSON(t, got)
	if got := cache.Snapshot(now); len(got.Notices) != 2 || got.Notices[0].ID != fixture.Notices[0].ID {
		t.Fatalf("expiry filtering mutated cached notice slice: %#v", got.Notices)
	}
}

func TestCacheFailureRetainsLastGoodUntilExpiryAndRecovers(t *testing.T) {
	now := cacheTestTime()
	for _, failure := range []string{"missing", "malformed", "invalid schema"} {
		t.Run(failure, func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			fixture.Notices[0].ResetAt = nil
			cache, path := cacheTestLoad(t, now, fixture)
			want := cache.Snapshot(now)
			switch failure {
			case "missing":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				cacheTestWrite(t, path, []byte(`{"notices":`))
			case "invalid schema":
				bad := cacheTestSnapshot(now)
				bad.SchemaVersion = 2
				bad.Notices[0].Summary = "Never publish a partially validated replacement."
				cacheTestWrite(t, path, cacheTestJSON(t, bad))
			}
			if err := cache.Refresh(now); err == nil {
				t.Fatal("bad refresh succeeded")
			}
			want.Status, want.Stale = "unavailable", true
			if got := cache.Snapshot(now); !reflect.DeepEqual(got, want) {
				t.Fatalf("last good data not retained after failure:\n got: %#v\nwant: %#v", got, want)
			}
			if got := cache.Snapshot(fixture.Notices[0].ExpiresAt); got.Status != "unavailable" || !got.Stale || len(got.Notices) != 0 {
				t.Fatalf("failed cache retained expired notices: %#v", got)
			}
			fixture.Notices[0].Summary = "Recovered announcement."
			cacheTestWrite(t, path, cacheTestJSON(t, fixture))
			if err := cache.Refresh(now); err != nil {
				t.Fatalf("recovery: %v", err)
			}
			if got := cache.Snapshot(now); got.Status != "ok" || got.Stale || len(got.Notices) != 1 || got.Notices[0].Summary != fixture.Notices[0].Summary {
				t.Fatalf("successful refresh did not recover cache: %#v", got)
			}
		})
	}
}

func TestCacheRemovesNoticeAtExplicitResetTime(t *testing.T) {
	now := cacheTestTime()
	fixture := cacheTestSnapshot(now)
	cache, _ := cacheTestLoad(t, now, fixture)
	resetAt := *fixture.Notices[0].ResetAt
	if got := cache.Snapshot(resetAt.Add(-time.Nanosecond)); len(got.Notices) != 1 {
		t.Fatal("notice disappeared before its explicit reset time")
	}
	got := cache.Snapshot(resetAt)
	if len(got.Notices) != 0 {
		t.Fatal("completed reset remained visible until the later expiry")
	}
	cacheTestEmptyNoticesJSON(t, got)
}

func TestCacheFreshnessUsesLastFetchedWithUpdatedFallback(t *testing.T) {
	if notices.StaleAfter != 90*time.Minute {
		t.Fatalf("StaleAfter = %v, want 90m", notices.StaleAfter)
	}
	now := cacheTestTime()
	for _, tt := range []struct {
		name                   string
		fetchedAge, updatedAge time.Duration
		omitFetched, wantStale bool
	}{
		{name: "recent fetch wins over old analysis", updatedAge: 4 * time.Hour},
		{name: "old fetch wins over recent update", fetchedAge: notices.StaleAfter + time.Nanosecond, wantStale: true},
		{name: "just before threshold", fetchedAge: notices.StaleAfter - time.Nanosecond},
		{name: "at threshold", fetchedAge: notices.StaleAfter, wantStale: true},
		{name: "fallback recent update", omitFetched: true},
		{name: "fallback old update", updatedAge: notices.StaleAfter + time.Nanosecond, omitFetched: true, wantStale: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			fixture.UpdatedAt = now.Add(-tt.updatedAge)
			fetched := now.Add(-tt.fetchedAge)
			fixture.LastFetchedAt = &fetched
			if tt.omitFetched {
				fixture.LastFetchedAt = nil
			}
			fixture.Stale = !tt.wantStale // The publisher's stale bit must not control the getter.
			cache, _ := cacheTestLoad(t, now, fixture)
			if got := cache.Snapshot(now); got.Stale != tt.wantStale || got.Status != "ok" || len(got.Notices) != 1 {
				t.Fatalf("freshness snapshot = %#v, want stale=%t", got, tt.wantStale)
			}
		})
	}
}

func TestCacheAcceptsContractStatusesAndEmptyNotices(t *testing.T) {
	now := cacheTestTime()
	for _, status := range []string{"ok", "pending", "unavailable", "disabled"} {
		t.Run(status, func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			fixture.Status, fixture.Notices = status, []notices.Notice{}
			if status == "pending" {
				fixture.PendingPosts = 2
			}
			cache, _ := cacheTestLoad(t, now, fixture)
			got := cache.Snapshot(now)
			if got.Status != status || got.PendingPosts != fixture.PendingPosts || got.AnalyzedPosts != fixture.AnalyzedPosts {
				t.Fatalf("status or coverage counts changed: %#v", got)
			}
			cacheTestEmptyNoticesJSON(t, got)
		})
	}
}

func TestCacheStrictJSONAndFileSize(t *testing.T) {
	now := cacheTestTime()
	valid := cacheTestJSON(t, cacheTestSnapshot(now))
	padded := append(append([]byte{}, valid...), bytes.Repeat([]byte(" "), (64<<10)-len(valid))...)
	tests := []struct {
		name    string
		payload []byte
		valid   bool
	}{
		{name: "valid", payload: valid, valid: true},
		{name: "exactly 64 KiB", payload: padded, valid: true},
		{name: "one byte over 64 KiB", payload: append(append([]byte{}, padded...), ' ')},
		{name: "unknown snapshot field", payload: bytes.Replace(valid, []byte(`"schemaVersion":1`), []byte(`"extra":true,"schemaVersion":1`), 1)},
		{name: "unknown notice field", payload: bytes.Replace(valid, []byte(`"summary":`), []byte(`"extra":true,"summary":`), 1)},
		{name: "unknown source field", payload: bytes.Replace(valid, []byte(`"quote":`), []byte(`"extra":true,"quote":`), 1)},
		{name: "duplicate snapshot key", payload: bytes.Replace(valid, []byte(`"schemaVersion":1`), []byte(`"schemaVersion":2,"schemaVersion":1`), 1)},
		{name: "duplicate notice key", payload: bytes.Replace(valid, []byte(`"summary":`), []byte(`"summary":"ambiguous","summary":`), 1)},
		{name: "duplicate source URL", payload: bytes.Replace(valid, []byte(`"url":`), []byte(`"url":"https://attacker.example/","url":`), 1)},
		{name: "case alias", payload: bytes.Replace(valid, []byte(`"schemaVersion":`), []byte(`"SchemaVersion":`), 1)},
		{name: "trailing object", payload: append(append([]byte{}, valid...), []byte(` {}`)...)},
		{name: "trailing null", payload: append(append([]byte{}, valid...), []byte(` null`)...)},
		{name: "trailing garbage", payload: append(append([]byte{}, valid...), 'x')},
		{name: "null snapshot", payload: []byte(`null`)},
		{name: "array snapshot", payload: []byte(`[]`)},
		{name: "empty", payload: []byte{}},
		{name: "missing schema", payload: bytes.Replace(valid, []byte(`"schemaVersion":1,`), nil, 1)},
		{name: "invalid timestamp syntax", payload: bytes.Replace(valid, []byte(now.Format(time.RFC3339)), []byte("2026-10-24T12:00:00"), 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "notices.json")
			cacheTestWrite(t, path, tt.payload)
			cache := notices.Open(path)
			err := cache.Refresh(now)
			if (err == nil) != tt.valid {
				t.Fatalf("Refresh error = %v, want valid=%t", err, tt.valid)
			}
			if !tt.valid {
				if got := cache.Snapshot(now); got.Status != "unavailable" || !got.Stale || len(got.Notices) != 0 {
					t.Fatalf("invalid file published data: %#v", got)
				}
			}
		})
	}
}

func TestCacheRejectsInvalidSnapshotFields(t *testing.T) {
	now := cacheTestTime()
	for _, tt := range []struct {
		name   string
		mutate func(*notices.Snapshot)
	}{
		{name: "unsupported schema", mutate: func(s *notices.Snapshot) { s.SchemaVersion = 2 }},
		{name: "zero schema", mutate: func(s *notices.Snapshot) { s.SchemaVersion = 0 }},
		{name: "unknown status", mutate: func(s *notices.Snapshot) { s.Status = "complete" }},
		{name: "empty status", mutate: func(s *notices.Snapshot) { s.Status = "" }},
		{name: "negative pending", mutate: func(s *notices.Snapshot) { s.PendingPosts = -1 }},
		{name: "negative analyzed", mutate: func(s *notices.Snapshot) { s.AnalyzedPosts = -1 }},
		{name: "five notices", mutate: func(s *notices.Snapshot) {
			for i := 1; i < 5; i++ {
				n := s.Notices[0]
				n.ID = fmt.Sprintf("reset-%d", i)
				s.Notices = append(s.Notices, n)
			}
		}},
		{name: "publish future", mutate: func(s *notices.Snapshot) { s.Notices[0].PublishedAt = now.Add(5*time.Minute + time.Nanosecond) }},
		{name: "zero published", mutate: func(s *notices.Snapshot) { s.Notices[0].PublishedAt = time.Time{} }},
		{name: "zero expires", mutate: func(s *notices.Snapshot) { s.Notices[0].ExpiresAt = time.Time{} }},
		{name: "expiry equals published", mutate: func(s *notices.Snapshot) { s.Notices[0].ExpiresAt = s.Notices[0].PublishedAt }},
		{name: "expiry before published", mutate: func(s *notices.Snapshot) { s.Notices[0].ExpiresAt = s.Notices[0].PublishedAt.Add(-time.Second) }},
		{name: "expiry beyond 72 hours", mutate: func(s *notices.Snapshot) {
			s.Notices[0].ExpiresAt = s.Notices[0].PublishedAt.Add(72*time.Hour + time.Nanosecond)
		}},
		{name: "reset equals published", mutate: func(s *notices.Snapshot) { value := s.Notices[0].PublishedAt; s.Notices[0].ResetAt = &value }},
		{name: "reset before published", mutate: func(s *notices.Snapshot) {
			value := s.Notices[0].PublishedAt.Add(-time.Second)
			s.Notices[0].ResetAt = &value
		}},
		{name: "reset after expiry", mutate: func(s *notices.Snapshot) {
			value := s.Notices[0].ExpiresAt.Add(time.Nanosecond)
			s.Notices[0].ResetAt = &value
		}},
		{name: "zero reset", mutate: func(s *notices.Snapshot) { s.Notices[0].ResetAt = &time.Time{} }},
		{name: "no sources", mutate: func(s *notices.Snapshot) { s.Notices[0].Sources = nil }},
		{name: "five sources", mutate: func(s *notices.Snapshot) { s.Notices[0].Sources = cacheTestSources(5) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			tt.mutate(&fixture)
			path := filepath.Join(t.TempDir(), "notices.json")
			cacheTestWrite(t, path, cacheTestJSON(t, fixture))
			if err := notices.Open(path).Refresh(now); err == nil {
				t.Fatal("invalid snapshot accepted")
			}
		})
	}
}

func cacheTestSources(count int) []notices.Source {
	sources := make([]notices.Source, count)
	for i := range sources {
		id := fmt.Sprintf("198173213123456789%d", i)
		sources[i] = notices.Source{ID: id, Quote: "Codex limits will reset.", URL: "https://xxcancel.com/thsottiaux/status/" + id}
	}
	return sources
}

func TestCacheTimestampFieldsRequireUTCAndBoundedFuture(t *testing.T) {
	now := cacheTestTime()
	for _, field := range []struct {
		name string
		set  func(*notices.Snapshot, time.Time)
	}{
		{name: "updatedAt", set: func(s *notices.Snapshot, v time.Time) { s.UpdatedAt = v }},
		{name: "lastFetchedAt", set: func(s *notices.Snapshot, v time.Time) { s.LastFetchedAt = &v }},
		{name: "lastAnalyzedAt", set: func(s *notices.Snapshot, v time.Time) { s.LastAnalyzedAt = &v }},
		{name: "latestPostAt", set: func(s *notices.Snapshot, v time.Time) { s.LatestPostAt = &v }},
		{name: "coverageSince", set: func(s *notices.Snapshot, v time.Time) { s.CoverageSince = &v }},
	} {
		for _, value := range []struct {
			name string
			time time.Time
		}{
			{name: "zero", time: time.Time{}},
			{name: "future", time: now.Add(5*time.Minute + time.Nanosecond)},
			{name: "non-UTC", time: now.Add(-30 * time.Minute).In(time.FixedZone("offset", 3600))},
		} {
			t.Run(field.name+"/"+value.name, func(t *testing.T) {
				fixture := cacheTestSnapshot(now)
				fixture.LatestPostAt = nil // Isolate timestamp validation from coverage ordering.
				field.set(&fixture, value.time)
				path := filepath.Join(t.TempDir(), "notices.json")
				cacheTestWrite(t, path, cacheTestJSON(t, fixture))
				if err := notices.Open(path).Refresh(now); err == nil {
					t.Fatal("invalid metadata timestamp accepted")
				}
			})
		}
	}
	for _, field := range []struct {
		name   string
		offset time.Duration
		set    func(*notices.Notice, time.Time)
	}{
		{name: "publishedAt", offset: -15 * time.Minute, set: func(n *notices.Notice, v time.Time) { n.PublishedAt = v }},
		{name: "expiresAt", offset: 2 * time.Hour, set: func(n *notices.Notice, v time.Time) { n.ExpiresAt = v }},
		{name: "resetAt", offset: time.Hour, set: func(n *notices.Notice, v time.Time) { n.ResetAt = &v }},
	} {
		t.Run(field.name+"/non-UTC", func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			field.set(&fixture.Notices[0], now.Add(field.offset).In(time.FixedZone("offset", 3600)))
			path := filepath.Join(t.TempDir(), "notices.json")
			cacheTestWrite(t, path, cacheTestJSON(t, fixture))
			if err := notices.Open(path).Refresh(now); err == nil {
				t.Fatal("non-UTC notice timestamp accepted")
			}
		})
	}
}

func TestCacheTextBoundsCountRunes(t *testing.T) {
	now := cacheTestTime()
	for _, field := range []struct {
		name  string
		limit int
		set   func(*notices.Notice, string)
	}{
		{name: "summary", limit: 180, set: func(n *notices.Notice, v string) { n.Summary = v }},
		{name: "timing", limit: 160, set: func(n *notices.Notice, v string) { n.Timing = v }},
		{name: "audience", limit: 100, set: func(n *notices.Notice, v string) { n.Audience = v }},
		{name: "quote", limit: 240, set: func(n *notices.Notice, v string) { n.Sources[0].Quote = v }},
	} {
		for _, value := range []struct {
			name, text string
			valid      bool
		}{
			{name: "empty"},
			{name: "whitespace", text: " \t\n\u2003"},
			{name: "at rune limit", text: strings.Repeat("界", field.limit), valid: true},
			{name: "over rune limit", text: strings.Repeat("界", field.limit+1)},
		} {
			t.Run(field.name+"/"+value.name, func(t *testing.T) {
				fixture := cacheTestSnapshot(now)
				field.set(&fixture.Notices[0], value.text)
				path := filepath.Join(t.TempDir(), "notices.json")
				cacheTestWrite(t, path, cacheTestJSON(t, fixture))
				err := notices.Open(path).Refresh(now)
				if (err == nil) != value.valid {
					t.Fatalf("Refresh error = %v, want valid=%t", err, value.valid)
				}
			})
		}
	}
}

func TestCacheSourceIDsAndDeterministicURLs(t *testing.T) {
	now := cacheTestTime()
	for _, id := range []struct {
		name, value string
		valid       bool
	}{
		{name: "minimum digits", value: "1234567890", valid: true},
		{name: "maximum digits", value: strings.Repeat("9", 25), valid: true},
		{name: "short", value: "123456789"},
		{name: "long", value: strings.Repeat("9", 26)},
		{name: "non digit", value: "123456789a"},
		{name: "unicode digits", value: strings.Repeat("١", 10)},
		{name: "signed", value: "+1234567890"},
	} {
		t.Run(id.name, func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			fixture.Notices[0].Sources[0].ID = id.value
			fixture.Notices[0].Sources[0].URL = "https://xxcancel.com/thsottiaux/status/" + id.value
			path := filepath.Join(t.TempDir(), "notices.json")
			cacheTestWrite(t, path, cacheTestJSON(t, fixture))
			err := notices.Open(path).Refresh(now)
			if (err == nil) != id.valid {
				t.Fatalf("Refresh error = %v, want valid=%t", err, id.valid)
			}
		})
	}
	for name, url := range map[string]string{
		"single x":       "https://xcancel.com/thsottiaux/status/1981732131234567890",
		"wrong author":   "https://xxcancel.com/other/status/1981732131234567890",
		"http":           "http://xxcancel.com/thsottiaux/status/1981732131234567890",
		"different ID":   "https://xxcancel.com/thsottiaux/status/1981732131234567891",
		"query":          "https://xxcancel.com/thsottiaux/status/1981732131234567890?extra=1",
		"fragment":       "https://xxcancel.com/thsottiaux/status/1981732131234567890#fragment",
		"trailing slash": "https://xxcancel.com/thsottiaux/status/1981732131234567890/",
		"empty":          "",
	} {
		t.Run(name, func(t *testing.T) {
			fixture := cacheTestSnapshot(now)
			fixture.Notices[0].Sources[0].URL = url
			path := filepath.Join(t.TempDir(), "notices.json")
			cacheTestWrite(t, path, cacheTestJSON(t, fixture))
			if err := notices.Open(path).Refresh(now); err == nil {
				t.Fatal("noncanonical source URL accepted")
			}
		})
	}
}

func TestCacheAcceptsInclusiveValidationBoundaries(t *testing.T) {
	now := cacheTestTime()
	fixture := cacheTestSnapshot(now)
	future := now.Add(5 * time.Minute)
	fixture.UpdatedAt = future
	fixture.LastFetchedAt, fixture.LastAnalyzedAt = &future, &future
	fixture.LatestPostAt, fixture.CoverageSince = &future, &future
	fixture.Notices[0].PublishedAt = future
	fixture.Notices[0].ExpiresAt = future.Add(72 * time.Hour)
	reset := fixture.Notices[0].ExpiresAt
	fixture.Notices[0].ResetAt = &reset
	fixture.Notices[0].Sources = cacheTestSources(4)
	for i := 1; i < 4; i++ {
		notice := fixture.Notices[0]
		notice.ID = fmt.Sprintf("reset-%d", i)
		fixture.Notices = append(fixture.Notices, notice)
	}
	cache, _ := cacheTestLoad(t, now, fixture)
	if got := cache.Snapshot(now); got.Stale || len(got.Notices) != 4 || len(got.Notices[0].Sources) != 4 {
		t.Fatalf("valid boundary data changed: %#v", got)
	}
}

func TestCacheRunPollsAndStopsOnCancellation(t *testing.T) {
	now := time.Now().UTC()
	fixture := cacheTestSnapshot(now)
	cache, path := cacheTestLoad(t, now, fixture)
	fixture.Notices[0].Summary = "First background refresh."
	cacheTestWrite(t, path, cacheTestJSON(t, fixture))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); cache.Run(ctx, 5*time.Millisecond) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("Run did not stop after cancellation")
		}
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	waitForSummary := func(summary string) {
		t.Helper()
		for {
			got := cache.Snapshot(time.Now().UTC())
			if got.Status == "ok" && len(got.Notices) == 1 && got.Notices[0].Summary == summary {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("Run did not refresh notice summary to %q", summary)
			case <-ticker.C:
			}
		}
	}
	waitForSummary(fixture.Notices[0].Summary)
	// Wait for one background refresh before replacing the file again. A Run
	// implementation that only refreshes once must not satisfy this test.
	fixture.Notices[0].Summary = "A later announcement."
	cacheTestWrite(t, path, cacheTestJSON(t, fixture))
	waitForSummary(fixture.Notices[0].Summary)
}

func TestCacheRunAlreadyCancelledReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cache := notices.Open(filepath.Join(t.TempDir(), "missing.json"))
	done := make(chan struct{})
	go func() { defer close(done); cache.Run(ctx, time.Hour) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run ignored an already cancelled context")
	}
}

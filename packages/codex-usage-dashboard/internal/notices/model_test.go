package notices_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"codex-usage-dashboard/internal/notices"
)

const modelSourceJSON = `{
	"id": "1981732131234567890",
	"quote": "Codex Pro limits will reset tomorrow.",
	"url": "https://xxcancel.com/thsottiaux/status/1981732131234567890"
}`

const modelNoticeRequiredJSON = `
	"id": "codex-pro-reset-2026-10-24",
	"summary": "Codex Pro limits will reset tomorrow.",
	"timing": "October 24 at 09:00 UTC",
	"audience": "Codex Pro users",
	"publishedAt": "2026-10-23T09:00:00Z",
	"expiresAt": "2026-10-24T12:00:00Z",
	"sources": [` + modelSourceJSON + `]`

const modelNoticeJSON = `{` + modelNoticeRequiredJSON + `,
	"resetAt": "2026-10-24T09:00:00Z"
}`

const modelSnapshotRequiredJSON = `
	"schemaVersion": 1,
	"updatedAt": "2026-10-23T10:30:00Z",
	"status": "ok",
	"pendingPosts": 0,
	"analyzedPosts": 0,
	"notices": [` + modelNoticeJSON + `],
	"stale": false`

func TestModelSourceJSONContract(t *testing.T) {
	source := modelNoticeFixture().Sources[0]
	modelAssertJSONContract(t, source, modelSourceJSON)
}

func TestModelNoticeJSONContract(t *testing.T) {
	zero := time.Time{}
	tests := []struct {
		name    string
		resetAt *time.Time
		want    string
	}{
		{
			name:    "known reset uses UTC RFC3339",
			resetAt: modelNoticeFixture().ResetAt,
			want:    modelNoticeJSON,
		},
		{
			name: "nil reset is omitted",
			want: `{` + modelNoticeRequiredJSON + `}`,
		},
		{
			name:    "non-nil zero reset is retained",
			resetAt: &zero,
			want:    `{` + modelNoticeRequiredJSON + `,"resetAt":"0001-01-01T00:00:00Z"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			notice := modelNoticeFixture()
			notice.ResetAt = tt.resetAt
			modelAssertJSONContract(t, notice, tt.want)
		})
	}
}

func TestModelSnapshotJSONContract(t *testing.T) {
	lastFetchedAt := time.Date(2026, time.October, 23, 10, 29, 0, 0, time.UTC)
	lastAnalyzedAt := time.Date(2026, time.October, 23, 10, 28, 0, 0, time.UTC)
	latestPostAt := time.Date(2026, time.October, 23, 10, 27, 0, 0, time.UTC)
	coverageSince := time.Date(2026, time.October, 22, 9, 0, 0, 0, time.UTC)
	snapshot := modelSnapshotFixture()
	snapshot.LastFetchedAt = &lastFetchedAt
	snapshot.LastAnalyzedAt = &lastAnalyzedAt
	snapshot.LatestPostAt = &latestPostAt
	snapshot.CoverageSince = &coverageSince
	snapshot.Status = "pending"
	snapshot.PendingPosts = 2
	snapshot.AnalyzedPosts = 3
	snapshot.Stale = true

	modelAssertJSONContract(t, snapshot, `{
		"schemaVersion": 1,
		"updatedAt": "2026-10-23T10:30:00Z",
		"lastFetchedAt": "2026-10-23T10:29:00Z",
		"lastAnalyzedAt": "2026-10-23T10:28:00Z",
		"latestPostAt": "2026-10-23T10:27:00Z",
		"coverageSince": "2026-10-22T09:00:00Z",
		"status": "pending",
		"pendingPosts": 2,
		"analyzedPosts": 3,
		"notices": [`+modelNoticeJSON+`],
		"stale": true
	}`)
}

func TestModelSnapshotMetadataOmitEmpty(t *testing.T) {
	zero := time.Time{}
	tests := []struct {
		name string
		key  string
		set  func(*notices.Snapshot)
	}{
		{name: "nil metadata is omitted"},
		{
			name: "non-nil zero lastFetchedAt is retained",
			key:  "lastFetchedAt",
			set:  func(s *notices.Snapshot) { s.LastFetchedAt = &zero },
		},
		{
			name: "non-nil zero lastAnalyzedAt is retained",
			key:  "lastAnalyzedAt",
			set:  func(s *notices.Snapshot) { s.LastAnalyzedAt = &zero },
		},
		{
			name: "non-nil zero latestPostAt is retained",
			key:  "latestPostAt",
			set:  func(s *notices.Snapshot) { s.LatestPostAt = &zero },
		},
		{
			name: "non-nil zero coverageSince is retained",
			key:  "coverageSince",
			set:  func(s *notices.Snapshot) { s.CoverageSince = &zero },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snapshot := modelSnapshotFixture()
			want := `{` + modelSnapshotRequiredJSON
			if tt.set != nil {
				tt.set(&snapshot)
				want += `,"` + tt.key + `":"0001-01-01T00:00:00Z"`
			}
			modelAssertJSONContract(t, snapshot, want+`}`)
		})
	}
}

func modelNoticeFixture() notices.Notice {
	resetAt := time.Date(2026, time.October, 24, 9, 0, 0, 0, time.UTC)
	return notices.Notice{
		ID:          "codex-pro-reset-2026-10-24",
		Summary:     "Codex Pro limits will reset tomorrow.",
		Timing:      "October 24 at 09:00 UTC",
		Audience:    "Codex Pro users",
		PublishedAt: time.Date(2026, time.October, 23, 9, 0, 0, 0, time.UTC),
		ExpiresAt:   time.Date(2026, time.October, 24, 12, 0, 0, 0, time.UTC),
		ResetAt:     &resetAt,
		Sources: []notices.Source{{
			ID:    "1981732131234567890",
			Quote: "Codex Pro limits will reset tomorrow.",
			URL:   "https://xxcancel.com/thsottiaux/status/1981732131234567890",
		}},
	}
}

func modelSnapshotFixture() notices.Snapshot {
	return notices.Snapshot{
		SchemaVersion: 1,
		UpdatedAt:     time.Date(2026, time.October, 23, 10, 30, 0, 0, time.UTC),
		Status:        "ok",
		Notices:       []notices.Notice{modelNoticeFixture()},
	}
}

func modelAssertJSONContract[T any](t *testing.T, value T, wantJSON string) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %T: %v", value, err)
	}
	var got, want any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decode marshaled %T: %v", value, err)
	}
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatalf("decode expected JSON: %v", err)
	}
	// Comparing complete JSON values checks every public key and JSON type,
	// including nested sources, without depending on object key order.
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T JSON contract mismatch:\n got: %s\nwant: %s", value, data, wantJSON)
	}
	var roundTrip T
	if err := json.Unmarshal(data, &roundTrip); err != nil {
		t.Fatalf("unmarshal %T: %v", value, err)
	}
	if !reflect.DeepEqual(roundTrip, value) {
		t.Fatalf("%T round trip changed fields:\n got: %#v\nwant: %#v", value, roundTrip, value)
	}
}

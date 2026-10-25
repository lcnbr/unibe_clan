package notices

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMidnightDeadlineUsesLocalPublicationCalendar(t *testing.T) {
	for _, test := range []struct {
		name, publication, text, deadline string
	}{
		{"actual PST", "2026-10-25T03:40:04Z", "By midnight PST", "2026-10-25T08:00:00Z"},
		{"PDT", "2026-10-25T03:40:04Z", "By midnight PDT", "2026-10-25T07:00:00Z"},
		{"UTC", "2026-10-25T03:40:04Z", "By midnight UTC", "2026-10-26T00:00:00Z"},
		{"GMT", "2026-10-25T03:40:04Z", "before midnight GMT", "2026-10-26T00:00:00Z"},
		{"tomorrow suffix", "2026-10-25T03:40:04Z", "By midnight PST tomorrow", "2026-10-26T08:00:00Z"},
		{"tomorrow prefix", "2026-10-25T03:40:04Z", "Tomorrow by midnight PST", "2026-10-26T08:00:00Z"},
		{"today suffix", "2026-10-25T03:40:04Z", "By midnight PST today", "2026-10-25T08:00:00Z"},
		{"exact local midnight", "2026-10-25T08:00:00Z", "By midnight PST", "2026-10-26T08:00:00Z"},
		{"month rollover", "2026-11-01T03:40:04Z", "By midnight PST", "2026-11-01T08:00:00Z"},
		{"year rollover", "2026-12-31T23:40:04Z", "By midnight UTC", "2027-01-01T00:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			publication, err := time.Parse(time.RFC3339, test.publication)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := postDeadline(workerTestPost("2114200291319124163", test.text, publication))
			if !ok || got.Format(time.RFC3339) != test.deadline {
				t.Fatalf("got=%s known=%v want=%s", got, ok, test.deadline)
			}
		})
	}
	for _, text := range []string{"By midnight", "By midnight PT", "By midnight EST", "At midnight PST", "Midnight PST"} {
		if _, known := postDeadline(workerTestPost("2114200291319124163", text, time.Now().UTC())); known {
			t.Fatalf("invented deadline for %q", text)
		}
	}
}

func TestDeadlineQualificationCoversAllSupportedZones(t *testing.T) {
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	for _, text := range []string{"Before 18:00 CET", "By 18:00 EST", "Before 6pm CEST", "By 18:00 EDT"} {
		post := workerTestPost("2114200291319124163", "We will reset Codex quota. "+text, now.Add(-time.Hour))
		result := workerTestUpcoming(post)
		result.ResetAt = workerTime(now.Add(time.Hour))
		result.ExpiresAt = result.ResetAt
		result.Timing = text
		if validateAnalysis(post, result, now) == nil {
			t.Fatalf("deadline became an exact instant for %q", text)
		}
		result.ResetAt = nil
		result.Timing = "At 18:00"
		if validateAnalysis(post, result, now) == nil {
			t.Fatalf("deadline lost its qualification for %q", text)
		}
	}
}

func TestMidnightDeadlineCannotBecomeExactResetTime(t *testing.T) {
	root, reply, series := day20Fixture()
	reply.SeriesContext = series
	now := reply.PublishedAt.Add(time.Hour)
	result := day20Result(root, reply)
	result.ResetAt = result.ExpiresAt
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("by midnight became an exact reset instant")
	}
	result.ResetAt = nil
	result.Timing = "At 08:00 UTC"
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("published timing converted a deadline to an exact instant")
	}
	result.Timing = "By midnight PST"
	result.ExpiresAt = workerTime(result.ExpiresAt.Add(24 * time.Hour))
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("UTC calendar rollover accepted for PST midnight")
	}
	result = day20Result(root, reply)
	for _, at := range []time.Time{*result.ExpiresAt, result.ExpiresAt.Add(time.Second)} {
		past := excludePastAnnouncement(reply, result, at)
		if past.Classification != "uncertain" || past.ExpiresAt != nil || past.ResetAt != nil || len(past.RelatedIDs) != 0 {
			t.Fatalf("deadline claimed completion or remained upcoming: %+v", past)
		}
		if err := validateAnalysis(reply, past, at); err != nil {
			t.Fatal(err)
		}
	}
	// A separate explicit instant can support resetAt even if another event
	// sentence also contains an upper bound.
	exact := workerTestPost(reply.ID, "We will reset Codex quota at 11pm PST, before midnight PST.", reply.PublishedAt)
	exactResult := workerTestUpcoming(exact)
	exactResult.ResetAt = workerTime(time.Date(2026, 10, 25, 7, 0, 0, 0, time.UTC))
	exactResult.ExpiresAt = exactResult.ResetAt
	if err := validateAnalysis(exact, exactResult, now); err != nil {
		t.Fatal(err)
	}
}

func TestPastAncestorDeadlineDoesNotRetryForever(t *testing.T) {
	now := time.Date(2026, 10, 25, 9, 0, 0, 0, time.UTC)
	root := workerTestPost("2114200152701575656", "We will reset Codex quota by midnight PST.", time.Date(2026, 10, 25, 3, 39, 0, 0, time.UTC))
	reply := workerTestPost("2114200291319124163", "Yes", root.PublishedAt.Add(time.Minute))
	reply.Context = []feedPost{root}
	result := workerTestUpcoming(reply)
	result.Evidence = append(result.Evidence, analysisEvidence{PostID: root.ID, Quote: root.Text})
	result = excludePastAnnouncement(reply, result, now)
	if result.Classification != "uncertain" {
		t.Fatal("past inherited deadline remained upcoming")
	}
	if err := validateAnalysis(reply, result, now); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyQueueDeadlineRemainsLoadableForPolicyReplay(t *testing.T) {
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	post := workerTestPost("2114200291319124163", "We will reset Codex quota by midnight PST.", now.Add(-time.Hour))
	oldResult := workerTestUpcoming(post)
	// The old policy accepted both a wrong UTC-day rollover and an exact
	// reset time inferred from an upper bound. This must be replayed, not
	// rejected as a corrupt durable queue before it can be upgraded.
	oldResult.ExpiresAt = workerTime(time.Date(2026, 10, 26, 8, 0, 0, 0, time.UTC))
	oldResult.ResetAt = oldResult.ExpiresAt
	queue := collectorQueue{Version: 1, LastFetchedAt: workerTime(now), Posts: []queuedPost{{Post: post, Hash: collectorPostHash(post), SeenAt: now, Result: &oldResult, AnalyzedAt: workerTime(now)}}}
	path := filepath.Join(t.TempDir(), "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	loaded, err := readCollectorQueue(path)
	if err != nil || !loaded.Posts[0].pending() {
		t.Fatalf("legacy deadline could not be replayed: %v", err)
	}
	loaded.Posts[0].AnalysisVersion = analysisPolicyVersion
	if err := writeWorkerJSON(path, loaded, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readCollectorQueue(path); err == nil {
		t.Fatal("invalid deadline accepted under current policy version")
	}
}

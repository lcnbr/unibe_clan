package notices

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func dailySeriesQueue(t *testing.T, days int) collectorQueue {
	t.Helper()
	start := time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC)
	queue := collectorQueue{Version: 1}
	for day := 0; day < days; day++ {
		published := start.Add(time.Duration(day) * 24 * time.Hour)
		text := fmt.Sprintf("Day %d/ We will reset quota tomorrow.", day+1)
		if day%7 == 0 {
			text = fmt.Sprintf("Day %d/ We will reset Codex quota tomorrow.", day+1)
		}
		post := workerTestPost(fmt.Sprintf("2114200152701%06d", day), text, published)
		if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post}}, published); err != nil {
			t.Fatal(err)
		}
		post.SeriesContext = collectorSeriesContext(queue, post)
		result := workerTestUpcoming(post)
		result.ExpiresAt = workerTime(published.Add(24 * time.Hour))
		analyzed := published.Add(time.Minute)
		if validateAnalysis(post, result, analyzed) != nil {
			result = analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
		}
		withoutBackground := post
		withoutBackground.SeriesContext = nil
		if validateAnalysis(withoutBackground, result, analyzed) == nil {
			post = withoutBackground
		}
		entry := &queue.Posts[len(queue.Posts)-1]
		entry.Post, entry.Result = post, &result
		entry.AnalysisVersion, entry.AnalyzedAt = analysisPolicyVersion, workerTime(analyzed)
	}
	queue.LastFetchedAt = workerTime(queue.Posts[len(queue.Posts)-1].SeenAt.Add(time.Hour))
	return queue
}

func TestPruningLongSeriesKeepsProvenanceWithoutExpiredAnalysisGraph(t *testing.T) {
	queue := dailySeriesQueue(t, 90)
	now := queue.Posts[len(queue.Posts)-1].SeenAt.Add(2 * time.Hour)
	before := collectorSnapshot(queue, now, false)
	if len(before.Notices) != 1 {
		t.Fatalf("fixture lacks a visible upcoming notice: %+v", before)
	}
	path := filepath.Join(t.TempDir(), "queue.json")
	for pass := 0; pass < 2; pass++ {
		pruneCollectorQueue(&queue, now)
		full, archived := 0, 0
		for _, entry := range queue.Posts {
			if entry.RevisionOnly {
				archived++
				if entry.pending() || entry.Result != nil || len(entry.Post.SeriesContext) != 0 {
					t.Fatal("archived provenance retained an analysis dependency or pending work")
				}
			} else {
				full++
			}
		}
		if full != 30 || archived == 0 || len(queue.Posts) > 37 {
			t.Fatalf("unbounded series retention: full=%d archived=%d total=%d", full, archived, len(queue.Posts))
		}
		if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
			t.Fatal(err)
		}
		loaded, err := readCollectorQueue(path)
		if err != nil {
			t.Fatalf("saved analysis lost exact authored provenance: %v", err)
		}
		queue = loaded
		after := collectorSnapshot(queue, now, false)
		if after.PendingPosts != 0 || after.AnalyzedPosts != full || !reflect.DeepEqual(after.Notices, before.Notices) {
			t.Fatalf("pruning changed public notices or counted archives as analysis: %+v", after)
		}
	}
	pruneCollectorQueue(&queue, now.Add(40*24*time.Hour))
	if len(queue.Posts) != 0 || len(queue.ActiveHashes) != 0 {
		t.Fatal("unreferenced archived provenance survived its final consumer")
	}
}

func TestPruningPreservesOldPendingAnalysisAndOnlyItsDirectProofs(t *testing.T) {
	queue := dailySeriesQueue(t, 90)
	old := &queue.Posts[5]
	old.ContextPending = true
	old.Result.Classification = "cancelled"
	old.Result.ExpiresAt = nil
	oldID := old.Post.ID
	now := queue.Posts[len(queue.Posts)-1].SeenAt.Add(2 * time.Hour)
	pruneCollectorQueue(&queue, now)
	if len(queue.Posts) > 43 {
		t.Fatalf("pending historical analysis retained a transitive graph: %d", len(queue.Posts))
	}
	found := false
	for _, entry := range queue.Posts {
		if entry.Post.ID == oldID {
			found = entry.pending() && !entry.RevisionOnly && entry.Result != nil && len(entry.Post.SeriesContext) > 0
		}
	}
	if !found {
		t.Fatal("old actionable analysis or required scope evidence was stripped")
	}
	path := filepath.Join(t.TempDir(), "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readCollectorQueue(path); err != nil {
		t.Fatal(err)
	}
}

func TestArchivedRevisionStrictnessAndReactivation(t *testing.T) {
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	post := workerTestPost("2114200152701575656", "Day 20/ Codex update", now.Add(-40*24*time.Hour))
	archive := queuedPost{Post: post, Hash: collectorPostHash(post), SeenAt: post.PublishedAt, RevisionOnly: true}
	path := filepath.Join(t.TempDir(), "queue.json")
	for _, mutate := range []func(*queuedPost){
		func(p *queuedPost) {
			p.Result = &analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
		},
		func(p *queuedPost) { p.ContextPending = true },
		func(p *queuedPost) { p.AnalysisVersion = analysisPolicyVersion },
		func(p *queuedPost) { p.Attempts = 1 },
		func(p *queuedPost) { p.AnalyzedAt = workerTime(now) },
		func(p *queuedPost) { p.Post.ParentID = "2114200152701575657" },
		func(p *queuedPost) { p.Post.Context = []feedPost{post} },
	} {
		bad := archive
		mutate(&bad)
		queue := collectorQueue{Version: 1, Posts: []queuedPost{bad}}
		if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
			t.Fatal(err)
		}
		if _, err := readCollectorQueue(path); err == nil {
			t.Fatal("archive discriminator bypassed strict analysis/provenance shape")
		}
	}
	queue := collectorQueue{Version: 1, Posts: []queuedPost{archive}}
	invalid := workerTestPost("invalid", "Invalid post", now)
	if mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post, invalid}}, now) == nil || !queue.Posts[0].RevisionOnly {
		t.Fatal("failed merge partially reactivated an archived revision")
	}
	if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post, post}}, now); err != nil {
		t.Fatal(err)
	}
	if len(queue.Posts) != 1 || queue.Posts[0].RevisionOnly || !queue.Posts[0].pending() || !queue.Posts[0].SeenAt.Equal(now) {
		t.Fatalf("reobserved authored revision not reactivated once: %+v", queue)
	}
	queue.Posts[0].Attempts = 2
	if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post}}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if queue.Posts[0].Attempts != 2 || !queue.Posts[0].SeenAt.Equal(now) {
		t.Fatal("ordinary duplicate reset reactivated retry state")
	}
}

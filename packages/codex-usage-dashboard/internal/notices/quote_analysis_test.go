package notices

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func propagatedFixture() (feedPost, feedPost, feedPost, []feedPost) {
	root, reply, series := day20Fixture()
	completion := workerTestPost("2114237083652882932", "It is all propagated. Enjoy some mad codexing tomorrow. Fun week ahead too.", time.Date(2026, 10, 25, 6, 6, 16, 0, time.UTC))
	completion.QuoteID = reply.ID
	target := reply
	target.Context = nil
	completion.QuoteContext = []feedPost{target, root}
	completion.SeriesContext = series
	return completion, reply, root, series
}

func propagatedResult(completion, reply, root feedPost) analysisResult {
	return analysisResult{Classification: "completed", Evidence: []analysisEvidence{
		{PostID: completion.ID, Quote: "It is all propagated."},
		{PostID: reply.ID, Quote: reply.Text},
		{PostID: root.ID, Quote: root.Text},
	}, RelatedIDs: []string{reply.ID, root.ID}}
}

func TestSelfQuotedCompletionNeedsVerifiedEventAndSeriesScope(t *testing.T) {
	completion, reply, root, _ := propagatedFixture()
	result := propagatedResult(completion, reply, root)
	now := completion.PublishedAt.Add(time.Minute)
	if err := validateAnalysis(completion, result, now); err != nil {
		t.Fatal(err)
	}
	if completion.Reply || completion.ParentID != "" || len(completion.Context) != 0 || codexEvidence.MatchString(completion.Text) {
		t.Fatal("fixture fails to exercise separate self-quote provenance")
	}
	for _, test := range []struct {
		name   string
		mutate func(*feedPost, *analysisResult)
	}{
		{"unverified quote", func(p *feedPost, _ *analysisResult) { p.QuoteID, p.QuoteContext = "", nil }},
		{"no series scope", func(p *feedPost, _ *analysisResult) { p.SeriesContext = nil }},
		{"quote ID mismatch", func(p *feedPost, _ *analysisResult) { p.QuoteID = root.ID }},
		{"current post cycle", func(p *feedPost, _ *analysisResult) { p.QuoteID = p.ID }},
		{"unlinked ancestor", func(p *feedPost, _ *analysisResult) { p.QuoteContext[0].ParentID = "2114200152701575657" }},
		{"nonreply has ancestors", func(p *feedPost, _ *analysisResult) { p.QuoteContext[0].Reply = false }},
		{"nested quote", func(p *feedPost, _ *analysisResult) { p.QuoteContext[0].QuoteID = root.ID }},
		{"duplicate quote cycle", func(p *feedPost, _ *analysisResult) { p.QuoteContext = append(p.QuoteContext, p.QuoteContext[0]) }},
		{"future quoted post", func(p *feedPost, _ *analysisResult) { p.QuoteContext[0].PublishedAt = p.PublishedAt.Add(time.Hour) }},
		{"background retirement", func(p *feedPost, r *analysisResult) { r.RelatedIDs = []string{p.SeriesContext[0].ID} }},
		{"invented quote", func(_ *feedPost, r *analysisResult) {
			r.Evidence[0].Quote = "The reset is definitely completed for all plans"
		}},
		{"historical timestamps", func(_ *feedPost, r *analysisResult) { r.ExpiresAt = workerTime(now.Add(time.Hour)) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			post := completion
			post.QuoteContext = append([]feedPost{}, completion.QuoteContext...)
			r := propagatedResult(completion, reply, root)
			test.mutate(&post, &r)
			if validateAnalysis(post, r, now) == nil {
				t.Fatal("invalid self-quote event evidence accepted")
			}
		})
	}
}

type fakeQuoteWorkerFeed struct {
	*fakeWorkerFeed
	completionID string
	target       *feedPost
	quoteErr     error
	quoteCalls   int
}

func (f *fakeQuoteWorkerFeed) quoteContext(_ context.Context, post feedPost) (*feedPost, error) {
	f.quoteCalls++
	if post.ID == f.completionID {
		return f.target, f.quoteErr
	}
	return nil, nil
}

func TestExistingRootGainsSelfQuoteDuringPolicyReplayWithoutRSSFetch(t *testing.T) {
	completion, reply, root, series := propagatedFixture()
	now := completion.PublishedAt.Add(time.Minute)
	queue := collectorQueue{Version: 1, FeedURL: defaultFeedURL, LastFetchedAt: workerTime(now), NextFetchAt: workerTime(now.Add(40 * time.Minute))}
	bareCompletion := seriesPost(completion)
	if err := mergeCollectorFeed(&queue, feedResult{Posts: append(append([]feedPost{}, series...), root, reply, bareCompletion)}, now); err != nil {
		t.Fatal(err)
	}
	for index := range queue.Posts {
		entry := &queue.Posts[index]
		entry.AnalysisVersion, entry.AnalyzedAt = analysisPolicyVersion, workerTime(now)
		entry.Result = &analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
		if entry.Post.ID == reply.ID {
			entry.Post = reply
			entry.Post.SeriesContext = series
			result := day20Result(root, reply)
			entry.Result = &result
		}
		if entry.Post.ID == completion.ID {
			entry.AnalysisVersion = 0 // Existing old-policy exclusion, no quote hint.
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	feed := &fakeQuoteWorkerFeed{fakeWorkerFeed: &fakeWorkerFeed{}, completionID: completion.ID, target: &reply}
	calls := 0
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, post feedPost) (analysisResult, error) {
		calls++
		if post.ID != completion.ID || post.Reply || post.ParentID != "" || len(post.Context) != 0 || post.QuoteID != reply.ID || len(post.QuoteContext) != 2 || !reflect.DeepEqual(post.SeriesContext, series) {
			t.Fatalf("self-quote confused with reply ancestry or missed on cached root: %+v", post)
		}
		return propagatedResult(post, reply, root), nil
	})
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if snapshot := readWorkerSnapshot(t, dir); snapshot.PendingPosts != 0 || len(snapshot.Notices) != 0 {
		t.Fatalf("verified quoted completion left the reset announcement active: %+v", snapshot)
	}
	loaded, err := readCollectorQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	if collectorPostHash(loaded.Posts[len(loaded.Posts)-1].Post) != collectorPostHash(bareCompletion) {
		t.Fatal("quote enrichment changed the authored content hash")
	}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || feed.fetches != 0 || feed.quoteCalls != 1 {
		t.Fatalf("policy replay/cache behavior changed: analysis=%d RSS=%d quote=%d", calls, feed.fetches, feed.quoteCalls)
	}
}

func TestUnresolvedSelfQuoteRemainsPendingUntilVerified(t *testing.T) {
	completion, reply, _, _ := propagatedFixture()
	now := completion.PublishedAt.Add(time.Minute)
	feed := &fakeQuoteWorkerFeed{fakeWorkerFeed: &fakeWorkerFeed{result: feedResult{Posts: []feedPost{seriesPost(completion)}}}, completionID: completion.ID, target: &feedPost{ID: reply.ID}, quoteErr: errors.New("quoted status unavailable")}
	dir := t.TempDir()
	analyzer := fakeWorkerAnalyzer(func(context.Context, feedPost) (analysisResult, error) {
		return analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
	})
	if collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard) == nil {
		t.Fatal("unresolved known self-quote finished as a permanent exclusion")
	}
	loaded, err := readCollectorQueue(filepath.Join(dir, "queue.json"))
	if err != nil || !loaded.Posts[0].ContextPending || !loaded.Posts[0].pending() {
		t.Fatalf("quote retry lost: %+v %v", loaded, err)
	}
	feed.target, feed.quoteErr = &reply, nil
	feed.fakeWorkerFeed.result = feedResult{NotModified: true}
	// This path may classify an ambiguous event uncertain after fetching its
	// verified quote, but must finish instead of retrying the old fetch error.
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
}

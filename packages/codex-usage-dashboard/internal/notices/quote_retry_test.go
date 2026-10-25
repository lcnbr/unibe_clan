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

func TestQuoteDiscoveryFailureRetriesCachedCompletionBeforeRSSFetch(t *testing.T) {
	for _, classification := range []string{"not_reset", "uncertain"} {
		t.Run(classification, func(t *testing.T) {
			completion, reply, root, series := propagatedFixture()
			bareCompletion := seriesPost(completion)
			now := completion.PublishedAt.Add(time.Minute)
			queue := collectorQueue{
				Version: 1, FeedURL: defaultFeedURL,
				LastFetchedAt: workerTime(now), NextFetchAt: workerTime(now.Add(40 * time.Minute)),
			}
			posts := append(append([]feedPost{}, series...), root, reply, bareCompletion)
			if err := mergeCollectorFeed(&queue, feedResult{Posts: posts}, now); err != nil {
				t.Fatal(err)
			}
			completionIndex := -1
			for index := range queue.Posts {
				entry := &queue.Posts[index]
				entry.AnalysisVersion, entry.AnalyzedAt = analysisPolicyVersion, workerTime(now)
				entry.Result = &analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
				switch entry.Post.ID {
				case reply.ID:
					entry.Post = reply
					entry.Post.SeriesContext = series
					result := day20Result(root, reply)
					entry.Result = &result
				case completion.ID:
					completionIndex = index
					entry.Result.Classification = classification
				}
			}
			if completionIndex < 0 {
				t.Fatal("completion missing from fixture")
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "queue.json")
			if err := publishCollector(dir, queue, now, false); err != nil {
				t.Fatal(err)
			}
			if snapshot := readWorkerSnapshot(t, dir); snapshot.PendingPosts != 0 || len(snapshot.Notices) != 1 || snapshot.Notices[0].ID != reply.ID {
				t.Fatalf("fixture must begin with the valid upcoming day 20 notice: %+v", snapshot)
			}
			// Replay a saved exclusion from before quote discovery, with no quote hint.
			queue.Posts[completionIndex].AnalysisVersion = 0
			if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
				t.Fatal(err)
			}
			load := func() collectorQueue {
				t.Helper()
				loaded, err := readCollectorQueue(path)
				if err != nil {
					t.Fatal(err)
				}
				if len(loaded.Posts) != len(posts) || loaded.Posts[completionIndex].Post.ID != completion.ID {
					t.Fatalf("saved completion or its proof disappeared: %+v", loaded)
				}
				return loaded
			}
			if entry := load().Posts[completionIndex]; entry.Post.QuoteID != "" || len(entry.Post.QuoteContext) != 0 || entry.AnalysisVersion != 0 || entry.Result.Classification != classification {
				t.Fatalf("fixture already discovered the quote: %+v", entry)
			}
			feed := &fakeQuoteWorkerFeed{
				fakeWorkerFeed: &fakeWorkerFeed{}, completionID: completion.ID,
				quoteErr: errors.New("quote discovery temporarily unavailable"),
			}
			calls := 0
			completed := propagatedResult(completion, reply, root)
			analyzer := fakeWorkerAnalyzer(func(_ context.Context, post feedPost) (analysisResult, error) {
				calls++
				if snapshot := readWorkerSnapshot(t, dir); snapshot.PendingPosts != 1 || len(snapshot.Notices) != 0 {
					t.Fatalf("notice was not withheld before reanalysis: %+v", snapshot)
				}
				switch calls {
				case 1:
					if !reflect.DeepEqual(post, bareCompletion) {
						t.Fatalf("failed discovery invented quote or reply context: %+v", post)
					}
					return analysisResult{Classification: classification, Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
				case 2:
					if !reflect.DeepEqual(post, completion) {
						t.Fatalf("recovery lost verified quote, root ancestry, or series proof: %+v", post)
					}
					return completed, nil
				default:
					t.Fatalf("finished completion reanalyzed: %d calls", calls)
					return analysisResult{}, nil
				}
			})
			if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err == nil {
				t.Fatal("quote discovery failure cached a permanent exclusion")
			}
			failed := load()
			entry := failed.Posts[completionIndex]
			if !entry.ContextPending || !entry.pending() || entry.Attempts != 1 || entry.AnalysisVersion != analysisPolicyVersion || entry.Result.Classification != classification || !reflect.DeepEqual(entry.Post, bareCompletion) {
				t.Fatalf("failed quote discovery did not persist retryable exclusion: %+v", entry)
			}
			if snapshot := readWorkerSnapshot(t, dir); snapshot.PendingPosts != 1 || len(snapshot.Notices) != 0 {
				t.Fatalf("discovery failure exposed the prior upcoming notice: %+v", snapshot)
			}
			if calls != 1 || feed.quoteCalls != 1 || feed.fetches != 0 || !reflect.DeepEqual(failed.NextFetchAt, queue.NextFetchAt) {
				t.Fatalf("discovery failure ignored saved RSS TTL: analysis=%d quote=%d RSS=%d next=%v", calls, feed.quoteCalls, feed.fetches, failed.NextFetchAt)
			}

			feed.target, feed.quoteErr = &reply, nil
			if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
				t.Fatal(err)
			}
			recovered := load()
			entry = recovered.Posts[completionIndex]
			if entry.ContextPending || entry.pending() || entry.Attempts != 2 || !reflect.DeepEqual(entry.Post, completion) || !reflect.DeepEqual(entry.Result, &completed) {
				t.Fatalf("verified completion was not durably saved with exact event evidence and related IDs: %+v", entry)
			}
			for index, saved := range queue.Posts {
				if index != completionIndex && !reflect.DeepEqual(recovered.Posts[index], saved) {
					t.Fatalf("completion changed the saved announcement or series proof: %+v", recovered.Posts[index])
				}
			}
			if snapshot := readWorkerSnapshot(t, dir); snapshot.Status != "ok" || snapshot.PendingPosts != 0 || len(snapshot.Notices) != 0 {
				t.Fatalf("verified completion did not retire the prior upcoming notice: %+v", snapshot)
			}
			if calls != 2 || feed.quoteCalls != 2 || feed.fetches != 0 {
				t.Fatalf("recovery failed to retry before RSS TTL: analysis=%d quote=%d RSS=%d", calls, feed.quoteCalls, feed.fetches)
			}
			if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(2 * time.Minute) }, io.Discard); err != nil {
				t.Fatal(err)
			}
			if calls != 2 || feed.quoteCalls != 2 || feed.fetches != 0 {
				t.Fatalf("completed result was not reused: analysis=%d quote=%d RSS=%d", calls, feed.quoteCalls, feed.fetches)
			}
		})
	}
}

func TestVerifiedNoQuoteForeignReplyFinishesWithoutRetry(t *testing.T) {
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	post := workerTestPost("2114237083652882932", "Hefty", now)
	post.Reply = true
	feed := &fakeQuoteWorkerFeed{fakeWorkerFeed: &fakeWorkerFeed{
		result: feedResult{Posts: []feedPost{post}}, contextErr: errors.New("foreign parent unavailable"),
	}, completionID: post.ID}
	calls := 0
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, got feedPost) (analysisResult, error) {
		calls++
		if !reflect.DeepEqual(got, post) {
			t.Fatalf("foreign reply acquired unverified context: %+v", got)
		}
		return analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
	})
	dir := t.TempDir()
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
		t.Fatal(err)
	}
	queue, err := readCollectorQueue(filepath.Join(dir, "queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(queue.Posts) != 1 || queue.Posts[0].ContextPending || queue.Posts[0].pending() || queue.Posts[0].Result == nil || queue.Posts[0].Result.Classification != "uncertain" {
		t.Fatalf("verified no-quote foreign reply left permanently pending: %+v", queue)
	}
	if snapshot := readWorkerSnapshot(t, dir); snapshot.Status != "ok" || snapshot.PendingPosts != 0 || snapshot.AnalyzedPosts != 1 || len(snapshot.Notices) != 0 {
		t.Fatalf("uncertain foreign reply did not finish in one pass: %+v", snapshot)
	}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || feed.quoteCalls != 1 || feed.fetches != 1 {
		t.Fatalf("verified no-quote reply retried: analysis=%d quote=%d RSS=%d", calls, feed.quoteCalls, feed.fetches)
	}
}

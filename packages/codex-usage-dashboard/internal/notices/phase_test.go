package notices

import (
	"context"
	"io"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Exact production policy-2 output: future Codex usage was confused with a
// future reset, borrowing the already quoted event's deadline.
func erroneousPropagatedUpcoming(completion, reply, root feedPost) analysisResult {
	return analysisResult{
		Classification: "upcoming_confirmed",
		Summary:        "The Day 20 reset is propagated; Codexing is anticipated tomorrow.",
		Timing:         "By midnight PST", Audience: "Unspecified",
		ExpiresAt: workerTime(time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC)),
		Evidence: []analysisEvidence{
			{PostID: completion.ID, Quote: "It is all propagated. Enjoy some mad codexing tomorrow."},
			{PostID: reply.ID, Quote: reply.Text},
			{PostID: root.ID, Quote: root.Text},
		}, RelatedIDs: []string{},
	}
}

func TestQuoteUpcomingRequiresCurrentResetPromise(t *testing.T) {
	completion, reply, root, _ := propagatedFixture()
	now := completion.PublishedAt.Add(time.Minute)
	wrong := erroneousPropagatedUpcoming(completion, reply, root)
	before := wrong
	if err := validateAnalysis(completion, wrong, now); err == nil {
		t.Fatal("current completion became an upcoming reset through quoted timing/future usage")
	}
	if !reflect.DeepEqual(wrong, before) || excludePastAnnouncement(completion, wrong, now).Classification != "upcoming_confirmed" {
		t.Fatal("phase guard rewrote the model classification instead of rejecting it")
	}
	if err := validateAnalysis(completion, propagatedResult(completion, reply, root), now); err != nil {
		t.Fatalf("correct evidenced completion rejected: %v", err)
	}
	for _, text := range []string{
		"The reset is done. Enjoy Codex tomorrow.",
		"The reset is not done. Enjoy Codex tomorrow.",
		"It is not all propagated. Enjoy Codex tomorrow.",
		"We will not reset Codex tomorrow.",
		"I hope we will reset Codex tomorrow.",
		"If capacity allows, we will reset Codex tomorrow.",
		"We will reset Codex tomorrow unless capacity is exhausted.",
		"We will reset Codex tomorrow provided capacity allows.",
		"No one will reset Codex tomorrow.",
	} {
		post := completion
		post.Text = text
		result := erroneousPropagatedUpcoming(post, reply, root)
		result.Evidence[0].Quote = text
		if validateAnalysis(post, result, now) == nil {
			t.Fatalf("future reset intent invented from %q", text)
		}
	}
}

func TestQuoteFutureResetDistinguishesNegationAndSeparatePromise(t *testing.T) {
	completion, reply, root, _ := propagatedFixture()
	now := completion.PublishedAt.Add(time.Minute)
	for _, text := range []string{
		"It is not all propagated. The reset will land by midnight PST.",
		"It is not done, but we will reset Codex quota tomorrow.",
		"It is all propagated. We will reset Codex quota again tomorrow.",
	} {
		post := completion
		post.Text = text
		result := workerTestUpcoming(post)
		result.Evidence = append(result.Evidence, analysisEvidence{PostID: reply.ID, Quote: reply.Text}, analysisEvidence{PostID: root.ID, Quote: root.Text})
		result.Timing = "Tomorrow"
		result.ExpiresAt = workerTime(post.PublishedAt.Add(24 * time.Hour))
		if text == "It is not all propagated. The reset will land by midnight PST." {
			result.Timing, result.ExpiresAt = "By midnight PST", erroneousPropagatedUpcoming(post, reply, root).ExpiresAt
		}
		if err := validateAnalysis(post, result, now); err != nil {
			t.Fatalf("explicit current future promise rejected: %q: %v", text, err)
		}
	}
	// The actual timing reply remains valid without inventing reset words in
	// the current post: its link is reply ancestry, not an older self-quote.
	reply.SeriesContext = completion.SeriesContext
	if err := validateAnalysis(reply, day20Result(root, reply), now); err != nil {
		t.Fatal(err)
	}
	// Even a separate new reset promise cannot borrow the older quoted time.
	completion.Text = "It is all propagated. We will reset Codex quota again tomorrow."
	newReset := workerTestUpcoming(completion)
	newReset.Timing = "By midnight PST"
	newReset.ExpiresAt = erroneousPropagatedUpcoming(completion, reply, root).ExpiresAt
	if validateAnalysis(completion, newReset, now) == nil {
		t.Fatal("new reset inherited the older quoted deadline")
	}
}

func TestPolicyThreeLoadsVersionTwoPhaseErrorAndReplaysFailClosed(t *testing.T) {
	completion, reply, root, series := propagatedFixture()
	now := completion.PublishedAt.Add(time.Minute)
	wrong := erroneousPropagatedUpcoming(completion, reply, root)
	if validateAnalysisVersion(completion, wrong, now, 2) != nil || analysisPolicyVersion != 3 {
		t.Fatal("policy 2 compatibility or policy 3 replay version missing")
	}
	queue := collectorQueue{Version: 1, FeedURL: defaultFeedURL, LastFetchedAt: workerTime(now), NextFetchAt: workerTime(now.Add(time.Hour))}
	if err := mergeCollectorFeed(&queue, feedResult{Posts: append(append([]feedPost{}, series...), root, reply, completion)}, now); err != nil {
		t.Fatal(err)
	}
	for i := range queue.Posts {
		entry := &queue.Posts[i]
		entry.AnalysisVersion, entry.AnalyzedAt = 2, workerTime(now)
		entry.Result = &analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
		if entry.Post.ID == completion.ID {
			entry.Post, entry.Result = completion, &wrong
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	loaded, err := readCollectorQueue(path)
	if err != nil || collectorSnapshot(loaded, now, false).PendingPosts != len(queue.Posts) {
		t.Fatalf("live v2 analyses were rejected or reused: %v", err)
	}
	feed := &fakeQuoteWorkerFeed{fakeWorkerFeed: &fakeWorkerFeed{}, completionID: completion.ID, target: &reply}
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, post feedPost) (analysisResult, error) {
		if post.ID == completion.ID {
			return wrong, nil
		}
		return analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
	})
	if collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard) == nil {
		t.Fatal("wrong upcoming result published instead of failing closed")
	}
	if snapshot := readWorkerSnapshot(t, dir); snapshot.PendingPosts != 1 || len(snapshot.Notices) != 0 {
		t.Fatalf("phase validation failure did not withhold notices: %+v", snapshot)
	}
	loaded, err = readCollectorQueue(path)
	if err != nil || !loaded.Posts[len(loaded.Posts)-1].pending() || loaded.Posts[len(loaded.Posts)-1].AnalysisVersion != 2 {
		t.Fatalf("phase validation failure was persisted as a finished v3 classification: %v", err)
	}
	analyzer = func(_ context.Context, post feedPost) (analysisResult, error) {
		return propagatedResult(post, reply, root), nil
	}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if feed.fetches != 0 || readWorkerSnapshot(t, dir).PendingPosts != 0 {
		t.Fatal("phase replay did not recover within saved RSS TTL")
	}
}

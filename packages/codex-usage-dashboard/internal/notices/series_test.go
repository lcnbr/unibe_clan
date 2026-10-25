package notices

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func day20Fixture() (feedPost, feedPost, []feedPost) {
	root := workerTestPost("2114200152701575656", "Day 20/ Rest and reset", time.Date(2026, 10, 25, 3, 39, 31, 0, time.UTC))
	reply := workerTestPost("2114200291319124163", "By midnight PST", time.Date(2026, 10, 25, 3, 40, 4, 0, time.UTC))
	reply.Reply, reply.ParentID, reply.Context = true, root.ID, []feedPost{root}
	series := []feedPost{
		workerTestPost("2113770573994299544", "Day 19/ Small updates. Calls connect much faster for dots, changing reasoning in codex & work mid conversation does not invalidate cache anymore and a we've also updated the codex cli.", time.Date(2026, 10, 23, 23, 12, 31, 0, time.UTC)),
		workerTestPost("2113492187770175603", "Day 18/ Decisions API is GA, OpenResponses joined the Linux Foundation, we shipped some performance improvements and Uber is going all-in on codex & work. But yes… that’s a reset!", time.Date(2026, 10, 23, 4, 46, 19, 0, time.UTC)),
	}
	return root, reply, series
}

func day20Result(root, reply feedPost) analysisResult {
	result := workerTestUpcoming(reply)
	result.Timing = "By midnight PST"
	result.ExpiresAt = workerTime(time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC))
	result.Evidence = append(result.Evidence, analysisEvidence{PostID: root.ID, Quote: root.Text})
	return result
}

func TestNumberedResetUsesVerifiedSeriesScopeOnly(t *testing.T) {
	root, reply, series := day20Fixture()
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	result := day20Result(root, reply)
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("reset without verified Codex series accepted")
	}
	reply.SeriesContext = series
	if err := validateAnalysis(reply, result, now); err != nil {
		t.Fatal(err)
	}
	if result.ResetAt != nil || result.Audience != "Audience unspecified" {
		t.Fatal("fixture invents an exact time or audience")
	}
	root.SeriesContext = series
	if validateAnalysis(root, workerTestUpcoming(root), now) == nil {
		t.Fatal("numbered rest/reset alone established an upcoming promise")
	}
	result.Evidence = result.Evidence[:1]
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("unquoted numbered reset root supplied scope")
	}
	for _, text := range []string{"Rest and reset", "Restaurant reset by midnight PST", "I wish for a reset tomorrow", "Resetting my sleep schedule tomorrow"} {
		unrelated := workerTestPost(root.ID, text, root.PublishedAt)
		unrelated.SeriesContext = series
		if validateAnalysis(unrelated, workerTestUpcoming(unrelated), now) == nil {
			t.Fatalf("unrelated nonnumbered post borrowed Codex scope: %q", text)
		}
	}
}

func TestSeriesBackgroundCannotSupplyEventEvidenceOrRetirement(t *testing.T) {
	root, reply, series := day20Fixture()
	reply.SeriesContext = series
	now := reply.PublishedAt.Add(time.Minute)
	result := day20Result(root, reply)
	result.Evidence = append(result.Evidence, analysisEvidence{PostID: series[0].ID, Quote: series[0].Text})
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("series background accepted as current event quotation")
	}
	result = analysisResult{Classification: "cancelled", Evidence: []analysisEvidence{{PostID: reply.ID, Quote: reply.Text}, {PostID: root.ID, Quote: root.Text}}, RelatedIDs: []string{series[0].ID}}
	if validateAnalysis(reply, result, now) == nil {
		t.Fatal("background ID accepted as ancestor retirement link")
	}
	result.RelatedIDs = []string{root.ID}
	if err := validateAnalysis(reply, result, now); err != nil {
		t.Fatal(err)
	}
}

func TestSeriesBackgroundRequiresBoundedVerifiedShape(t *testing.T) {
	_, reply, series := day20Fixture()
	for _, test := range []struct {
		name   string
		mutate func(*feedPost)
	}{
		{"single update", func(p *feedPost) { p.SeriesContext = p.SeriesContext[:1] }},
		{"no Codex", func(p *feedPost) {
			p.SeriesContext[0].Text = "Day 19/ Restaurant updates"
			p.SeriesContext[1].Text = "Day 18/ Restaurant reset"
		}},
		{"future update", func(p *feedPost) { p.SeriesContext[0].PublishedAt = p.PublishedAt.Add(time.Hour) }},
		{"old update", func(p *feedPost) { p.SeriesContext[0].PublishedAt = p.PublishedAt.Add(-8 * 24 * time.Hour) }},
		{"later number", func(p *feedPost) { p.SeriesContext[0].Text = "Day 21/ Codex" }},
		{"same number", func(p *feedPost) { p.SeriesContext[0].Text = "Day 18/ Codex" }},
		{"duplicate ID", func(p *feedPost) { p.SeriesContext[0].ID = p.SeriesContext[1].ID }},
		{"reply background", func(p *feedPost) { p.SeriesContext[0].Reply = true }},
		{"nested ancestry", func(p *feedPost) { p.SeriesContext[0].Context = []feedPost{series[1]} }},
		{"nested background", func(p *feedPost) { p.SeriesContext[0].SeriesContext = []feedPost{series[1]} }},
		{"parent provenance", func(p *feedPost) { p.SeriesContext[0].ParentID = series[1].ID }},
	} {
		t.Run(test.name, func(t *testing.T) {
			post := reply
			post.SeriesContext = append([]feedPost{}, series...)
			test.mutate(&post)
			if validateSeriesContext(post) == nil {
				t.Fatal("invalid series background accepted")
			}
		})
	}
}

func TestCollectorSeriesUsesOnlyActiveAuthoredNumberedUpdates(t *testing.T) {
	root, reply, series := day20Fixture()
	queue := collectorQueue{Posts: []queuedPost{}}
	if err := mergeCollectorFeed(&queue, feedResult{Posts: series}, reply.PublishedAt); err != nil {
		t.Fatal(err)
	}
	if got := collectorSeriesContext(queue, reply); !reflect.DeepEqual(got, series) {
		t.Fatalf("verified background=%+v", got)
	}
	// An older revision explicitly mentioning Codex cannot stand in for the
	// currently observed revision, even if that loses the available scope.
	for _, original := range series {
		changed := original
		changed.Text = "Day " + strings.Fields(original.Text)[1] + " Personal updates"
		if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{changed}}, reply.PublishedAt); err != nil {
			t.Fatal(err)
		}
	}
	if got := collectorSeriesContext(queue, reply); len(got) != 0 {
		t.Fatalf("superseded revision supplied Codex scope: %+v", got)
	}
	// No field supplied through RSS can masquerade as verified background or
	// ancestry. The collector builds both separately.
	root.Context, root.SeriesContext = series, series
	if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{root}}, reply.PublishedAt); err != nil {
		t.Fatal(err)
	}
	stored := queue.Posts[len(queue.Posts)-1].Post
	if len(stored.Context) != 0 || len(stored.SeriesContext) != 0 {
		t.Fatal("feed observation injected context")
	}
}

func TestCollectorSeriesBackgroundIsBounded(t *testing.T) {
	root, reply, series := day20Fixture()
	for day := 17; day >= 15; day-- {
		text := "Day " + strconv.Itoa(day) + "/ Small updates"
		id := "21131622776880704" + strconv.Itoa(day)
		series = append(series, workerTestPost(id, text, root.PublishedAt.Add(-time.Duration(20-day)*24*time.Hour)))
	}
	queue := collectorQueue{}
	if err := mergeCollectorFeed(&queue, feedResult{Posts: series}, reply.PublishedAt); err != nil {
		t.Fatal(err)
	}
	got := collectorSeriesContext(queue, reply)
	if len(got) != maxSeriesPosts || updateNumber(got[0]) != 19 || updateNumber(got[len(got)-1]) != 16 {
		t.Fatalf("background not bounded to latest four updates: %+v", got)
	}
	series[0].Text = "Day 19/ Small updates"
	series[1].Text = "Day 18/ Small updates"
	series[4].Text = "Day 15/ Codex update"
	queue = collectorQueue{}
	if err := mergeCollectorFeed(&queue, feedResult{Posts: series}, reply.PublishedAt); err != nil {
		t.Fatal(err)
	}
	got = collectorSeriesContext(queue, reply)
	if len(got) != maxSeriesPosts || updateNumber(got[len(got)-1]) != 15 || validateSeriesContext(feedPost{ID: reply.ID, Context: reply.Context, SeriesContext: got}) != nil {
		t.Fatalf("four shorthand updates hid the older verified Codex anchor: %+v", got)
	}
}

func TestSeriesResetAcceptsAuthoredFutureConfirmations(t *testing.T) {
	root, reply, series := day20Fixture()
	now := reply.PublishedAt.Add(time.Hour)
	for _, text := range []string{"Landing at 11pm PST", "In two hours", "Later today"} {
		t.Run(text, func(t *testing.T) {
			post := reply
			post.Text, post.SeriesContext = text, series
			result := workerTestUpcoming(post)
			result.Timing = text
			result.Evidence = append(result.Evidence, analysisEvidence{PostID: root.ID, Quote: root.Text})
			if text == "Landing at 11pm PST" {
				result.ResetAt = workerTime(time.Date(2026, 10, 25, 7, 0, 0, 0, time.UTC))
				result.ExpiresAt = result.ResetAt
			}
			if err := validateAnalysis(post, result, now); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNumberedNonResetClassificationsStayExcludedWithSeriesBackground(t *testing.T) {
	root, _, series := day20Fixture()
	now := root.PublishedAt.Add(time.Minute)
	for _, text := range []string{
		"Day 20/ I will reset my router tonight.",
		"Day 20/ Restaurant reset tomorrow: restock the kitchen.",
		"Day 20/ Resetting Codex? Just kidding, no reset promised.",
		"Day 20/ I wish we could reset limits tomorrow.",
		"Day 20/ Please reset our limits tomorrow!",
		"Day 20/ We will reset API-only limits tomorrow; Codex is unchanged.",
		"Day 20/ We will reset ChatGPT limits tomorrow; Codex is unchanged.",
	} {
		t.Run(text, func(t *testing.T) {
			post := root
			post.Text = text
			feed := &fakeWorkerFeed{result: feedResult{Posts: append(append([]feedPost{}, series...), post)}}
			analyzer := fakeWorkerAnalyzer(func(_ context.Context, input feedPost) (analysisResult, error) {
				if input.ID == post.ID && (len(input.SeriesContext) != 2 || validateSeriesContext(input) != nil) {
					t.Fatal("numbered negative did not exercise verified series input")
				}
				// These fake model exclusions test the collector path with the
				// relaxed scope input. Semantic classification is tested live
				// separately; numbering must never override a model exclusion.
				return analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
			})
			dir := t.TempDir()
			if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
				t.Fatal(err)
			}
			if snapshot := readWorkerSnapshot(t, dir); len(snapshot.Notices) != 0 || snapshot.PendingPosts != 0 {
				t.Fatalf("numbered negative published or retried: %+v", snapshot)
			}
		})
	}
}

func TestPersistedSeriesRequiresKnownQueueRevisionAndSurvivesPruning(t *testing.T) {
	_, reply, series := day20Fixture()
	now := reply.PublishedAt.Add(time.Hour)
	queue := collectorQueue{Version: 1, Posts: []queuedPost{}}
	posts := append(append([]feedPost{}, series...), reply)
	if err := mergeCollectorFeed(&queue, feedResult{Posts: posts}, now); err != nil {
		t.Fatal(err)
	}
	queue.Posts[2].Post = reply
	queue.Posts[2].Post.SeriesContext = series
	queue.Posts[2].SeenAt = now.Add(2 * 24 * time.Hour)
	// A background revision can be superseded after the input was saved.
	// Its original authored hash must still be known, while the current
	// revision remains selected for future background collection.
	changed := series[0]
	changed.Text = "Day 19/ Revised Codex update"
	if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{changed}}, now); err != nil {
		t.Fatal(err)
	}
	unrelated := workerTestPost("2112712984644784534", "Unrelated historical post", now.Add(-time.Hour))
	if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{unrelated}}, now); err != nil {
		t.Fatal(err)
	}
	for i := range queue.Posts {
		entry := &queue.Posts[i]
		entry.Result = &analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
		entry.AnalyzedAt = workerTime(entry.SeenAt)
		entry.AnalysisVersion = analysisPolicyVersion
	}
	// Expired, unversioned completed history still follows the old retention
	// window; a policy upgrade must not resurrect it as pending work.
	queue.Posts[len(queue.Posts)-1].AnalysisVersion = 0
	path := filepath.Join(t.TempDir(), "queue.json")
	for _, mutate := range []func(*feedPost){
		func(p *feedPost) { p.Text += " invented background" },
		func(p *feedPost) { p.PublishedAt = p.PublishedAt.Add(time.Second) },
		func(p *feedPost) { p.ID = "2113770573994299545" },
	} {
		original := queue.Posts[2].Post.SeriesContext[0]
		mutate(&queue.Posts[2].Post.SeriesContext[0])
		if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
			t.Fatal(err)
		}
		if _, err := readCollectorQueue(path); err == nil {
			t.Fatal("shape-valid but unobserved background trusted")
		}
		queue.Posts[2].Post.SeriesContext[0] = original
	}
	pruneCollectorQueue(&queue, now.Add(31*24*time.Hour))
	if len(queue.Posts) != 4 || queue.ActiveHashes[changed.ID] != collectorPostHash(changed) {
		t.Fatalf("source revision or selected revision pruned: %+v", queue)
	}
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readCollectorQueue(path); err != nil {
		t.Fatalf("background provenance lost during pruning: %v", err)
	}
}

func TestCollectorDay20ThreadAndPolicyUpgrade(t *testing.T) {
	root, reply, series := day20Fixture()
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	queue := collectorQueue{Version: 1, FeedURL: defaultFeedURL, LastFetchedAt: workerTime(now), NextFetchAt: workerTime(now.Add(40 * time.Minute)), Posts: []queuedPost{}}
	posts := append(append([]feedPost{}, series...), root, reply)
	if err := mergeCollectorFeed(&queue, feedResult{Posts: posts}, now); err != nil {
		t.Fatal(err)
	}
	for i := range queue.Posts {
		entry := &queue.Posts[i]
		classification := "not_reset"
		if entry.Post.ID == reply.ID {
			entry.Post = reply
			classification = "uncertain"
		}
		entry.Result = &analysisResult{Classification: classification, Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
		entry.AnalyzedAt = workerTime(now.Add(-time.Hour))
		entry.Attempts = 1
	}
	path := filepath.Join(dir, "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if loaded, err := readCollectorQueue(path); err != nil || collectorSnapshot(loaded, now, false).PendingPosts != len(posts) {
		t.Fatalf("legacy exclusions were not pending: %v", err)
	}
	feed := &fakeWorkerFeed{contexts: []feedPost{root}}
	calls := map[string]int{}
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, p feedPost) (analysisResult, error) {
		calls[p.ID]++
		// The old results are durable but publicly withheld before any call.
		if len(readWorkerSnapshot(t, dir).Notices) != 0 {
			t.Fatal("old results published during policy replay")
		}
		if p.ID == reply.ID {
			if !reflect.DeepEqual(p.SeriesContext, series) || len(p.Context) != 1 || p.Context[0].ID != root.ID {
				t.Fatalf("series and ancestry were not separate: %+v", p)
			}
			return day20Result(root, p), nil
		}
		return analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
	})
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
		t.Fatal(err)
	}
	snapshot := readWorkerSnapshot(t, dir)
	if snapshot.PendingPosts != 0 || snapshot.AnalyzedPosts != len(posts) || len(snapshot.Notices) != 1 {
		t.Fatalf("policy replay failed: %+v", snapshot)
	}
	notice := snapshot.Notices[0]
	if notice.ID != reply.ID || notice.ResetAt != nil || notice.Audience != "Audience unspecified" || len(notice.Sources) != 2 || !notice.ExpiresAt.Equal(*day20Result(root, reply).ExpiresAt) {
		t.Fatalf("invalid Day 20 notice: %+v", notice)
	}
	for _, source := range notice.Sources {
		if source.URL != "https://xxcancel.com/thsottiaux/status/"+source.ID {
			t.Fatal("source link was not XXCancel")
		}
	}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if feed.fetches != 0 {
		t.Fatal("policy upgrade ignored feed TTL")
	}
	for _, p := range posts {
		if calls[p.ID] != 1 {
			t.Fatalf("unchanged post did not reuse new policy result: %+v", calls)
		}
	}
	loaded, err := readCollectorQueue(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range loaded.Posts {
		if entry.AnalysisVersion != analysisPolicyVersion || entry.pending() {
			t.Fatal("new policy result not durable")
		}
		if entry.Post.ID != reply.ID && len(entry.Post.SeriesContext) != 0 {
			t.Fatal("ordinary updates retained unnecessary background dependencies")
		}
	}
	if len(collectorSnapshot(loaded, time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC), false).Notices) != 0 {
		t.Fatal("deadline remained visible at expiry")
	}
}

func TestPolicyReplayFailureKeepsDurablePendingWork(t *testing.T) {
	now := time.Date(2026, 10, 25, 6, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	post := workerTestPost("2114200152701575656", "A harmless authored post", now.Add(-time.Minute))
	oldResult := analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
	queue := collectorQueue{Version: 1, FeedURL: defaultFeedURL, NextFetchAt: workerTime(now.Add(time.Hour)), LastFetchedAt: workerTime(now), Posts: []queuedPost{{Post: post, Hash: collectorPostHash(post), SeenAt: now, Attempts: 3, AnalyzedAt: workerTime(now), Result: &oldResult}}}
	path := filepath.Join(dir, "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	failed := fakeWorkerAnalyzer(func(context.Context, feedPost) (analysisResult, error) {
		return analysisResult{}, errors.New("temporary inference failure")
	})
	if collectOnce(context.Background(), workerOptions(dir, 1), &fakeWorkerFeed{}, failed, func() time.Time { return now }, io.Discard) == nil {
		t.Fatal("replay failure disappeared")
	}
	loaded, err := readCollectorQueue(path)
	if err != nil || !loaded.Posts[0].pending() || loaded.Posts[0].Attempts != 4 {
		t.Fatalf("replay pending/attempts lost: %+v %v", loaded, err)
	}
	loaded.Posts[0].AnalysisVersion = analysisPolicyVersion + 1
	if err := writeWorkerJSON(path, loaded, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readCollectorQueue(path); err == nil {
		t.Fatal("unknown future analysis version accepted")
	}
}

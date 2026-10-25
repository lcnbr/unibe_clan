package notices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type fakeWorkerFeed struct {
	result     feedResult
	err        error
	fetches    int
	contexts   []feedPost
	contextErr error
}

func (f *fakeWorkerFeed) fetch(context.Context, string, string) (feedResult, error) {
	f.fetches++
	return f.result, f.err
}
func (f *fakeWorkerFeed) context(context.Context, feedPost) ([]feedPost, error) {
	return f.contexts, f.contextErr
}

type fakeWorkerAnalyzer func(context.Context, feedPost) (analysisResult, error)

func (f fakeWorkerAnalyzer) analyze(ctx context.Context, p feedPost) (analysisResult, error) {
	return f(ctx, p)
}

func readWorkerSnapshot(t *testing.T, dir string) Snapshot {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "notices.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot Snapshot
	if err := decodeWorkerJSON(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func workerOptions(dir string, max int) collectorOptions {
	return collectorOptions{stateDir: dir, feedURL: defaultFeedURL, maxPosts: max}
}

func TestCollectorPersistsEveryPostBeforeInferenceAndRetries(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	old := workerTestPost("2113838156193894440", "Fun game", now.Add(-time.Hour))
	newer := workerTestPost("2113838156193894447", "We will reset Codex quota tomorrow.", now)
	feed := &fakeWorkerFeed{result: feedResult{Posts: []feedPost{newer, old}, TTL: 40 * time.Minute, ETag: "v1"}}
	var seen []string
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, p feedPost) (analysisResult, error) {
		q, err := readCollectorQueue(filepath.Join(dir, "queue.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(q.Posts) != 2 || q.Posts[0].Result != nil {
			t.Fatal("all posts were not durable before inference")
		}
		seen = append(seen, p.ID)
		return analysisResult{}, errors.New("temporary private upstream failure")
	})
	if collectOnce(context.Background(), workerOptions(dir, 1), feed, analyzer, func() time.Time { return now }, io.Discard) == nil {
		t.Fatal("missing inference error")
	}
	if !reflect.DeepEqual(seen, []string{old.ID}) {
		t.Fatalf("oldest non-keyword post not analyzed: %v", seen)
	}
	s := readWorkerSnapshot(t, dir)
	if s.PendingPosts != 2 || s.Status != "unavailable" || len(s.Notices) != 0 {
		t.Fatalf("bad failure state %+v", s)
	}
	analyzer = func(_ context.Context, p feedPost) (analysisResult, error) {
		seen = append(seen, p.ID)
		if p.ID == old.ID {
			return analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
		}
		return workerTestUpcoming(p), nil
	}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if feed.fetches != 1 {
		t.Fatal("RSS TTL ignored")
	}
	s = readWorkerSnapshot(t, dir)
	if s.PendingPosts != 0 || s.AnalyzedPosts != 2 || s.Status != "ok" || len(s.Notices) != 1 {
		t.Fatalf("bad recovered state %+v", s)
	}
	if s.Notices[0].Sources[0].URL != "https://xxcancel.com/thsottiaux/status/"+newer.ID {
		t.Fatal("non-deterministic source URL")
	}
	for name, mode := range map[string]os.FileMode{"queue.json": 0600, "notices.json": 0640} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s permissions %v %v", name, info, err)
		}
	}
}

func TestCollectorNewerCorrectionInspectedBeforePublishing(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	announcement := workerTestPost("2113838156193894440", "We will reset Codex quota tomorrow.", now.Add(-time.Hour))
	correction := workerTestPost("2113838156193894447", "That Codex reset is cancelled.", now)
	correction.Reply = true
	feed := &fakeWorkerFeed{result: feedResult{Posts: []feedPost{correction, announcement}}, contexts: []feedPost{announcement}}
	calls := 0
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, p feedPost) (analysisResult, error) {
		calls++
		s := readWorkerSnapshot(t, dir)
		if len(s.Notices) != 0 {
			t.Fatal("upcoming announcement published before newer post examined")
		}
		if p.ID == announcement.ID {
			return workerTestUpcoming(p), nil
		}
		return analysisResult{Classification: "cancelled", Evidence: []analysisEvidence{{PostID: p.ID, Quote: p.Text}, {PostID: announcement.ID, Quote: announcement.Text}}, RelatedIDs: []string{announcement.ID}}, nil
	})
	if err := collectOnce(context.Background(), workerOptions(dir, 1), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if s := readWorkerSnapshot(t, dir); s.PendingPosts != 1 || len(s.Notices) != 0 {
		t.Fatalf("batch boundary leaked announcement: %+v", s)
	}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(readWorkerSnapshot(t, dir).Notices) != 0 {
		t.Fatal("correction failed")
	}
}

func TestCollectorCancellationOnlyRetiresRelatedNoticeAndExpires(t *testing.T) {
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	first := workerTestPost("2113838156193894440", "We will reset Codex quota tomorrow for Pro.", now.Add(-time.Hour))
	second := workerTestPost("2113838156193894441", "We will reset Codex quota tomorrow for Teams.", now.Add(-30*time.Minute))
	correction := workerTestPost("2113838156193894447", "That Codex reset is completed.", now)
	correction.Context = []feedPost{first}
	queue := collectorQueue{Version: 1, LastFetchedAt: workerTime(now), Posts: []queuedPost{}}
	for _, p := range []feedPost{first, second, correction} {
		r := workerTestUpcoming(p)
		if p.ID == correction.ID {
			r = analysisResult{Classification: "completed", Evidence: []analysisEvidence{{PostID: p.ID, Quote: p.Text}, {PostID: first.ID, Quote: first.Text}}, RelatedIDs: []string{first.ID}}
		}
		queue.Posts = append(queue.Posts, queuedPost{Post: p, Result: &r, AnalysisVersion: analysisPolicyVersion})
	}
	s := collectorSnapshot(queue, now, false)
	if len(s.Notices) != 1 || s.Notices[0].ID != second.ID {
		t.Fatalf("unrelated notice retired: %+v", s)
	}
	if len(collectorSnapshot(queue, now.Add(73*time.Hour), false).Notices) != 0 {
		t.Fatal("expired notice retained")
	}
}

func TestCollectorCorruptQueueUntouchedAndCapacityPreservesPending(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.json")
	original := []byte(`{"version":1,"posts":broken}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	feed := &fakeWorkerFeed{}
	if collectOnce(context.Background(), workerOptions(dir, 1), feed, nil, time.Now, io.Discard) == nil {
		t.Fatal("corrupt queue accepted")
	}
	data, _ := os.ReadFile(path)
	if string(data) != string(original) || feed.fetches != 0 {
		t.Fatal("corrupt durable queue overwritten")
	}
	now := time.Now().UTC()
	queue := collectorQueue{Version: 1, Posts: []queuedPost{}}
	for i := 0; i < maxQueuePosts; i++ {
		p := workerTestPost(fmt.Sprintf("211383815619%07d", i), "A post", now.Add(-31*24*time.Hour))
		queue.Posts = append(queue.Posts, queuedPost{Post: p, SeenAt: p.PublishedAt, Hash: collectorPostHash(p)})
	}
	pruneCollectorQueue(&queue, now)
	if len(queue.Posts) != maxQueuePosts {
		t.Fatal("old pending work pruned")
	}
	if mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{workerTestPost("2113838156193894999", "new", now)}}, now) == nil || len(queue.Posts) != maxQueuePosts {
		t.Fatal("capacity silently lost pending work")
	}
}

func TestCollectorDedupContentChangesAndMissingReplyContext(t *testing.T) {
	now := time.Now().UTC()
	post := workerTestPost("2113838156193894447", "Tomorrow", now)
	post.Reply = true
	queue := collectorQueue{Posts: []queuedPost{}}
	if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post, post}}, now); err != nil {
		t.Fatal(err)
	}
	if len(queue.Posts) != 1 {
		t.Fatal("ID/content duplicate queued twice")
	}
	post.Text = "Tomorrow!"
	_ = mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post}}, now)
	if len(queue.Posts) != 2 {
		t.Fatal("edited post not queued")
	}
	dir := t.TempDir()
	feed := &fakeWorkerFeed{result: feedResult{Posts: []feedPost{post}}, contextErr: errors.New("context unavailable")}
	called := false
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, p feedPost) (analysisResult, error) {
		called = true
		return analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
	})
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if s := readWorkerSnapshot(t, dir); !called || s.PendingPosts != 0 || s.AnalyzedPosts != 1 || len(s.Notices) != 0 {
		t.Fatal("uncertain reply must be analyzed and excluded from announcements")
	}
}

func TestUncertainForeignReplyDoesNotBlockSupportedAnnouncement(t *testing.T) {
	now := time.Now().UTC()
	announcement := workerTestPost("2113838156193894440", "We will reset Codex quota tomorrow for Pro users.", now.Add(-time.Hour))
	reply := workerTestPost("2113838156193894447", "Hefty", now)
	reply.Reply = true
	feed := &fakeWorkerFeed{result: feedResult{Posts: []feedPost{announcement, reply}}, contextErr: errors.New("same-author ancestors unavailable")}
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, post feedPost) (analysisResult, error) {
		if post.ID == announcement.ID {
			return workerTestUpcoming(post), nil
		}
		return analysisResult{Classification: "uncertain", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}, nil
	})
	dir := t.TempDir()
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if snapshot := readWorkerSnapshot(t, dir); snapshot.PendingPosts != 0 || snapshot.AnalyzedPosts != 2 || len(snapshot.Notices) != 1 || snapshot.Notices[0].ID != announcement.ID {
		t.Fatalf("uncertain foreign-parent reply blocked a supported announcement: %+v", snapshot)
	}
}

func TestRunCollectorFlags(t *testing.T) {
	for _, args := range [][]string{{"--state-dir", "relative"}, {"--codex-bin", "relative"}, {"--state-dir", "/tmp/state", "--codex-bin", "/bin/codex", "--max-posts", "0"}, {"--state-dir", "/tmp/state", "--codex-bin", "/bin/codex", "--feed-url", "http://127.0.0.1/rss"}} {
		if RunCollector(context.Background(), args, io.Discard, io.Discard) == nil {
			data, _ := json.Marshal(args)
			t.Fatalf("invalid flags accepted %s", data)
		}
	}
	if err := RunCollector(context.Background(), []string{"--help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorRetryFairnessDoesNotStarveNewerPosts(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	var posts []feedPost
	for index := 0; index < 13; index++ {
		posts = append(posts, workerTestPost(fmt.Sprintf("211383815619%07d", index), "ordinary post", now.Add(time.Duration(index-13)*time.Minute)))
	}
	feed := &fakeWorkerFeed{result: feedResult{Posts: posts}}
	seen := map[string]int{}
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, p feedPost) (analysisResult, error) {
		seen[p.ID]++
		return analysisResult{}, errors.New("persistent inference failure")
	})
	for run := 0; run < 2; run++ {
		_ = collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Duration(run) * time.Minute) }, io.Discard)
	}
	if seen[posts[12].ID] != 1 {
		t.Fatalf("newer post starved behind failed oldest batch: %+v", seen)
	}
	if len(seen) != 13 {
		t.Fatal("not every authored post received inference")
	}
}

func TestCollectorObservedHashReversionSelectsCurrentContent(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	a := workerTestPost("2113838156193894447", "The Codex reset is cancelled.", now)
	b := a
	b.Text = "We will reset Codex quota tomorrow."
	queue := collectorQueue{Version: 1, LastFetchedAt: workerTime(now), Posts: []queuedPost{}}
	for _, post := range []feedPost{a, b, a} {
		if err := mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{post}}, now); err != nil {
			t.Fatal(err)
		}
		for index := range queue.Posts {
			entry := &queue.Posts[index]
			if entry.Result != nil {
				continue
			}
			result := workerTestUpcoming(entry.Post)
			if entry.Post.Text == a.Text {
				result = analysisResult{Classification: "cancelled", Evidence: []analysisEvidence{{PostID: a.ID, Quote: a.Text}}, RelatedIDs: []string{}}
			}
			entry.Result = &result
			entry.AnalysisVersion = analysisPolicyVersion
			entry.AnalyzedAt = workerTime(now)
		}
		if err := writeWorkerJSON(filepath.Join(dir, "queue.json"), queue, 0600, maxQueueBytes); err != nil {
			t.Fatal(err)
		}
		var err error
		queue, err = readCollectorQueue(filepath.Join(dir, "queue.json"))
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(queue.Posts) != 2 || queue.ActiveHashes[a.ID] != collectorPostHash(a) {
		t.Fatal("hash reversion not durably selected")
	}
	if s := collectorSnapshot(queue, now, false); len(s.Notices) != 0 {
		t.Fatalf("cancelled A reverted to old upcoming B: %+v", s)
	}
}

func TestCollectorPruningPreservesCurrentRevisionOfPendingID(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-31 * 24 * time.Hour)
	a := workerTestPost("2113838156193894447", "earlier unclassified content", old)
	b := a
	b.Text = "ordinary latest content"
	r := analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
	queue := collectorQueue{Version: 1, ActiveHashes: map[string]string{a.ID: collectorPostHash(b)}, Posts: []queuedPost{
		{Post: a, Hash: collectorPostHash(a), SeenAt: old},
		{Post: b, Hash: collectorPostHash(b), SeenAt: old, Result: &r, AnalyzedAt: workerTime(old), AnalysisVersion: analysisPolicyVersion},
	}}
	pruneCollectorQueue(&queue, now)
	if len(queue.Posts) != 2 {
		t.Fatal("current revision dropped while an earlier revision remains pending")
	}
	path := filepath.Join(t.TempDir(), "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readCollectorQueue(path); err != nil {
		t.Fatalf("pruning made queue unreadable: %v", err)
	}
}

func TestCollectorPruningPreservesOldReobservedCurrentRevision(t *testing.T) {
	now := time.Now().UTC()
	a := workerTestPost("2113838156193894447", "The Codex reset was cancelled.", now.Add(-31*24*time.Hour))
	b := a
	b.Text = "An older alternate revision"
	r := analysisResult{Classification: "not_reset", Evidence: []analysisEvidence{}, RelatedIDs: []string{}}
	queue := collectorQueue{Version: 1, Posts: []queuedPost{}, LastFetchedAt: workerTime(now)}
	_ = mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{a}}, now.Add(-31*24*time.Hour))
	_ = mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{b}}, now.Add(-29*24*time.Hour))
	_ = mergeCollectorFeed(&queue, feedResult{Posts: []feedPost{a}}, now.Add(-2*24*time.Hour))
	for index := range queue.Posts {
		queue.Posts[index].Result = &r
		queue.Posts[index].AnalysisVersion = analysisPolicyVersion
		queue.Posts[index].AnalyzedAt = workerTime(now)
	}
	pruneCollectorQueue(&queue, now)
	if len(queue.Posts) != 2 || queue.ActiveHashes[a.ID] != collectorPostHash(a) {
		t.Fatal("old reobserved current revision pruned while B survives")
	}
	path := filepath.Join(t.TempDir(), "queue.json")
	if err := writeWorkerJSON(path, queue, 0600, maxQueueBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := readCollectorQueue(path); err != nil {
		t.Fatalf("A -> B -> A pruning made queue unreadable: %v", err)
	}
}

func TestCollectorFailedCorrectionContextRetriesUntilLinked(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	root := workerTestPost("2113838156193894440", "We will reset Codex quota tomorrow.", now.Add(-time.Hour))
	correction := workerTestPost("2113838156193894447", "That Codex reset is cancelled.", now)
	correction.Reply = true
	feed := &fakeWorkerFeed{result: feedResult{Posts: []feedPost{root, correction}}, contextErr: errors.New("temporary context failure")}
	analyzer := fakeWorkerAnalyzer(func(_ context.Context, p feedPost) (analysisResult, error) {
		if p.ID == root.ID {
			return workerTestUpcoming(p), nil
		}
		r := analysisResult{Classification: "cancelled", Evidence: []analysisEvidence{{PostID: p.ID, Quote: p.Text}}, RelatedIDs: []string{}}
		if len(p.Context) > 0 {
			r.Evidence = append(r.Evidence, analysisEvidence{PostID: root.ID, Quote: root.Text})
			r.RelatedIDs = []string{root.ID}
		}
		return r, nil
	})
	if collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now }, io.Discard) == nil {
		t.Fatal("missing correction context was not pending")
	}
	q, err := readCollectorQueue(filepath.Join(dir, "queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !q.Posts[1].ContextPending || len(readWorkerSnapshot(t, dir).Notices) != 0 {
		t.Fatal("unlinked cancellation allowed stale banner")
	}
	feed.contextErr = nil
	feed.contexts = []feedPost{root}
	if err := collectOnce(context.Background(), workerOptions(dir, 12), feed, analyzer, func() time.Time { return now.Add(time.Minute) }, io.Discard); err != nil {
		t.Fatal(err)
	}
	if s := readWorkerSnapshot(t, dir); s.PendingPosts != 0 || len(s.Notices) != 0 {
		t.Fatalf("recovered correction not applied: %+v", s)
	}
}

func TestCollectorRetiresAncestorOnlySeenInVerifiedContext(t *testing.T) {
	now := time.Now().UTC()
	root := workerTestPost("2113838156193894440", "We will reset Codex quota tomorrow.", now.Add(-time.Hour))
	announcement := workerTestPost("2113838156193894441", "Tomorrow for Pro users.", now.Add(-30*time.Minute))
	announcement.Context = []feedPost{root}
	correction := workerTestPost("2113838156193894447", "That Codex reset is completed.", now)
	correction.Context = []feedPost{root}
	upcoming := workerTestUpcoming(announcement)
	upcoming.Evidence = append(upcoming.Evidence, analysisEvidence{PostID: root.ID, Quote: root.Text})
	completed := analysisResult{Classification: "completed", Evidence: []analysisEvidence{{PostID: correction.ID, Quote: correction.Text}, {PostID: root.ID, Quote: root.Text}}, RelatedIDs: []string{root.ID}}
	queue := collectorQueue{Version: 1, LastFetchedAt: workerTime(now), Posts: []queuedPost{{Post: announcement, Result: &upcoming, AnalysisVersion: analysisPolicyVersion}, {Post: correction, Result: &completed, AnalysisVersion: analysisPolicyVersion}}}
	if s := collectorSnapshot(queue, now, false); len(s.Notices) != 0 {
		t.Fatalf("context-only ancestor remained active: %+v", s)
	}
}

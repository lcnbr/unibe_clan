package notices

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

const maxQueuePosts = 2000
const maxQueueBytes = 32 << 20

// Increment when classifier inputs, policy or validation meaning changes.
const analysisPolicyVersion = 3

type collectorOptions struct {
	stateDir        string
	codexBin        string
	feedURL         string
	analysisTimeout time.Duration
	maxPosts        int
}

type queuedPost struct {
	Post            feedPost        `json:"post"`
	Hash            string          `json:"hash"`
	SeenAt          time.Time       `json:"seenAt"`
	Attempts        int             `json:"attempts"`
	AnalyzedAt      *time.Time      `json:"analyzedAt,omitempty"`
	Result          *analysisResult `json:"result,omitempty"`
	ContextPending  bool            `json:"contextPending,omitempty"`
	AnalysisVersion int             `json:"analysisVersion,omitempty"`
	// RevisionOnly retains authored provenance after the analysis retention
	// window, without retaining the expired analysis's own dependencies.
	RevisionOnly bool `json:"revisionOnly,omitempty"`
}

func (entry queuedPost) pending() bool {
	return !entry.RevisionOnly && (entry.Result == nil || entry.ContextPending || entry.AnalysisVersion != analysisPolicyVersion)
}

type collectorQueue struct {
	Version        int               `json:"version"`
	FeedURL        string            `json:"feedUrl"`
	ETag           string            `json:"etag,omitempty"`
	LastModified   string            `json:"lastModified,omitempty"`
	NextFetchAt    *time.Time        `json:"nextFetchAt,omitempty"`
	LastFetchedAt  *time.Time        `json:"lastFetchedAt,omitempty"`
	LastAnalyzedAt *time.Time        `json:"lastAnalyzedAt,omitempty"`
	LatestPostAt   *time.Time        `json:"latestPostAt,omitempty"`
	CoverageSince  *time.Time        `json:"coverageSince,omitempty"`
	ActiveHashes   map[string]string `json:"activeHashes,omitempty"`
	Posts          []queuedPost      `json:"posts"`
}

type collectorFeed interface {
	fetch(context.Context, string, string) (feedResult, error)
	context(context.Context, feedPost) ([]feedPost, error)
}

type collectorQuoteFeed interface {
	quoteContext(context.Context, feedPost) (*feedPost, error)
}

// RunCollector performs one bounded collection/analysis pass. A timer may invoke
// it repeatedly: queue.json is the durable source of truth, not process memory.
func RunCollector(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	opts := collectorOptions{}
	flags := flag.NewFlagSet("reset-notice-collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.stateDir, "state-dir", "/var/lib/codex-reset-notices", "absolute durable state directory")
	flags.StringVar(&opts.codexBin, "codex-bin", "", "absolute path to the pinned authenticated Codex CLI")
	flags.StringVar(&opts.feedURL, "feed-url", defaultFeedURL, "allowlisted public authored RSS feed")
	flags.DurationVar(&opts.analysisTimeout, "analysis-timeout", 90*time.Second, "deadline per Luna classification")
	flags.IntVar(&opts.maxPosts, "max-posts", 12, "maximum queued posts analyzed per invocation")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errors.New("invalid reset notice collector arguments")
	}
	if flags.NArg() != 0 || !filepath.IsAbs(opts.stateDir) || !filepath.IsAbs(opts.codexBin) || opts.analysisTimeout <= 0 || opts.analysisTimeout > 5*time.Minute || opts.maxPosts < 1 || opts.maxPosts > 200 {
		return errors.New("collector requires absolute state/CLI paths, timeout 0..5m and max-posts 1..200")
	}
	feed, err := newFeedClient(opts.feedURL)
	if err != nil {
		return errors.New("invalid or disallowed reset notice feed URL")
	}
	return collectOnce(ctx, opts, feed, lunaAnalyzer{bin: opts.codexBin, timeout: opts.analysisTimeout}, func() time.Time { return time.Now().UTC() }, stdout)
}

func collectOnce(ctx context.Context, opts collectorOptions, feed collectorFeed, analyzer postAnalyzer, clock func() time.Time, stdout io.Writer) error {
	if err := os.MkdirAll(opts.stateDir, 0750); err != nil {
		return errors.New("collector state directory unavailable")
	}
	info, err := os.Lstat(opts.stateDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("collector state directory invalid")
	}
	lock, err := os.OpenFile(filepath.Join(opts.stateDir, ".collector.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return errors.New("collector lock unavailable")
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("reset notice collector already running")
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	queuePath := filepath.Join(opts.stateDir, "queue.json")
	queue, err := readCollectorQueue(queuePath)
	if err != nil {
		return err
	} // Never overwrite a corrupt queue or silently lose pending work.
	now := clock().UTC()
	pruneCollectorQueue(&queue, now)
	if queue.FeedURL != opts.feedURL {
		queue.FeedURL, queue.ETag, queue.LastModified, queue.NextFetchAt = opts.feedURL, "", "", nil
	}
	fetchFailed := false
	if queue.NextFetchAt == nil || !now.Before(*queue.NextFetchAt) {
		result, fetchErr := feed.fetch(ctx, queue.ETag, queue.LastModified)
		if fetchErr != nil {
			fetchFailed = true
		} else if err := mergeCollectorFeed(&queue, result, now); err != nil {
			// No fetch watermark is advanced when capacity is exhausted. The next
			// run retries the same feed; pending entries are never evicted.
			fetchFailed = true
		} else {
			queue.LastFetchedAt = workerTime(now)
			ttl := result.TTL
			if ttl <= 0 {
				ttl = 40 * time.Minute
			}
			if ttl > time.Hour {
				ttl = time.Hour
			}
			queue.NextFetchAt = workerTime(now.Add(ttl))
			if result.ETag != "" {
				queue.ETag = result.ETag
			}
			if result.LastModified != "" {
				queue.LastModified = result.LastModified
			}
		}
	}
	// This write MUST precede context requests and all inference. Even a killed
	// worker leaves every newly seen authored post ready for the next invocation.
	if err := writeWorkerJSON(queuePath, queue, 0600, maxQueueBytes); err != nil {
		return err
	}
	// Publish pending immediately, before a long classifier invocation; do not
	// leave an earlier banner on disk while newer corrections are unexamined.
	if err := publishCollector(opts.stateDir, queue, now, fetchFailed); err != nil {
		return err
	}
	indices := make([]int, 0, len(queue.Posts))
	for index, entry := range queue.Posts {
		if entry.pending() {
			indices = append(indices, index)
		}
	}
	sort.SliceStable(indices, func(i, j int) bool {
		a, b := queue.Posts[indices[i]], queue.Posts[indices[j]]
		// Initial attempts are oldest-first. Retry rounds are fair: repeated
		// failures must not consume every future invocation's entire budget.
		if a.Attempts != b.Attempts {
			return a.Attempts < b.Attempts
		}
		if a.Post.PublishedAt.Equal(b.Post.PublishedAt) {
			return a.Post.ID < b.Post.ID
		}
		return a.Post.PublishedAt.Before(b.Post.PublishedAt)
	})
	analysisFailed := false
	for attempt, index := range indices {
		if attempt >= opts.maxPosts {
			break
		}
		if ctx.Err() != nil {
			analysisFailed = true
			break
		}
		entry := &queue.Posts[index]
		entry.Attempts++
		post := entry.Post
		contextFailed := false
		quotePending := false
		if post.Reply {
			contextPosts, contextErr := feed.context(ctx, post)
			if contextErr != nil {
				contextFailed = true
			} else {
				post.Context = contextPosts
				if len(contextPosts) > 0 {
					post.ParentID = contextPosts[0].ID
				}
			}
		}
		if source, ok := feed.(collectorQuoteFeed); ok {
			quoted, quoteErr := source.quoteContext(ctx, post)
			if quoteErr != nil {
				contextFailed = true
				// Failure before discovering a quote ID is still incomplete
				// coverage. Retry discovery instead of caching an exclusion.
				quotePending = true
			} else {
				post.QuoteID, post.QuoteContext = "", nil
				if quoted != nil {
					target := *quoted
					ancestors := target.Context
					target.Context, target.SeriesContext, target.QuoteID, target.QuoteContext = nil, nil, "", nil
					post.QuoteID = target.ID
					post.QuoteContext = append([]feedPost{target}, ancestors...)
				}
			}
		}
		post.SeriesContext = collectorSeriesContext(queue, post)
		result, analysisErr := analyzer.analyze(ctx, post)
		analyzedAt := clock().UTC()
		// Independently validate injected analyzers as well as the real CLI.
		if analysisErr == nil {
			result = excludePastAnnouncement(post, result, analyzedAt)
			analysisErr = validateAnalysis(post, result, analyzedAt)
		}
		if analysisErr != nil {
			analysisFailed = true
		} else {
			// Retain background only when the saved result needs it for Codex
			// scope. Ordinary updates/exclusions should not build a permanent
			// chain of historical background dependencies during pruning.
			withoutBackground := post
			withoutBackground.SeriesContext = nil
			if validateAnalysis(withoutBackground, result, analyzedAt) == nil {
				post = withoutBackground
			}
			entry.Post = post
			entry.AnalyzedAt, entry.Result = workerTime(analyzedAt), &result
			entry.AnalysisVersion = analysisPolicyVersion
			// Uncertain is a finished, ineligible classification. Foreign-parent
			// replies often cannot supply same-author context; they must not
			// block every later, explicitly supported announcement indefinitely.
			// Retry an actionable correction whose context is still unavailable.
			entry.ContextPending = quotePending || contextFailed && (result.Classification == "completed" || result.Classification == "cancelled")
			analysisFailed = analysisFailed || entry.ContextPending
			queue.LastAnalyzedAt = workerTime(analyzedAt)
		}
		if err := writeWorkerJSON(queuePath, queue, 0600, maxQueueBytes); err != nil {
			return err
		}
		// Batch publication happens only after this loop so newer completions
		// and cancellations in the same durable batch are considered first.
	}
	now = clock().UTC()
	if err := publishCollector(opts.stateDir, queue, now, fetchFailed || analysisFailed); err != nil {
		return err
	}
	status := collectorSnapshot(queue, now, fetchFailed || analysisFailed)
	_, _ = fmt.Fprintf(stdout, "reset notices: status=%s pending=%d analyzed=%d active=%d\n", status.Status, status.PendingPosts, status.AnalyzedPosts, len(status.Notices))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fetchFailed || analysisFailed {
		return errors.New("reset notice collection incomplete; durable pending work retained")
	}
	return nil
}

func readCollectorQueue(path string) (collectorQueue, error) {
	queue := collectorQueue{Version: 1, Posts: []queuedPost{}}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return queue, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxQueueBytes {
		return queue, errors.New("collector queue unavailable or invalid")
	}
	data, err := os.ReadFile(path)
	if err != nil || decodeWorkerJSON(data, &queue) != nil || queue.Version != 1 || len(queue.Posts) > maxQueuePosts || queue.Posts == nil {
		return collectorQueue{}, errors.New("collector queue corrupt; refusing to overwrite pending work")
	}
	seen := map[string]bool{}
	knownHashes := map[string]map[string]bool{}
	for _, entry := range queue.Posts {
		key := entry.Post.ID + ":" + entry.Hash
		if !validPostID(entry.Post.ID) || entry.Post.Text == "" || len(entry.Post.Text) > 64<<10 || !validNoticeTime(entry.Post.PublishedAt) || !validNoticeTime(entry.SeenAt) || entry.Hash != collectorPostHash(entry.Post) || entry.Attempts < 0 || seen[key] || len(entry.Post.Context) > 4 || entry.AnalysisVersion < 0 || entry.AnalysisVersion > analysisPolicyVersion || (entry.Result == nil && entry.AnalysisVersion != 0) || (entry.AnalysisVersion < 2 && (len(entry.Post.SeriesContext) != 0 || entry.Post.QuoteID != "" || len(entry.Post.QuoteContext) != 0)) {
			return collectorQueue{}, errors.New("collector queue contains invalid post")
		}
		if entry.RevisionOnly && (entry.Result != nil || entry.AnalyzedAt != nil || entry.ContextPending || entry.AnalysisVersion != 0 || entry.Attempts != 0 || entry.Post.ParentID != "" || len(entry.Post.Context) != 0 || len(entry.Post.SeriesContext) != 0 || entry.Post.QuoteID != "" || len(entry.Post.QuoteContext) != 0) {
			return collectorQueue{}, errors.New("collector queue contains invalid revision provenance")
		}
		seen[key] = true
		if knownHashes[entry.Post.ID] == nil {
			knownHashes[entry.Post.ID] = map[string]bool{}
		}
		knownHashes[entry.Post.ID][entry.Hash] = true
		if entry.Result != nil && (entry.AnalyzedAt == nil || !validNoticeTime(*entry.AnalyzedAt) || validateAnalysisVersion(entry.Post, *entry.Result, *entry.AnalyzedAt, entry.AnalysisVersion) != nil) {
			return collectorQueue{}, errors.New("collector queue contains invalid analysis")
		}
	}
	if queue.ActiveHashes == nil {
		queue.ActiveHashes = map[string]string{}
		for _, entry := range queue.Posts {
			queue.ActiveHashes[entry.Post.ID] = entry.Hash
		}
	}
	for id, hash := range queue.ActiveHashes {
		if !knownHashes[id][hash] {
			return collectorQueue{}, errors.New("collector queue contains invalid current revision")
		}
	}
	for _, entry := range queue.Posts {
		if validateSeriesContext(entry.Post) != nil {
			return collectorQueue{}, errors.New("collector queue contains invalid series background")
		}
		for _, background := range entry.Post.SeriesContext {
			// Saved background must match an authored revision we actually
			// collected. Later feed edits can change which revision is active.
			if !knownHashes[background.ID][collectorPostHash(background)] {
				return collectorQueue{}, errors.New("collector queue contains unobserved series background")
			}
		}
	}
	return queue, nil
}

func collectorPostHash(post feedPost) string {
	data, _ := json.Marshal(struct {
		ID, Text    string
		PublishedAt time.Time
		Reply       bool
	}{post.ID, post.Text, post.PublishedAt.UTC(), post.Reply})
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func pruneCollectorQueue(queue *collectorQueue, now time.Time) {
	byRevision := map[string]int{}
	for index, entry := range queue.Posts {
		byRevision[entry.Post.ID+":"+entry.Hash] = index
	}
	keep := make([]bool, len(queue.Posts))
	full := make([]bool, len(queue.Posts))
	var pending []int
	retainAnalysis := func(index int) {
		keep[index] = true
		if !full[index] {
			full[index] = true
			pending = append(pending, index)
		}
	}
	for index, entry := range queue.Posts {
		// Apply the existing retention window before policy replay. Historical
		// completed work must not become permanently pending on an upgrade.
		if !entry.RevisionOnly && (entry.Result == nil || entry.ContextPending || entry.SeenAt.After(now.Add(-30*24*time.Hour))) {
			retainAnalysis(index)
		}
	}
	for len(pending) > 0 {
		index := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entry := queue.Posts[index]
		// Keep the selected revision whenever ANY revision in its family
		// survives, including an older revision supplying saved background.
		if active, ok := byRevision[entry.Post.ID+":"+queue.ActiveHashes[entry.Post.ID]]; ok {
			if !queue.Posts[active].RevisionOnly {
				retainAnalysis(active)
			} else {
				keep[active] = true
			}
		}
		for _, background := range entry.Post.SeriesContext {
			if source, ok := byRevision[background.ID+":"+collectorPostHash(background)]; ok {
				keep[source] = true
				if active, ok := byRevision[background.ID+":"+queue.ActiveHashes[background.ID]]; ok {
					keep[active] = true
				}
			}
		}
	}
	kept := make([]queuedPost, 0, len(queue.Posts))
	for index, entry := range queue.Posts {
		if keep[index] {
			if !full[index] {
				entry = queuedPost{Post: seriesPost(entry.Post), Hash: entry.Hash, SeenAt: entry.SeenAt, RevisionOnly: true}
			}
			kept = append(kept, entry)
		}
	}
	queue.Posts = kept
	known := map[string]bool{}
	for _, entry := range kept {
		known[entry.Post.ID] = true
	}
	for id := range queue.ActiveHashes {
		if !known[id] {
			delete(queue.ActiveHashes, id)
		}
	}
}

func mergeCollectorFeed(queue *collectorQueue, result feedResult, now time.Time) error {
	if result.NotModified {
		return nil
	}
	known := map[string]bool{}
	archived := map[string]int{}
	for index, entry := range queue.Posts {
		known[entry.Post.ID+":"+entry.Hash] = true
		if entry.RevisionOnly {
			archived[entry.Post.ID+":"+entry.Hash] = index
		}
	}
	newEntries := []queuedPost{}
	var revived []int
	observed := map[string]string{}
	for _, post := range result.Posts {
		if !validPostID(post.ID) || post.Text == "" || len(post.Text) > 64<<10 || !validNoticeTime(post.PublishedAt) || post.PublishedAt.After(now.Add(5*time.Minute)) {
			return errors.New("feed contained invalid authored post")
		}
		// Feed observations carry authored content only. Neither background
		// nor ancestry can enter through a caller-supplied feed field.
		post.ParentID, post.Context, post.SeriesContext, post.QuoteID, post.QuoteContext = "", nil, nil, "", nil
		hash := collectorPostHash(post)
		if previous, ok := observed[post.ID]; ok && previous != hash {
			return errors.New("feed contains conflicting current revisions")
		}
		observed[post.ID] = hash
		key := post.ID + ":" + hash
		if known[key] {
			if index, ok := archived[key]; ok {
				revived = append(revived, index)
				delete(archived, key)
			}
			continue
		}
		known[key] = true
		newEntries = append(newEntries, queuedPost{Post: post, Hash: hash, SeenAt: now})
	}
	if len(queue.Posts)+len(newEntries) > maxQueuePosts {
		return errors.New("collector queue capacity exhausted")
	}
	for _, index := range revived {
		queue.Posts[index].RevisionOnly = false
		queue.Posts[index].SeenAt = now
	}
	queue.Posts = append(queue.Posts, newEntries...)
	if queue.ActiveHashes == nil {
		queue.ActiveHashes = map[string]string{}
		for _, entry := range queue.Posts {
			queue.ActiveHashes[entry.Post.ID] = entry.Hash
		}
	}
	// Observing a previously known hash still changes the current revision.
	// In particular A -> B -> A must not leave B selected for publication.
	for id, hash := range observed {
		queue.ActiveHashes[id] = hash
	}
	for _, entry := range newEntries {
		published := entry.Post.PublishedAt
		// This is the earliest observed publication in bounded RSS history,
		// never a claim that a complete or gap-free timeline was collected.
		if queue.CoverageSince == nil || published.Before(*queue.CoverageSince) {
			queue.CoverageSince = workerTime(published)
		}
		if queue.LatestPostAt == nil || published.After(*queue.LatestPostAt) {
			queue.LatestPostAt = workerTime(published)
		}
	}
	return nil
}

func collectorSnapshot(queue collectorQueue, now time.Time, unavailable bool) Snapshot {
	snapshot := Snapshot{SchemaVersion: SchemaVersion, UpdatedAt: now.UTC(), LastFetchedAt: queue.LastFetchedAt, LastAnalyzedAt: queue.LastAnalyzedAt, LatestPostAt: queue.LatestPostAt, CoverageSince: queue.CoverageSince, Status: "ok", Notices: []Notice{}}
	latest := map[string]int{}
	for index, entry := range queue.Posts {
		if active, ok := queue.ActiveHashes[entry.Post.ID]; !ok || active == entry.Hash {
			latest[entry.Post.ID] = index
		}
		if entry.RevisionOnly {
			continue
		}
		if entry.pending() {
			snapshot.PendingPosts++
		} else {
			snapshot.AnalyzedPosts++
		}
	}
	if snapshot.PendingPosts > 0 {
		snapshot.Status = "pending"
	}
	if unavailable || queue.LastFetchedAt == nil {
		snapshot.Status = "unavailable"
	}
	// Pending work may contain an unknown completion or correction. Keep the
	// underlying announcements durable, but withhold public claims until caught up.
	if snapshot.PendingPosts > 0 || unavailable {
		return snapshot
	}
	retired := map[string]bool{}
	for index, entry := range queue.Posts {
		if latest[entry.Post.ID] != index || entry.Result == nil {
			continue
		}
		if entry.Result.Classification == "completed" || entry.Result.Classification == "cancelled" {
			for _, id := range entry.Result.RelatedIDs {
				// Ancestors may have been obtained only through verified context
				// and never appeared in the bounded RSS queue themselves.
				for _, ancestor := range eventContext(entry.Post) {
					if ancestor.ID == id && !ancestor.PublishedAt.After(entry.Post.PublishedAt) {
						retired[id] = true
					}
				}
			}
		}
	}
	for index, entry := range queue.Posts {
		if latest[entry.Post.ID] != index || retired[entry.Post.ID] || entry.Result == nil || entry.Result.Classification != "upcoming_confirmed" {
			continue
		}
		result := entry.Result
		expires := entry.Post.PublishedAt.Add(72 * time.Hour)
		if result.ExpiresAt != nil {
			expires = *result.ExpiresAt
		}
		if !expires.After(now) {
			continue
		}
		sources := make([]Source, 0, len(result.Evidence))
		relatedRetired := false
		for _, evidence := range result.Evidence {
			if retired[evidence.PostID] {
				relatedRetired = true
			}
			sources = append(sources, Source{ID: evidence.PostID, Quote: evidence.Quote, URL: "https://xxcancel.com/thsottiaux/status/" + evidence.PostID})
		}
		if relatedRetired {
			continue
		}
		snapshot.Notices = append(snapshot.Notices, Notice{ID: entry.Post.ID, Summary: result.Summary, Timing: result.Timing, Audience: result.Audience, PublishedAt: entry.Post.PublishedAt.UTC(), ExpiresAt: expires.UTC(), ResetAt: copyNoticeTime(result.ResetAt), Sources: sources})
	}
	sort.Slice(snapshot.Notices, func(i, j int) bool { return snapshot.Notices[i].PublishedAt.After(snapshot.Notices[j].PublishedAt) })
	if len(snapshot.Notices) > 4 {
		snapshot.Notices = snapshot.Notices[:4]
	}
	return snapshot
}

func publishCollector(dir string, queue collectorQueue, now time.Time, unavailable bool) error {
	snapshot := collectorSnapshot(queue, now, unavailable)
	if validateNoticeSnapshot(snapshot, now) != nil {
		return errors.New("collector refused invalid publication")
	}
	return writeWorkerJSON(filepath.Join(dir, "notices.json"), snapshot, 0640, maxNoticeFileBytes)
}

func workerTime(value time.Time) *time.Time { value = value.UTC(); return &value }

func writeWorkerJSON(path string, value any, mode os.FileMode, limit int) error {
	data, err := json.Marshal(value)
	if err != nil || len(data)+1 > limit {
		return errors.New("collector state exceeds safe size")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".reset-notices-*")
	if err != nil {
		return errors.New("collector atomic write unavailable")
	}
	name := file.Name()
	defer os.Remove(name)
	defer file.Close()
	if err := file.Chmod(mode); err != nil {
		return errors.New("collector state permissions unavailable")
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		return errors.New("collector state write failed")
	}
	if err := file.Sync(); err != nil {
		return errors.New("collector state sync failed")
	}
	if err := file.Close(); err != nil {
		return errors.New("collector state close failed")
	}
	if err := os.Rename(name, path); err != nil {
		return errors.New("collector state replacement failed")
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return errors.New("collector state directory sync unavailable")
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return errors.New("collector state directory sync failed")
	}
	return nil
}

package notices

import (
	"errors"
	"regexp"
	"sort"
	"strconv"
	"time"
)

const maxSeriesPosts = 4
const seriesLookback = 7 * 24 * time.Hour

var numberedUpdate = regexp.MustCompile(`(?i)^Day\s+([1-9][0-9]{0,3})\s*/`)

func updateNumber(post feedPost) int {
	match := numberedUpdate.FindStringSubmatch(post.Text)
	if match == nil {
		return 0
	}
	number, _ := strconv.Atoi(match[1])
	return number
}

func seriesRoot(post feedPost) (feedPost, bool) {
	for _, candidate := range append([]feedPost{post}, eventContext(post)...) {
		if !candidate.Reply && updateNumber(candidate) != 0 {
			return candidate, true
		}
	}
	return feedPost{}, false
}

func seriesPost(post feedPost) feedPost {
	return feedPost{ID: post.ID, Text: post.Text, PublishedAt: post.PublishedAt, Reply: post.Reply}
}

// Only the queue's currently observed authored revisions supply background.
// Numbering and a short lookback bound the input; Luna still decides whether
// these updates establish a Codex series and whether this event is a promise.
func collectorSeriesContext(queue collectorQueue, post feedPost) []feedPost {
	root, ok := seriesRoot(post)
	if !ok {
		return nil
	}
	excluded := map[string]bool{post.ID: true, root.ID: true}
	for _, ancestor := range eventContext(post) {
		excluded[ancestor.ID] = true
	}
	var candidates []feedPost
	for _, entry := range queue.Posts {
		candidate := entry.Post
		if queue.ActiveHashes[candidate.ID] != entry.Hash || excluded[candidate.ID] ||
			candidate.Reply || updateNumber(candidate) == 0 || updateNumber(candidate) >= updateNumber(root) ||
			!candidate.PublishedAt.Before(root.PublishedAt) || candidate.PublishedAt.Before(root.PublishedAt.Add(-seriesLookback)) {
			continue
		}
		candidates = append(candidates, seriesPost(candidate))
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].PublishedAt.Equal(candidates[j].PublishedAt) {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].PublishedAt.After(candidates[j].PublishedAt)
	})
	selected := make([]feedPost, 0, maxSeriesPosts)
	numbers := map[int]bool{}
	hasCodex := false
	for _, candidate := range candidates {
		if numbers[updateNumber(candidate)] {
			continue
		}
		selected = append(selected, candidate)
		numbers[updateNumber(candidate)] = true
		hasCodex = hasCodex || codexEvidence.MatchString(candidate.Text)
		if len(selected) == maxSeriesPosts {
			break
		}
	}
	// Reserve one slot for the most recent explicit Codex anchor, even if
	// four newer shorthand updates would otherwise fill the background.
	if !hasCodex && len(selected) > 0 {
		for _, candidate := range candidates {
			if !codexEvidence.MatchString(candidate.Text) {
				continue
			}
			replace := len(selected) - 1
			for index, previous := range selected {
				if updateNumber(previous) == updateNumber(candidate) {
					replace = index
					break
				}
			}
			selected[replace] = candidate
			break
		}
	}
	probe := post
	probe.SeriesContext = selected
	if validateSeriesContext(probe) != nil {
		return nil
	}
	return selected
}

func validateSeriesContext(post feedPost) error {
	if len(post.SeriesContext) == 0 {
		return nil
	}
	fail := errors.New("invalid verified series background")
	root, ok := seriesRoot(post)
	if !ok || len(post.SeriesContext) < 2 || len(post.SeriesContext) > maxSeriesPosts {
		return fail
	}
	seen := map[string]bool{post.ID: true, root.ID: true}
	for _, ancestor := range eventContext(post) {
		seen[ancestor.ID] = true
	}
	numbers := map[int]bool{}
	codex := false
	for _, background := range post.SeriesContext {
		number := updateNumber(background)
		if !validPostID(background.ID) || seen[background.ID] || background.Reply || number == 0 ||
			number >= updateNumber(root) || numbers[number] || !validNoticeTime(background.PublishedAt) ||
			!background.PublishedAt.Before(root.PublishedAt) || background.PublishedAt.Before(root.PublishedAt.Add(-seriesLookback)) ||
			!boundedNoticeText(background.Text, feedMaxTextRunes) || background.ParentID != "" || len(background.Context) != 0 || len(background.SeriesContext) != 0 || background.QuoteID != "" || len(background.QuoteContext) != 0 {
			return fail
		}
		seen[background.ID], numbers[number] = true, true
		codex = codex || codexEvidence.MatchString(background.Text)
	}
	if !codex {
		return fail
	}
	return nil
}

// Background never supplies event quotes. It can establish only Codex scope,
// and only when an evidence-bearing event post is itself a numbered reset.
func seriesSupportsCodex(post feedPost, eventPosts map[string]feedPost, evidence []analysisEvidence) bool {
	if len(post.SeriesContext) == 0 || validateSeriesContext(post) != nil {
		return false
	}
	for _, source := range evidence {
		candidate := eventPosts[source.PostID]
		if !candidate.Reply && updateNumber(candidate) != 0 && resetEvidence.MatchString(candidate.Text) {
			return true
		}
	}
	return false
}

var futureSeriesEvidence = regexp.MustCompile(`(?i)\b(?:will|tomorrow|tonight|upcoming|soon|later\s+today|in\s+(?:[0-9]+|a|an|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\s+(?:minutes?|hours?|days?))\b`)

func seriesHasFutureEvidence(eventPosts map[string]feedPost, result analysisResult, now time.Time) bool {
	for _, source := range result.Evidence {
		post := eventPosts[source.PostID]
		if _, known := postDeadline(post); known || futureSeriesEvidence.MatchString(post.Text) {
			return true
		}
		if result.ResetAt != nil && result.ResetAt.After(now) && exactZonedInstantEvidence.MatchString(source.Quote) {
			return true
		}
	}
	return false
}

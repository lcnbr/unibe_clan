package notices

import (
	"regexp"
	"strings"
)

var affirmativeCompletion = regexp.MustCompile(`(?i)^\s*(?:it|this|that|(?:the\s+)?(?:codex\s+)?reset)(?:\s+(?:is|was|has\s+been)|['’]s)\s+(?:(?:all|fully|now|already)\s+)*(?:propagated|done|complete(?:d)?|finished|rolled\s+out)\b`)
var futureResetAction = regexp.MustCompile(`(?i)\b(?:will|shall|(?:we|i)['’]ll|(?:are|am|is)\s+going\s+to)\s+(?:(?:also|again)\s+)*reset\b`)
var futureResetPromise = regexp.MustCompile(`(?i)\breset\s+(?:will\s+(?:land|happen|arrive|start|complete|finish|be\s+(?:done|completed|propagated|rolled\s+out))|(?:is|has\s+been)\s+scheduled\s+(?:for|to)|is\s+(?:coming|landing|arriving))\b`)
var separateReset = regexp.MustCompile(`(?i)\b(?:again|another|new|next|second)\b`)
var speculativeReset = regexp.MustCompile(`(?i)\b(?:no|nobody|not|never|won't|wouldn't|might|maybe|if|unless|provided|wish|hope|please)\b|\?`)
var negatedCompletion = regexp.MustCompile(`(?i)\bnot\s+(?:(?:all|fully|yet)\s+)*(?:propagated|done|complete(?:d)?|finished)\b`)

// A quote identifies an older event, not the current post's phase. Require an
// affirmative upcoming reset promise in the CURRENT exact evidence, rather
// than borrowing a future deadline or a future-use remark from another post.
// This is an eligibility guard only: it never assigns a completed label.
func currentQuoteResetPromise(post feedPost, result analysisResult) bool {
	clauses := strings.FieldsFunc(post.Text, func(r rune) bool {
		return r == '.' || r == '!' || r == ';' || r == '\n'
	})
	completed := false
	for _, clause := range clauses {
		completed = completed || affirmativeCompletion.MatchString(clause)
	}
	for _, evidence := range result.Evidence {
		if evidence.PostID != post.ID {
			continue
		}
		for _, clause := range clauses {
			// Inspect the full containing sentence, not just an excerpt that
			// could omit "if capacity allows," or another qualification.
			if speculativeReset.MatchString(negatedCompletion.ReplaceAllString(clause, "")) {
				continue
			}
			for _, pattern := range []*regexp.Regexp{futureResetAction, futureResetPromise} {
				for _, promise := range pattern.FindAllString(clause, -1) {
					if strings.Contains(evidence.Quote, promise) && (!completed || separateReset.MatchString(clause)) {
						return true
					}
				}
			}
		}
	}
	return false
}

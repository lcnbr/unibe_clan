package notices

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
)

// quoteContext checks every post, including non-replies, for one same-author
// quote. It verifies the target independently and fetches only its reply
// ancestry, never its quotes: at most three status pages in total.
// A non-nil result with an error identifies missing quote context; none of its
// text, dates, or ancestry may be trusted.
func (c *feedClient) quoteContext(ctx context.Context, post feedPost) (*feedPost, error) {
	if !validPostID(post.ID) || post.Text == "" || post.PublishedAt.IsZero() {
		return nil, errors.New("invalid quote context post")
	}
	current, body, err := c.quoteStatus(ctx, post.ID)
	if err != nil {
		return nil, err
	}
	if current.Text != post.Text || !current.PublishedAt.Truncate(time.Minute).Equal(post.PublishedAt.Truncate(time.Minute)) {
		return nil, errors.New("quote main tweet does not match feed")
	}
	id, err := c.ownQuoteID(body)
	if id == "" && err == nil {
		return nil, nil
	}
	missing := &feedPost{ID: id}
	if err != nil {
		return missing, err
	}
	if id == post.ID {
		return missing, errors.New("self-referencing quote")
	}
	target, _, err := c.quoteStatus(ctx, id)
	if err != nil {
		return missing, err
	}
	if target.Reply {
		ancestors, err := c.context(ctx, target)
		if err != nil {
			return missing, err
		}
		if len(ancestors) == 0 {
			return missing, errors.New("quoted reply ancestors unavailable")
		}
		target.Context, target.ParentID = ancestors, ancestors[0].ID
	}
	return &target, nil
}

// quoteStatus accepts only the conversation's main status, using the same
// author/permalink/text checks as reply ancestry. A before-tweet container is
// reply evidence even when Nitter omits the main tweet's replying-to marker.
func (c *feedClient) quoteStatus(ctx context.Context, id string) (feedPost, *feedHTMLNode, error) {
	u := *c.feedURL
	u.Path, u.RawPath, u.RawQuery, u.Fragment = "/thsottiaux/status/"+id, "", "", ""
	raw, _, _, err := c.request(ctx, &u, "", "", feedMaxStatusBytes, true)
	if err != nil {
		return feedPost{}, nil, err
	}
	root, err := parseFeedHTML(string(raw))
	if err != nil {
		return feedPost{}, nil, errors.New("invalid quote status HTML")
	}
	conversations := feedNodes(root, "conversation")
	if len(conversations) != 1 {
		return feedPost{}, nil, errors.New("unverified quote conversation")
	}
	threads := feedChildren(conversations[0], "main-thread")
	if len(threads) != 1 {
		return feedPost{}, nil, errors.New("unverified quote thread")
	}
	main := feedChildren(threads[0], "main-tweet")
	if len(main) != 1 || main[0].attrs["id"] != "m" {
		return feedPost{}, nil, errors.New("unverified quote main tweet")
	}
	items := feedChildren(main[0], "timeline-item")
	if len(items) != 1 {
		return feedPost{}, nil, errors.New("unverified quote main status")
	}
	post, err := c.statusPost(items[0])
	if err != nil || post.ID != id {
		return feedPost{}, nil, errors.New("quote status identity unavailable")
	}
	body := feedChildren(items[0], "tweet-body")[0] // statusPost verified this body.
	post.Reply = len(feedChildren(body, "replying-to")) != 0 || len(feedChildren(threads[0], "before-tweet")) != 0
	// Unknown markup before the main tweet may hide unavailable ancestors.
	// Require context verification instead of treating that target as a root.
	for _, child := range threads[0].children {
		if child == main[0] {
			break
		}
		if child.tag != "" || strings.TrimSpace(child.text) != "" {
			post.Reply = true
		}
	}
	return post, body, nil
}

func (c *feedClient) ownQuoteID(body *feedHTMLNode) (string, error) {
	cards := feedChildren(body, "quote")
	for _, card := range cards {
		links := feedChildren(card, "quote-link")
		for _, link := range links {
			raw := link.attrs["href"]
			u, err := url.Parse(raw)
			path := raw
			if err == nil {
				path = u.Path
			}
			path, _, _ = strings.Cut(path, "?")
			path, _, _ = strings.Cut(path, "#")
			parts := strings.Split(path, "/")
			if len(parts) < 4 || parts[1] != "thsottiaux" || parts[2] != "status" {
				continue
			}
			// Preserve only the referenced ID when an own-author card is
			// ambiguous or unsafe. Never use its inline text as evidence.
			if len(cards) != 1 || len(links) != 1 || link.tag != "a" {
				return parts[3], errors.New("ambiguous same-author quote")
			}
			id, ok := c.statusID(raw, true, true)
			if !ok {
				return parts[3], errors.New("invalid same-author quote permalink")
			}
			return id, nil
		}
	}
	return "", nil
}

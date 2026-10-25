package notices

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultFeedURL     = "https://nitter.mie.foundation/thsottiaux/with_replies/rss"
	feedDefaultTTL     = 40 * time.Minute
	feedMaxBytes       = 1 << 20
	feedMaxStatusBytes = 2 << 20
	feedMaxPosts       = 200
	feedMaxTextRunes   = 12000
	feedMaxContexts    = 4
	feedRequestTimeout = 15 * time.Second
)

// These types belong to the worker, not the public notice/cache schema.
type feedPost struct {
	ID          string     `json:"id"`
	Text        string     `json:"text"`
	PublishedAt time.Time  `json:"publishedAt"`
	Reply       bool       `json:"reply"`
	ParentID    string     `json:"parentId,omitempty"`
	Context     []feedPost `json:"context,omitempty"`
	// SeriesContext is authored background, never reply ancestry or evidence
	// for this event's timing, audience, or retirement links.
	SeriesContext []feedPost `json:"seriesContext,omitempty"`
	// A verified self-quote and its actual ancestors are separate from this
	// post's own reply chain. QuoteContext starts with QuoteID itself.
	QuoteID      string     `json:"quoteId,omitempty"`
	QuoteContext []feedPost `json:"quoteContext,omitempty"`
}

func eventContext(post feedPost) []feedPost {
	context := append([]feedPost{}, post.Context...)
	return append(context, post.QuoteContext...)
}

type feedResult struct {
	Posts        []feedPost
	ETag         string
	LastModified string
	NotModified  bool
	TTL          time.Duration
}

type feedClient struct {
	feedURL *url.URL
	http    *http.Client
	// A loopback HTTP origin is allowed only by the explicit test constructor.
	testOrigin string
}

func newFeedClient(feedURL string) (*feedClient, error) {
	return makeFeedClient(feedURL, nil, false)
}

// newFeedClientWithTestTransport is a private httptest hook. Production callers
// must use newFeedClient, which never permits HTTP or loopback destinations.
func newFeedClientWithTestTransport(feedURL string, transport http.RoundTripper) (*feedClient, error) {
	if transport == nil {
		return nil, errors.New("test feed transport is required")
	}
	return makeFeedClient(feedURL, transport, true)
}

func makeFeedClient(raw string, transport http.RoundTripper, testing bool) (*feedClient, error) {
	if raw == "" {
		raw = defaultFeedURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("invalid feed URL")
	}
	c := &feedClient{feedURL: u}
	if testing && u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		c.testOrigin = u.Scheme + "://" + u.Host
	}
	if !c.allowedURL(u, false) {
		return nil, errors.New("feed URL must use HTTPS on a trusted host")
	}
	if transport == nil {
		transport = &http.Transport{
			Proxy:                  http.ProxyFromEnvironment,
			DialContext:            (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:    5 * time.Second,
			ResponseHeaderTimeout:  8 * time.Second,
			IdleConnTimeout:        30 * time.Second,
			MaxResponseHeaderBytes: 32 << 10,
		}
	}
	c.http = &http.Client{Transport: transport, Timeout: feedRequestTimeout}
	return c, nil
}

func trustedFeedHost(host string) bool {
	return host == "nitter.mie.foundation" || host == "xxcancel.com"
}

func (c *feedClient) allowedURL(u *url.URL, sameOrigin bool) bool {
	if u == nil || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Host == "" {
		return false
	}
	origin := u.Scheme + "://" + u.Host
	if sameOrigin && (u.Scheme != c.feedURL.Scheme || u.Host != c.feedURL.Host) {
		return false
	}
	if c.testOrigin != "" && origin == c.testOrigin {
		return true
	}
	return u.Scheme == "https" && trustedFeedHost(u.Hostname()) && (u.Port() == "" || u.Port() == "443")
}

func validPostID(id string) bool {
	if len(id) < 10 || len(id) > 25 {
		return false
	}
	for _, digit := range id {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// statusID validates references, not fetch destinations. The feed fixture uses
// HTTP permalinks; accepting those as identifiers never permits an HTTP fetch.
func (c *feedClient) statusID(raw string, relative, sameOrigin bool) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" ||
		(u.Fragment != "" && u.Fragment != "m") {
		return "", false
	}
	if relative {
		u = c.feedURL.ResolveReference(u)
	} else if !u.IsAbs() {
		return "", false
	}
	if sameOrigin {
		if u.Scheme != c.feedURL.Scheme || u.Host != c.feedURL.Host {
			return "", false
		}
	} else if !(c.testOrigin != "" && u.Scheme+"://"+u.Host == c.testOrigin) &&
		!((u.Scheme == "http" || u.Scheme == "https") && trustedFeedHost(u.Hostname()) &&
			(u.Port() == "" || (u.Scheme == "https" && u.Port() == "443"))) {
		return "", false
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "thsottiaux" || parts[2] != "status" || !validPostID(parts[3]) {
		return "", false
	}
	return parts[3], true
}

func validFeedValidator(value string, limit int) bool {
	if len(value) > limit {
		return false
	}
	for _, ch := range value {
		if ch < 32 || ch == 127 {
			return false
		}
	}
	return true
}

func (c *feedClient) request(ctx context.Context, u *url.URL, etag, modified string, limit int64, sameOrigin bool) ([]byte, http.Header, int, error) {
	if !c.allowedURL(u, sameOrigin) || !validFeedValidator(etag, 512) || !validFeedValidator(modified, 128) {
		return nil, nil, 0, errors.New("invalid feed request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, 0, errors.New("invalid feed request")
	}
	req.Header.Set("User-Agent", "codex-reset-notice-collector/1")
	req.Header.Set("Accept", "application/rss+xml, application/xml, text/html;q=0.9")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if modified != "" {
		req.Header.Set("If-Modified-Since", modified)
	}
	client := *c.http
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 4 || !c.allowedURL(req.URL, sameOrigin) {
			return errors.New("feed redirect refused")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, 0, ctx.Err()
		}
		return nil, nil, 0, errors.New("feed request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		if etag == "" && modified == "" {
			return nil, nil, 0, errors.New("unsolicited feed not-modified response")
		}
		return nil, resp.Header, resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, 0, errors.New("feed returned unsuccessful status")
	}
	if resp.ContentLength > limit {
		return nil, nil, 0, errors.New("feed response exceeds size limit")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, nil, 0, errors.New("feed response unreadable or exceeds size limit")
	}
	return body, resp.Header, resp.StatusCode, nil
}

func (c *feedClient) fetch(ctx context.Context, etag, lastModified string) (feedResult, error) {
	body, headers, status, err := c.request(ctx, c.feedURL, etag, lastModified, feedMaxBytes, false)
	if err != nil {
		return feedResult{}, err
	}
	result := feedResult{Posts: []feedPost{}, TTL: feedDefaultTTL, NotModified: status == http.StatusNotModified}
	if !result.NotModified {
		result, err = c.parseRSS(body, time.Now().UTC())
		if err != nil {
			return feedResult{}, err
		}
	} else {
		result.ETag, result.LastModified = etag, lastModified
	}
	if value := headers.Get("ETag"); value != "" && validFeedValidator(value, 512) {
		result.ETag = value
	}
	if value := headers.Get("Last-Modified"); value != "" && validFeedValidator(value, 128) {
		result.LastModified = value
	}
	return result, nil
}

type feedRSSItem struct {
	Titles       []string `xml:"title"`
	Creators     []string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Descriptions []string `xml:"description"`
	Dates        []string `xml:"pubDate"`
	IDs          []string `xml:"guid"`
	Links        []string `xml:"link"`
}

func (c *feedClient) parseRSS(body []byte, now time.Time) (feedResult, error) {
	var document struct {
		XMLName  xml.Name `xml:"rss"`
		Channels []struct {
			TTL   string        `xml:"ttl"`
			Items []feedRSSItem `xml:"item"`
		} `xml:"channel"`
	}
	if len(body) > feedMaxBytes {
		return feedResult{}, errors.New("feed exceeds size limit")
	}
	decoder := xml.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&document); err != nil || len(document.Channels) != 1 {
		return feedResult{}, errors.New("invalid RSS document")
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return feedResult{}, errors.New("invalid RSS trailer")
		}
		switch value := token.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return feedResult{}, errors.New("invalid RSS trailer")
			}
		case xml.Comment:
		default:
			return feedResult{}, errors.New("invalid RSS trailer")
		}
	}
	channel := document.Channels[0]
	if len(channel.Items) > feedMaxPosts {
		return feedResult{}, errors.New("feed exceeds post limit")
	}
	result := feedResult{Posts: []feedPost{}, TTL: feedDefaultTTL}
	if minutes, err := strconv.Atoi(strings.TrimSpace(channel.TTL)); err == nil && minutes >= 1 && minutes <= 1440 {
		result.TTL = time.Duration(minutes) * time.Minute
	}
	seen := make(map[string]feedPost)
	for _, item := range channel.Items {
		if len(item.Creators) != 1 || strings.TrimSpace(item.Creators[0]) != "@thsottiaux" || len(item.Titles) != 1 ||
			len(item.Descriptions) != 1 || len(item.Dates) != 1 || len(item.IDs) != 1 || len(item.Links) != 1 {
			continue
		}
		title := strings.TrimSpace(item.Titles[0])
		if strings.HasPrefix(strings.ToUpper(title), "RT ") || strings.HasPrefix(strings.ToUpper(title), "RT:") {
			continue
		}
		id := item.IDs[0]
		linkID, ok := c.statusID(item.Links[0], false, false)
		if !ok || !validPostID(id) || id != linkID {
			continue
		}
		published, err := parseFeedDate(item.Dates[0])
		if err != nil || published.After(now.Add(5*time.Minute)) {
			continue
		}
		node, err := parseFeedHTMLFragment(item.Descriptions[0], true)
		if err != nil {
			return feedResult{}, errors.New("invalid authored feed HTML")
		}
		text, err := authoredFeedText(node)
		if err != nil {
			return feedResult{}, err
		}
		if text == "" {
			continue
		}
		post := feedPost{ID: id, Text: text, PublishedAt: published, Reply: strings.HasPrefix(title, "R to @")}
		if previous, exists := seen[id]; exists {
			if previous.Text != post.Text || !previous.PublishedAt.Equal(post.PublishedAt) || previous.Reply != post.Reply {
				return feedResult{}, errors.New("conflicting duplicate feed post")
			}
			continue
		}
		seen[id] = post
		result.Posts = append(result.Posts, post)
	}
	return result, nil
}

func parseFeedDate(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, time.RFC3339,
		"Jan 2, 2006 · 3:04 PM MST", "Jan 2, 2006 · 3:04:05 PM MST"} {
		if parsed, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil && parsed.Year() >= 2006 && parsed.Year() <= 9999 {
			// Nitter's status titles use an explicit UTC suffix. Unknown named
			// timezones must not silently become zero-offset dates.
			zone, offset := parsed.Zone()
			if offset == 0 && zone != "" && zone != "UTC" && zone != "GMT" {
				continue
			}
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid feed publication date")
}

// context returns at most four verified ancestors, immediate parent first. RSS
// ParentID is always empty: a caller may set it to context[0].ID on success.
// An error means incomplete context; the caller must retain/analyze the reply.
// This performs one bounded fetch, never follows links found in tweet content,
// and accepts only Nitter's conversation/main-thread/before-tweet structure.
func (c *feedClient) context(ctx context.Context, post feedPost) ([]feedPost, error) {
	if !post.Reply {
		return []feedPost{}, nil
	}
	if !validPostID(post.ID) || post.Text == "" || post.PublishedAt.IsZero() {
		return nil, errors.New("invalid context post")
	}
	u := *c.feedURL
	u.Path, u.RawPath, u.RawQuery, u.Fragment = "/thsottiaux/status/"+post.ID, "", "", ""
	body, _, _, err := c.request(ctx, &u, "", "", feedMaxStatusBytes, true)
	if err != nil {
		return nil, err
	}
	root, err := parseFeedHTML(string(body))
	if err != nil {
		return nil, errors.New("invalid context HTML")
	}
	conversations := feedNodes(root, "conversation")
	if len(conversations) != 1 {
		return nil, errors.New("unverified reply conversation")
	}
	threads := feedChildren(conversations[0], "main-thread")
	if len(threads) != 1 {
		return nil, errors.New("unverified reply thread")
	}
	thread := threads[0]
	main, before := feedChildren(thread, "main-tweet"), feedChildren(thread, "before-tweet")
	if len(main) != 1 || main[0].attrs["id"] != "m" || len(before) != 1 || !before[0].hasClass("thread-line") {
		return nil, errors.New("reply ancestors unavailable")
	}
	// The ancestor container must actually precede the main tweet.
	foundBefore := false
	foundMain := false
	for _, child := range thread.children {
		if !foundMain && child.tag != "" && child != before[0] && child != main[0] {
			return nil, errors.New("unverified gap in reply chain")
		}
		if child == before[0] {
			foundBefore = true
		}
		if child == main[0] && !foundBefore {
			return nil, errors.New("invalid reply ordering")
		}
		if child == main[0] {
			foundMain = true
		}
	}
	mainItems := feedChildren(main[0], "timeline-item")
	if len(mainItems) != 1 {
		return nil, errors.New("unverified main tweet")
	}
	verified, err := c.statusPost(mainItems[0])
	if err != nil || verified.ID != post.ID || verified.Text != post.Text ||
		!verified.PublishedAt.Truncate(time.Minute).Equal(post.PublishedAt.Truncate(time.Minute)) {
		return nil, errors.New("context main tweet does not match feed")
	}
	items := feedChildren(before[0], "timeline-item")
	for _, child := range before[0].children {
		if child.tag != "" && !child.hasClass("timeline-item") || child.tag == "" && strings.TrimSpace(child.text) != "" {
			return nil, errors.New("unverified gap in reply ancestors")
		}
	}
	if len(items) == 0 {
		return nil, errors.New("reply ancestors unavailable")
	}
	ancestors := make([]feedPost, 0, feedMaxContexts)
	seen := map[string]bool{post.ID: true}
	childTime := post.PublishedAt
	for i := len(items) - 1; i >= 0 && len(ancestors) < feedMaxContexts; i-- {
		ancestor, err := c.statusPost(items[i])
		if err != nil || seen[ancestor.ID] || ancestor.PublishedAt.After(childTime) {
			return nil, errors.New("unverified same-author ancestor")
		}
		seen[ancestor.ID] = true
		childTime = ancestor.PublishedAt
		ancestor.Reply = i > 0 || len(feedNodes(items[i], "replying-to")) != 0
		if len(ancestors) > 0 {
			ancestors[len(ancestors)-1].ParentID = ancestor.ID
		}
		ancestors = append(ancestors, ancestor)
	}
	return ancestors, nil
}

func (c *feedClient) statusPost(node *feedHTMLNode) (feedPost, error) {
	if node.hasClass("unavailable") || len(feedNodes(node, "retweet-header")) != 0 || node.attrs["data-username"] != "thsottiaux" {
		return feedPost{}, errors.New("unavailable or foreign status")
	}
	// Search only the tweet's own header/content, never nested quote cards.
	bodies := feedChildren(node, "tweet-body")
	if len(bodies) != 1 {
		return feedPost{}, errors.New("invalid status body")
	}
	headers, contents := feedNodes(bodies[0], "tweet-header"), feedChildren(bodies[0], "tweet-content")
	if len(headers) != 1 || len(contents) != 1 {
		return feedPost{}, errors.New("invalid status content")
	}
	users, dates := feedNodes(headers[0], "username"), feedNodes(headers[0], "tweet-date")
	if len(users) != 1 || users[0].tag != "a" || users[0].attrs["href"] != "/thsottiaux" || len(dates) != 1 {
		return feedPost{}, errors.New("unverified status author")
	}
	username, err := authoredFeedText(users[0])
	if err != nil || username != "@thsottiaux" {
		return feedPost{}, errors.New("unverified status username")
	}
	var dateLink *feedHTMLNode
	for _, child := range dates[0].children {
		if child.tag == "a" {
			if dateLink != nil {
				return feedPost{}, errors.New("ambiguous status permalink")
			}
			dateLink = child
		}
	}
	if dateLink == nil {
		return feedPost{}, errors.New("missing status permalink")
	}
	id, ok := c.statusID(dateLink.attrs["href"], true, true)
	if !ok {
		return feedPost{}, errors.New("invalid status permalink")
	}
	for _, link := range feedChildren(node, "tweet-link") {
		if linkedID, ok := c.statusID(link.attrs["href"], true, true); !ok || linkedID != id {
			return feedPost{}, errors.New("conflicting status permalink")
		}
	}
	date, err := parseFeedDate(dateLink.attrs["title"])
	if err != nil {
		return feedPost{}, err
	}
	text, err := authoredFeedText(contents[0])
	if err != nil || text == "" {
		return feedPost{}, errors.New("invalid status text")
	}
	return feedPost{ID: id, Text: text, PublishedAt: date}, nil
}

// A small bounded HTML reader keeps this worker standard-library-only. It is
// deliberately strict about nesting and duplicate attributes: unfamiliar or
// malformed status markup is incomplete context, never guessed ancestry.
type feedHTMLNode struct {
	tag      string
	attrs    map[string]string
	text     string
	children []*feedHTMLNode
}

func (n *feedHTMLNode) hasClass(class string) bool {
	for _, candidate := range strings.Fields(n.attrs["class"]) {
		if candidate == class {
			return true
		}
	}
	return false
}

func feedChildren(node *feedHTMLNode, class string) []*feedHTMLNode {
	var result []*feedHTMLNode
	for _, child := range node.children {
		if child.hasClass(class) {
			result = append(result, child)
		}
	}
	return result
}

func feedNodes(node *feedHTMLNode, class string) []*feedHTMLNode {
	var result []*feedHTMLNode
	for _, child := range node.children {
		if child.hasClass(class) {
			result = append(result, child)
		}
		result = append(result, feedNodes(child, class)...)
	}
	return result
}

func parseFeedHTML(raw string) (*feedHTMLNode, error) {
	return parseFeedHTMLFragment(raw, false)
}

func parseFeedHTMLFragment(raw string, description bool) (*feedHTMLNode, error) {
	if len(raw) > feedMaxStatusBytes || !utf8.ValidString(raw) {
		return nil, errors.New("invalid HTML size or encoding")
	}
	root := &feedHTMLNode{}
	stack := []*feedHTMLNode{root}
	nodes := 0
	for len(raw) > 0 {
		if nodes++; nodes > 30000 || len(stack) > 96 {
			return nil, errors.New("HTML complexity limit exceeded")
		}
		parent := stack[len(stack)-1]
		if raw[0] != '<' {
			end := strings.IndexByte(raw, '<')
			if end < 0 {
				end = len(raw)
			}
			parent.children = append(parent.children, &feedHTMLNode{text: html.UnescapeString(raw[:end])})
			raw = raw[end:]
			continue
		}
		if strings.HasPrefix(raw, "<!--") {
			end := strings.Index(raw[4:], "-->")
			if end < 0 {
				return nil, errors.New("unterminated HTML comment")
			}
			raw = raw[end+7:]
			continue
		}
		end, quote := 1, byte(0)
		for ; end < len(raw); end++ {
			ch := raw[end]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '\'' || ch == '"' {
				quote = ch
			} else if ch == '>' {
				break
			}
		}
		if end == len(raw) {
			return nil, errors.New("unterminated HTML tag")
		}
		body := strings.TrimSpace(raw[1:end])
		raw = raw[end+1:]
		if strings.HasPrefix(strings.ToLower(body), "!doctype ") {
			continue
		}
		closing := strings.HasPrefix(body, "/")
		if closing {
			body = strings.TrimSpace(body[1:])
		}
		self := strings.HasSuffix(body, "/")
		if self {
			body = strings.TrimSpace(body[:len(body)-1])
		}
		nameEnd := 0
		for nameEnd < len(body) && feedHTMLName(body[nameEnd]) {
			nameEnd++
		}
		if nameEnd == 0 {
			return nil, errors.New("invalid HTML tag")
		}
		tag := strings.ToLower(body[:nameEnd])
		attrs, err := feedHTMLAttrs(body[nameEnd:])
		if err != nil {
			return nil, err
		}
		if closing {
			if len(attrs) != 0 || len(stack) == 1 || parent.tag != tag {
				return nil, errors.New("unbalanced HTML tags")
			}
			stack = stack[:len(stack)-1]
			continue
		}
		node := &feedHTMLNode{tag: tag, attrs: attrs}
		// RSS quote/attachment appendices can contain malformed markup (the
		// real fixture has an unclosed cite). Stop at the appendix boundary,
		// before parsing any of it; status-page verification stays strict.
		if description && (tag == "hr" || tag == "blockquote" || node.hasClass("quote") ||
			node.hasClass("attachments") || node.hasClass("attachment") || node.hasClass("card")) {
			return root, nil
		}
		parent.children = append(parent.children, node)
		if self || strings.Contains(" area base br col embed hr img input link meta param source track wbr ", " "+tag+" ") {
			continue
		}
		stack = append(stack, node)
		if tag == "script" || tag == "style" || tag == "textarea" {
			end := strings.Index(strings.ToLower(raw), "</"+tag)
			if end < 0 {
				return nil, errors.New("unterminated raw HTML element")
			}
			raw = raw[end:]
		}
	}
	if len(stack) != 1 {
		return nil, errors.New("unclosed HTML tags")
	}
	return root, nil
}

func feedHTMLName(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == ':'
}

func feedHTMLAttrs(raw string) (map[string]string, error) {
	attrs := make(map[string]string)
	for raw = strings.TrimSpace(raw); raw != ""; raw = strings.TrimSpace(raw) {
		end := 0
		for end < len(raw) && feedHTMLName(raw[end]) {
			end++
		}
		if end == 0 {
			return nil, errors.New("invalid HTML attribute")
		}
		name := strings.ToLower(raw[:end])
		if _, exists := attrs[name]; exists {
			return nil, errors.New("duplicate HTML attribute")
		}
		raw = strings.TrimSpace(raw[end:])
		value := ""
		if strings.HasPrefix(raw, "=") {
			raw = strings.TrimSpace(raw[1:])
			if raw == "" {
				return nil, errors.New("missing HTML attribute value")
			}
			if raw[0] == '\'' || raw[0] == '"' {
				end := strings.IndexByte(raw[1:], raw[0])
				if end < 0 {
					return nil, errors.New("unterminated HTML attribute")
				}
				value, raw = raw[1:end+1], raw[end+2:]
			} else {
				end := strings.IndexAny(raw, " \t\r\n")
				if end < 0 {
					end = len(raw)
				}
				value, raw = raw[:end], raw[end:]
			}
		}
		attrs[name] = html.UnescapeString(value)
	}
	return attrs, nil
}

func authoredFeedText(node *feedHTMLNode) (string, error) {
	var out strings.Builder
	var visit func(*feedHTMLNode) bool
	visit = func(n *feedHTMLNode) bool {
		if n.tag == "hr" {
			return false
		}
		if strings.Contains(" blockquote script style iframe object embed svg canvas form button input textarea select figure figcaption footer ", " "+n.tag+" ") && n.tag != "" {
			return true
		}
		for _, class := range []string{"quote", "quote-text", "attachment", "attachments", "card", "article-card", "poll", "alt-text", "community-note", "media-tag-block"} {
			if n.hasClass(class) {
				return true
			}
		}
		if _, hidden := n.attrs["hidden"]; hidden || n.attrs["aria-hidden"] == "true" {
			return true
		}
		out.WriteString(n.text)
		block := n.tag == "p" || n.tag == "div" || n.tag == "br" || n.tag == "li"
		if block {
			out.WriteByte('\n')
		}
		for _, child := range n.children {
			if !visit(child) {
				return false
			}
		}
		if block {
			out.WriteByte('\n')
		}
		return true
	}
	visit(node)
	text := strings.Join(strings.Fields(out.String()), " ")
	if utf8.RuneCountInString(text) > feedMaxTextRunes {
		return "", fmt.Errorf("authored post exceeds %d rune limit", feedMaxTextRunes)
	}
	for _, ch := range text {
		if unicode.IsControl(ch) {
			return "", errors.New("control character in authored post")
		}
	}
	return text, nil
}

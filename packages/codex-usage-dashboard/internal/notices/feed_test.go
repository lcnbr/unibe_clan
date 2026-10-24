package notices

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	feedTestID       = "2113492502355562875"
	feedTestParentID = "2113492187770175603"
	feedTestRootID   = "2113162277688070445"
	feedTestDate     = "Fri, 23 Oct 2026 04:47:34 GMT"
	feedTestText     = "Landing tomorrow before 10am PST together with a small ship."
)

var feedTestNow = time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

func feedTestRSS(items string) string {
	return `<?xml version="1.0"?><rss xmlns:dc="http://purl.org/dc/elements/1.1/" version="2.0"><channel><ttl>40</ttl>` + items + `</channel></rss>`
}

func feedTestItem(id, author, title, description, link, date string) string {
	return `<item><title>` + html.EscapeString(title) + `</title><dc:creator>` + html.EscapeString(author) +
		`</dc:creator><description><![CDATA[` + description + `]]></description><pubDate>` + html.EscapeString(date) +
		`</pubDate><guid isPermaLink="false">` + html.EscapeString(id) + `</guid><link>` + html.EscapeString(link) + `</link></item>`
}

func feedTestReply() string {
	return feedTestItem(feedTestID, "@thsottiaux", "R to @thsottiaux: "+feedTestText,
		"<p>"+feedTestText+"</p>", "http://nitter.mie.foundation/thsottiaux/status/"+feedTestID+"#m", feedTestDate)
}

func feedTestClient(t *testing.T) *feedClient {
	t.Helper()
	c, err := newFeedClient("")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFeedFixture(t *testing.T) {
	// Public RSS captured 2026-10-24; keep the capture in the package so this
	// regression runs in CI and does not depend on the parent's scratch files.
	body, err := os.ReadFile("testdata/tibo-replies.xml")
	if err != nil {
		t.Fatal(err)
	}
	result, err := feedTestClient(t).parseRSS(body, feedTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posts) != strings.Count(string(body), "<item>") || result.TTL != 40*time.Minute {
		t.Fatalf("fixture coverage: posts=%d ttl=%v", len(result.Posts), result.TTL)
	}
	posts := make(map[string]feedPost)
	for _, post := range result.Posts {
		posts[post.ID] = post
		if post.ParentID != "" || len(post.Context) != 0 {
			t.Fatal("RSS must not infer parents")
		}
		if post.PublishedAt.Location() != time.UTC {
			t.Fatal("publication must be UTC")
		}
	}
	if post := posts[feedTestID]; !post.Reply || post.Text != feedTestText {
		t.Fatalf("reply: %+v", post)
	}
	if post := posts["2113771215433392478"]; post.Text != "Fun game" {
		t.Fatal("non-reset posts were filtered")
	}
	if post := posts["2112712984644784534"]; strings.Contains(post.Text, "You can now choose") || !strings.Contains(post.Text, "Day 16/") {
		t.Fatalf("quote contaminated authored text: %q", post.Text)
	}
	if post := posts["2112432076767289678"]; post.Text != "Day 15/ Nevermind, we're still cooking... and reset. Enjoy." {
		t.Fatalf("same-author quoted tweet contaminated text: %q", post.Text)
	}
}

func TestFeedAuthorRetweetAndPermalinkValidation(t *testing.T) {
	c := feedTestClient(t)
	goodLink := "http://nitter.mie.foundation/thsottiaux/status/" + feedTestID + "#m"
	tests := []struct{ name, id, author, title, link, date string }{
		{"other author", feedTestID, "@other", "ordinary text", goodLink, feedTestDate},
		{"retweet", feedTestID, "@thsottiaux", "RT by @thsottiaux: reset", goodLink, feedTestDate},
		{"retweet at", feedTestID, "@thsottiaux", "RT @other: reset", goodLink, feedTestDate},
		{"retweet colon", feedTestID, "@thsottiaux", "RT: reset", goodLink, feedTestDate},
		{"id mismatch", feedTestParentID, "@thsottiaux", "reset", goodLink, feedTestDate},
		{"bad numeric id", "2113492502oops", "@thsottiaux", "reset", goodLink, feedTestDate},
		{"short id", "123", "@thsottiaux", "reset", "https://xxcancel.com/thsottiaux/status/123", feedTestDate},
		{"foreign path", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "/thsottiaux/", "/other/", 1), feedTestDate},
		{"foreign host", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "nitter.mie.foundation", "evil.example", 1), feedTestDate},
		{"suffix host", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "nitter.mie.foundation", "nitter.mie.foundation.evil.example", 1), feedTestDate},
		{"userinfo", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "http://", "http://evil@", 1), feedTestDate},
		{"extra status segment", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "#m", "/photo/1", 1), feedTestDate},
		{"query", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "#m", "?parent="+feedTestParentID, 1), feedTestDate},
		{"encoded path", feedTestID, "@thsottiaux", "reset", strings.Replace(goodLink, "/thsottiaux/", "/%74hsottiaux/", 1), feedTestDate},
		{"relative RSS link", feedTestID, "@thsottiaux", "reset", "/thsottiaux/status/" + feedTestID, feedTestDate},
		{"future date", feedTestID, "@thsottiaux", "reset", goodLink, "Sun, 25 Oct 2026 04:47:34 GMT"},
		{"invalid date", feedTestID, "@thsottiaux", "reset", goodLink, "tomorrow"},
		{"unknown timezone", feedTestID, "@thsottiaux", "reset", goodLink, "Fri, 23 Oct 2026 04:47:34 XYZ"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item := feedTestItem(test.id, test.author, test.title, "<p>reset</p>", test.link, test.date)
			result, err := c.parseRSS([]byte(feedTestRSS(item)), feedTestNow)
			if err != nil || len(result.Posts) != 0 {
				t.Fatalf("accepted invalid item: %+v, %v", result, err)
			}
		})
	}
	t.Run("namespace required", func(t *testing.T) {
		raw := strings.ReplaceAll(feedTestRSS(feedTestReply()), "dc:creator", "creator")
		result, err := c.parseRSS([]byte(raw), feedTestNow)
		if err != nil || len(result.Posts) != 0 {
			t.Fatalf("unverified creator accepted: %+v, %v", result, err)
		}
	})
	t.Run("duplicate creator", func(t *testing.T) {
		raw := strings.Replace(feedTestRSS(feedTestReply()), "</dc:creator>", "</dc:creator><dc:creator>@thsottiaux</dc:creator>", 1)
		result, err := c.parseRSS([]byte(raw), feedTestNow)
		if err != nil || len(result.Posts) != 0 {
			t.Fatalf("ambiguous creator accepted: %+v, %v", result, err)
		}
	})
}

func TestFeedNormalizedAuthoredText(t *testing.T) {
	description := `<p>It's &amp; &lt;safe&gt; <a href="https://example.com">A</a><br> B&nbsp; C &amp;amp;</p>` +
		`<div class="attachments"><p>attachment reset</p><img alt="credits tomorrow"></div>` +
		`<blockquote><b>Somebody (@other)</b><p>quoted reset</p></blockquote>` +
		`<div class="quote"><div>same-author quote</div></div>` +
		`<script>if (x < 1) { fake = "reset"; }</script><style>.fake { content: "reset"; }</style>` +
		`<footer>embedded footer</footer><p hidden>hidden reset</p><hr><p>embedded content after quote separator</p>`
	item := feedTestItem(feedTestID, "@thsottiaux", "Unrelated title must not be the text", description,
		"https://xxcancel.com/thsottiaux/status/"+feedTestID, feedTestDate)
	result, err := feedTestClient(t).parseRSS([]byte(feedTestRSS(item)), feedTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Posts) != 1 || result.Posts[0].Text != "It's & <safe> A B C &amp;" {
		t.Fatalf("unexpected normalized authored text: %+v", result.Posts)
	}
}

func TestFeedParsingBoundsAndDuplicates(t *testing.T) {
	c := feedTestClient(t)
	for name, raw := range map[string]string{
		"body":                  strings.Repeat(" ", feedMaxBytes+1),
		"post count":            feedTestRSS(strings.Repeat(feedTestReply(), feedMaxPosts+1)),
		"text":                  feedTestRSS(strings.Replace(feedTestReply(), "<p>"+feedTestText+"</p>", "<p>"+strings.Repeat("é", feedMaxTextRunes+1)+"</p>", 1)),
		"trailing root":         feedTestRSS(feedTestReply()) + "<rss/>",
		"truncated XML":         feedTestRSS(feedTestReply())[:100],
		"wrong root":            "<feed><channel/></feed>",
		"multiple channels":     "<rss><channel/><channel/></rss>",
		"conflicting duplicate": feedTestRSS(feedTestReply() + strings.Replace(feedTestReply(), "<p>"+feedTestText+"</p>", "<p>changed</p>", 1)),
		"HTML depth":            feedTestRSS(strings.Replace(feedTestReply(), "<p>"+feedTestText+"</p>", strings.Repeat("<div>", 100)+"text"+strings.Repeat("</div>", 100), 1)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := c.parseRSS([]byte(raw), feedTestNow); err == nil {
				t.Fatal("expected parsing error")
			}
		})
	}
	result, err := c.parseRSS([]byte(feedTestRSS(feedTestReply()+feedTestReply())), feedTestNow)
	if err != nil || len(result.Posts) != 1 {
		t.Fatalf("identical deduplication: %+v, %v", result, err)
	}
	for _, ttl := range []string{"-1", "99999999999999999", "tomorrow"} {
		raw := strings.Replace(feedTestRSS(feedTestReply()), "<ttl>40</ttl>", "<ttl>"+ttl+"</ttl>", 1)
		result, err := c.parseRSS([]byte(raw), feedTestNow)
		if err != nil || result.TTL != feedDefaultTTL {
			t.Fatalf("invalid TTL handling: %v, %v", result.TTL, err)
		}
	}
}

func TestValidPostID(t *testing.T) {
	for _, id := range []string{feedTestID, "0123456789", strings.Repeat("9", 25)} {
		if !validPostID(id) {
			t.Fatalf("valid ID rejected: %q", id)
		}
	}
	for _, id := range []string{"", "123456789", strings.Repeat("9", 26), "1234567890\n", "123456789x", "+1234567890", "１２３４５６７８９０"} {
		if validPostID(id) {
			t.Fatalf("invalid ID accepted: %q", id)
		}
	}
}

func TestFeedProductionURLPolicy(t *testing.T) {
	for _, raw := range []string{"", defaultFeedURL, "https://xxcancel.com/thsottiaux/with_replies/rss", "https://nitter.mie.foundation:443/thsottiaux/rss"} {
		if _, err := newFeedClient(raw); err != nil {
			t.Fatalf("trusted URL rejected %q: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"http://nitter.mie.foundation/thsottiaux/rss", "http://127.0.0.1:1234/rss", "http://localhost/rss", "https://127.0.0.1/rss",
		"https://evil.example/rss", "https://xxcancel.com.evil.example/rss", "https://nitter.mie.foundation:444/rss",
		"https://user:password@nitter.mie.foundation/rss", "https://nitter.mie.foundation/rss#x", "/rss", "file:///tmp/feed.xml", "https://[::1]/rss",
	} {
		if _, err := newFeedClient(raw); err == nil {
			t.Fatalf("untrusted URL accepted: %q", raw)
		}
	}
	if _, err := newFeedClientWithTestTransport("http://example.com/rss", http.DefaultTransport); err == nil {
		t.Fatal("test hook permits remote HTTP")
	}
	if _, err := newFeedClientWithTestTransport("http://localhost/rss", nil); err == nil {
		t.Fatal("test hook requires injection")
	}
}

func feedTestLocalClient(t *testing.T, server *httptest.Server) *feedClient {
	t.Helper()
	c, err := newFeedClientWithTestTransport(server.URL+"/thsottiaux/with_replies/rss", server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFeedHTTPCache(t *testing.T) {
	const modified = "Fri, 23 Oct 2026 04:47:34 GMT"
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
				t.Error("unexpected first-request validators")
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Last-Modified", modified)
			io.WriteString(w, feedTestRSS(feedTestReply()))
			return
		}
		if r.Header.Get("If-None-Match") != `"v1"` || r.Header.Get("If-Modified-Since") != modified {
			t.Error("validators missing")
		}
		w.Header().Set("ETag", `"v2"`)
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	c := feedTestLocalClient(t, server)
	first, err := c.fetch(context.Background(), "", "")
	if err != nil || len(first.Posts) != 1 || first.NotModified || first.ETag != `"v1"` || first.LastModified != modified || first.TTL != 40*time.Minute {
		t.Fatalf("first fetch: %+v, %v", first, err)
	}
	second, err := c.fetch(context.Background(), first.ETag, first.LastModified)
	if err != nil || !second.NotModified || second.Posts == nil || len(second.Posts) != 0 || second.ETag != `"v2"` || second.LastModified != modified {
		t.Fatalf("cached fetch: %+v, %v", second, err)
	}
}

type feedTestRoundTripper func(*http.Request) (*http.Response, error)

func (f feedTestRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// This transport keeps logical HTTPS URLs in requests while directing all I/O
// to a local httptest server. No test sends requests to the public service.
func feedTestMappedTransport(server *httptest.Server, hosts *[]string) http.RoundTripper {
	return feedTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		if hosts != nil {
			*hosts = append(*hosts, req.URL.Host)
		}
		local := req.Clone(req.Context())
		localURL := *req.URL
		target, _ := url.Parse(server.URL)
		localURL.Scheme, localURL.Host = target.Scheme, target.Host
		local.URL, local.Host = &localURL, target.Host
		return server.Client().Transport.RoundTrip(local)
	})
}

func TestFeedHTTPRedirects(t *testing.T) {
	for _, test := range []struct {
		name, target string
		allowed      bool
	}{
		{"trusted", "https://xxcancel.com/redirected", true},
		{"foreign", "https://evil.example/redirected", false},
		{"downgrade", "http://xxcancel.com/redirected", false},
		{"port", "https://xxcancel.com:8443/redirected", false},
		{"credentials", "https://u:p@xxcancel.com/redirected", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/redirected" {
					http.Redirect(w, r, test.target, http.StatusFound)
					return
				}
				io.WriteString(w, feedTestRSS(feedTestReply()))
			}))
			defer server.Close()
			var hosts []string
			c, err := newFeedClientWithTestTransport(defaultFeedURL, feedTestMappedTransport(server, &hosts))
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.fetch(context.Background(), "", "")
			if (err == nil) != test.allowed {
				t.Fatalf("allowed=%v got %v", test.allowed, err)
			}
			if !test.allowed && len(hosts) != 1 {
				t.Fatalf("followed unsafe redirect: %v", hosts)
			}
			if test.allowed && !reflect.DeepEqual(hosts, []string{"nitter.mie.foundation", "xxcancel.com"}) {
				t.Fatalf("hosts: %v", hosts)
			}
		})
	}
	t.Run("redirect bound", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			http.Redirect(w, r, "/loop", http.StatusFound)
		}))
		defer server.Close()
		_, err := feedTestLocalClient(t, server).fetch(context.Background(), "", "")
		if err == nil || requests != 4 {
			t.Fatalf("unbounded redirects: requests=%d err=%v", requests, err)
		}
	})
}

func TestFeedHTTPBoundsAndFailure(t *testing.T) {
	for _, test := range []string{"declared size", "streamed size", "upstream status", "unsolicited 304"} {
		t.Run(test, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch test {
				case "declared size":
					w.Header().Set("Content-Length", fmt.Sprint(feedMaxBytes+1))
				case "streamed size":
					w.(http.Flusher).Flush()
					io.WriteString(w, strings.Repeat("x", feedMaxBytes+1))
				case "upstream status":
					w.WriteHeader(503)
					io.WriteString(w, "PRIVATE_UPSTREAM_FAILURE")
				case "unsolicited 304":
					w.WriteHeader(304)
				}
			}))
			defer server.Close()
			_, err := feedTestLocalClient(t, server).fetch(context.Background(), "", "")
			if err == nil || strings.Contains(err.Error(), "PRIVATE_UPSTREAM_FAILURE") {
				t.Fatalf("invalid error: %v", err)
			}
		})
	}
	t.Run("validator injection", func(t *testing.T) {
		c := feedTestClient(t)
		c.http.Transport = feedTestRoundTripper(func(*http.Request) (*http.Response, error) {
			t.Fatal("invalid validator reached transport")
			return nil, nil
		})
		if _, err := c.fetch(context.Background(), "a\r\nInjected: value", ""); err == nil {
			t.Fatal("accepted validator injection")
		}
	})
	t.Run("deadline", func(t *testing.T) {
		c := feedTestClient(t)
		c.http.Transport = feedTestRoundTripper(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, err := c.fetch(ctx, "", ""); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline not honored: %v", err)
		}
		if c.http.Timeout != feedRequestTimeout {
			t.Fatal("missing client timeout")
		}
	})
}

// These fragments reproduce Nitter's status renderer, including the otherwise
// unclassed wrapper around tweet-header and the separate before/main/after areas.
func feedTestStatus(id, author, text, date string, main bool) string {
	link := "/" + author + "/status/" + id + "#m"
	prefix := ""
	if !main {
		prefix = `<a class="tweet-link" href="` + link + `"></a>`
	}
	return `<div class="timeline-item" data-username="` + author + `">` + prefix + `<div class="tweet-body"><div><div class="tweet-header">` +
		`<div class="tweet-name-row"><a class="username" href="/` + author + `">@` + author + `</a>` +
		`<span class="tweet-date"><a href="` + link + `" title="` + date + `">date</a></span></div></div></div>` +
		`<div class="tweet-content media-body">` + text + `</div></div></div>`
}

func feedTestMainStatus() string {
	return feedTestStatus(feedTestID, "thsottiaux", feedTestText, "Oct 23, 2026 · 4:47 AM UTC", true)
}

func feedTestParentStatus() string {
	return feedTestStatus(feedTestParentID, "thsottiaux", "Codex quota reset tomorrow.", "Oct 23, 2026 · 4:46 AM UTC", false)
}

func feedTestConversation(before, main, extra string) string {
	return `<!DOCTYPE html><html><head><title>Untrusted page title</title></head><body><div class="conversation"><div class="main-thread">` +
		`<div class="before-tweet thread-line">` + before + `</div><div class="main-tweet" id="m">` + main + `</div>` +
		`<div class="after-tweet thread-line">` + extra + `</div></div>` +
		`<div class="replies">` + extra + `</div><div class="related-tweets">` + extra + `</div></div></body></html>`
}

func feedTestPost() feedPost {
	date, _ := time.Parse(time.RFC1123, feedTestDate)
	return feedPost{ID: feedTestID, Text: feedTestText, PublishedAt: date.UTC(), Reply: true}
}

func TestFeedVerifiedContext(t *testing.T) {
	root := feedTestStatus(feedTestRootID, "thsottiaux", "An upcoming Codex quota reset.", "Oct 22, 2026 · 6:55 AM UTC", false)
	neighbor := feedTestStatus("2113838156193894447", "thsottiaux", "unrelated newer post", "Oct 24, 2026 · 3:41 AM UTC", false)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/thsottiaux/status/"+feedTestID {
			t.Errorf("unexpected context path %q", r.URL.Path)
		}
		io.WriteString(w, feedTestConversation(root+feedTestParentStatus(), feedTestMainStatus(), neighbor))
	}))
	defer server.Close()
	ancestors, err := feedTestLocalClient(t, server).context(context.Background(), feedTestPost())
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || len(ancestors) != 2 {
		t.Fatalf("context bounds: requests=%d posts=%+v", requests, ancestors)
	}
	if ancestors[0].ID != feedTestParentID || ancestors[0].ParentID != feedTestRootID || !ancestors[0].Reply ||
		ancestors[1].ID != feedTestRootID || ancestors[1].ParentID != "" || ancestors[1].Reply {
		t.Fatalf("incorrect verified linkage: %+v", ancestors)
	}
	if ancestors[0].Text != "Codex quota reset tomorrow." {
		t.Fatal("wrong parent text")
	}
}

func TestFeedCapturedVerifiedThread(t *testing.T) {
	body, err := os.ReadFile("testdata/tibo-upcoming-thread.html")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	defer server.Close()
	ancestors, err := feedTestLocalClient(t, server).context(context.Background(), feedTestPost())
	if err != nil {
		t.Fatal(err)
	}
	if len(ancestors) != 1 || ancestors[0].ID != feedTestParentID || !strings.Contains(ancestors[0].Text, "But yes… that’s a reset!") {
		t.Fatalf("captured chain not verified: %+v", ancestors)
	}
}

func TestFeedContextFailsClosed(t *testing.T) {
	good := feedTestConversation(feedTestParentStatus(), feedTestMainStatus(), "")
	foreign := feedTestStatus(feedTestParentID, "other", "Codex quota reset tomorrow.", "Oct 23, 2026 · 4:46 AM UTC", false)
	tests := map[string]string{
		"generic author and title":    `<html><head><title>Tibo: Codex reset tomorrow</title></head><body><a href="/thsottiaux">@thsottiaux</a>` + feedTestParentStatus() + `</body></html>`,
		"neighboring timeline":        `<div class="timeline">` + feedTestParentStatus() + feedTestMainStatus() + `</div>`,
		"after and replies only":      feedTestConversation("", feedTestMainStatus(), feedTestParentStatus()),
		"foreign parent":              feedTestConversation(foreign, feedTestMainStatus(), ""),
		"foreign grandparent":         feedTestConversation(foreign+feedTestParentStatus(), feedTestMainStatus(), ""),
		"quoted parent only":          feedTestConversation(`<div class="quote">`+feedTestParentStatus()+`</div>`, feedTestMainStatus(), ""),
		"missing ancestor":            feedTestConversation(`<div class="timeline-item unavailable" data-username="thsottiaux"></div>`, feedTestMainStatus(), ""),
		"gap in chain":                feedTestConversation(feedTestParentStatus()+`<div class="timeline-item unavailable"></div>`, feedTestMainStatus(), ""),
		"bare gap marker":             feedTestConversation(feedTestParentStatus()+`<div class="show-more"><a href="/more">Load missing posts</a></div>`, feedTestMainStatus(), ""),
		"gap between before and main": strings.Replace(good, `<div class="main-tweet"`, `<a class="more-replies" href="/more">Show more</a><div class="main-tweet"`, 1),
		"wrong main id":               strings.Replace(good, `<div class="main-tweet" id="m">`, `<div class="main-tweet" id="x">`, 1),
		"wrong main text":             strings.Replace(good, feedTestText, "different text", 1),
		"wrong main date":             strings.Replace(good, "4:47 AM UTC", "5:47 AM UTC", 1),
		"wrong author marker":         strings.Replace(good, `data-username="thsottiaux"`, `data-username="other"`, 1),
		"wrong author link":           strings.Replace(good, `href="/thsottiaux">@thsottiaux`, `href="/other">@thsottiaux`, 1),
		"retweet parent":              strings.Replace(good, `<div class="tweet-header">`, `<div class="retweet-header">retweeted</div><div class="tweet-header">`, 1),
		"cross-host permalink":        strings.ReplaceAll(good, `href="/thsottiaux/status/`+feedTestParentID, `href="https://xxcancel.com/thsottiaux/status/`+feedTestParentID),
		"conflicting permalink":       strings.Replace(good, `class="tweet-link" href="/thsottiaux/status/`+feedTestParentID, `class="tweet-link" href="/thsottiaux/status/`+feedTestRootID, 1),
		"duplicate ancestor":          feedTestConversation(feedTestParentStatus()+feedTestParentStatus(), feedTestMainStatus(), ""),
		"cycle":                       feedTestConversation(feedTestStatus(feedTestID, "thsottiaux", feedTestText, "Oct 23, 2026 · 4:47 AM UTC", false), feedTestMainStatus(), ""),
		"future ancestor":             strings.Replace(good, "4:46 AM UTC", "5:46 AM UTC", 1),
		"ambiguous conversations":     good + good,
		"malformed nesting":           strings.Replace(good, `</span>`, `</div>`, 1),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, raw) }))
			defer server.Close()
			post := feedTestPost()
			before := post
			ancestors, err := feedTestLocalClient(t, server).context(context.Background(), post)
			if err == nil || len(ancestors) != 0 {
				t.Fatalf("unverified context accepted: %+v, %v", ancestors, err)
			}
			if !reflect.DeepEqual(post, before) {
				t.Fatal("failed context changed input reply")
			}
		})
	}
}

func TestFeedContextBoundAndRedirectPolicy(t *testing.T) {
	t.Run("at most four ancestors", func(t *testing.T) {
		var before string
		for i := 0; i < 8; i++ {
			before += feedTestStatus(fmt.Sprint(2113000000000000000+int64(i)), "thsottiaux", fmt.Sprint("post ", i), "Oct 22, 2026 · 6:55 AM UTC", false)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, feedTestConversation(before, feedTestMainStatus(), ""))
		}))
		defer server.Close()
		ancestors, err := feedTestLocalClient(t, server).context(context.Background(), feedTestPost())
		if err != nil || len(ancestors) != 4 || ancestors[0].Text != "post 7" || ancestors[3].Text != "post 4" ||
			!ancestors[3].Reply || ancestors[3].ParentID != "" {
			t.Fatalf("incorrect bounded chain: %+v, %v", ancestors, err)
		}
	})
	t.Run("context redirects stay on original host", func(t *testing.T) {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			http.Redirect(w, r, "https://xxcancel.com/thsottiaux/status/"+feedTestID, http.StatusFound)
		}))
		defer server.Close()
		c, err := newFeedClientWithTestTransport(defaultFeedURL, feedTestMappedTransport(server, nil))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.context(context.Background(), feedTestPost()); err == nil || requests != 1 {
			t.Fatalf("cross-host context redirect followed: requests=%d err=%v", requests, err)
		}
	})
	t.Run("non-reply skips fetching", func(t *testing.T) {
		c := feedTestClient(t)
		c.http.Transport = feedTestRoundTripper(func(*http.Request) (*http.Response, error) { t.Fatal("non-reply fetched context"); return nil, nil })
		post := feedTestPost()
		post.Reply = false
		ancestors, err := c.context(context.Background(), post)
		if err != nil || ancestors == nil || len(ancestors) != 0 {
			t.Fatalf("non-reply context: %+v, %v", ancestors, err)
		}
	})
	t.Run("status size bound", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(feedMaxStatusBytes+1))
		}))
		defer server.Close()
		if _, err := feedTestLocalClient(t, server).context(context.Background(), feedTestPost()); err == nil {
			t.Fatal("oversized status accepted")
		}
	})
}

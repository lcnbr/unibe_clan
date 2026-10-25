package notices

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	quoteTestCurrentID = "2114237083652882932"
	quoteTestTargetID  = "2114200291319124163"
	quoteTestRootID    = "2114200152701575656"
	quoteTestText      = "It is all propagated. Enjoy some mad codexing tomorrow. Fun week ahead too."
)

func quoteTestPost() feedPost {
	return feedPost{ID: quoteTestCurrentID, Text: quoteTestText, PublishedAt: time.Date(2026, 10, 25, 6, 6, 16, 0, time.UTC)}
}

func quoteTestStatus(id, author, text, date, appendix string) string {
	return strings.TrimSuffix(feedTestStatus(id, author, text, date, true), "</div></div>") + appendix + "</div></div>"
}

func quoteTestCard(href string) string {
	return `<div class="quote quote-big"><a class="quote-link" href="` + html.EscapeString(href) + `"></a>` +
		`<div class="tweet-name-row"><a class="username" href="/thsottiaux">@thsottiaux</a></div>` +
		`<div class="replying-to">Replying to @thsottiaux</div><div class="quote-text">Unverified inline text</div></div>`
}

func quoteTestCurrent(appendix string) string {
	return quoteTestStatus(quoteTestCurrentID, "thsottiaux", quoteTestText, "Oct 25, 2026 · 6:06 AM UTC", appendix)
}

func quoteTestTarget(appendix string) string {
	return quoteTestStatus(quoteTestTargetID, "thsottiaux", "By midnight PST", "Oct 25, 2026 · 3:40 AM UTC", appendix)
}

func quoteTestPage(before, main, extra string) string {
	page := feedTestConversation(before, main, extra)
	if before == "" {
		page = strings.Replace(page, `<div class="before-tweet thread-line"></div>`, "", 1)
	}
	return page
}

func TestFeedQuoteContextPropagatedSelfQuote(t *testing.T) {
	// Reduced public 2026-10-25 markup: the current main tweet has a quote
	// card, while "By midnight PST" has a before-tweet but no replying-to.
	root := feedTestStatus(quoteTestRootID, "thsottiaux", "Day 20/ Rest and reset", "Oct 25, 2026 · 3:39 AM UTC", false)
	currentPage := quoteTestPage("", quoteTestCurrent(quoteTestCard("/thsottiaux/status/"+quoteTestTargetID+"#m")), "")
	// The target's own quote must never cause another fetch.
	targetPage := quoteTestPage(root, quoteTestTarget(quoteTestCard("/thsottiaux/status/"+feedTestID+"#m")), "")
	for _, reply := range []bool{false, true} {
		t.Run(map[bool]string{false: "root", true: "reply"}[reply], func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/thsottiaux/status/" + quoteTestCurrentID:
					io.WriteString(w, currentPage)
				case "/thsottiaux/status/" + quoteTestTargetID:
					io.WriteString(w, targetPage)
				default:
					t.Errorf("unexpected quote fetch: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			c := feedTestLocalClient(t, server)
			// RSS continues to discard quote appendices, including self-quotes.
			item := feedTestItem(quoteTestCurrentID, "@thsottiaux", quoteTestText,
				"<p>"+quoteTestText+"</p><hr><blockquote>By midnight PST; Day 20/ Rest and reset",
				server.URL+"/thsottiaux/status/"+quoteTestCurrentID, "Sun, 25 Oct 2026 06:06:16 GMT")
			feed, err := c.parseRSS([]byte(feedTestRSS(item)), quoteTestPost().PublishedAt.Add(time.Hour))
			if err != nil || len(feed.Posts) != 1 || feed.Posts[0].Text != quoteTestText || feed.Posts[0].Reply {
				t.Fatalf("RSS quote appendix was not stripped: %+v, %v", feed, err)
			}
			post := feed.Posts[0]
			post.Reply = reply
			before := post
			quoted, err := c.quoteContext(context.Background(), post)
			if err != nil || quoted == nil {
				t.Fatalf("missing verified self-quote: %+v, %v", quoted, err)
			}
			if quoted.ID != quoteTestTargetID || quoted.Text != "By midnight PST" || !quoted.Reply ||
				quoted.ParentID != quoteTestRootID || len(quoted.Context) != 1 ||
				quoted.Context[0].ID != quoteTestRootID || quoted.Context[0].Text != "Day 20/ Rest and reset" || quoted.Context[0].Reply {
				t.Fatalf("incorrect quote ancestry: %+v", quoted)
			}
			if !quoted.PublishedAt.Equal(time.Date(2026, 10, 25, 3, 40, 0, 0, time.UTC)) || !reflect.DeepEqual(post, before) {
				t.Fatalf("wrong publication or mutated input: quoted=%+v post=%+v", quoted, post)
			}
			wantPaths := []string{"/thsottiaux/status/" + quoteTestCurrentID, "/thsottiaux/status/" + quoteTestTargetID, "/thsottiaux/status/" + quoteTestTargetID}
			if !reflect.DeepEqual(paths, wantPaths) {
				t.Fatalf("quote fetch bounds: got %v want %v", paths, wantPaths)
			}
		})
	}
}

func TestFeedQuoteContextMainQuoteOnly(t *testing.T) {
	own := quoteTestCard("/thsottiaux/status/" + quoteTestTargetID + "#m")
	foreign := quoteTestCard("/other/status/" + quoteTestTargetID + "#m")
	tests := map[string]string{
		"no quote":                  quoteTestPage("", quoteTestCurrent(""), ""),
		"foreign quote":             quoteTestPage("", quoteTestCurrent(foreign), ""),
		"foreign with nested own":   quoteTestPage("", quoteTestCurrent(strings.Replace(foreign, `</div>`, own+`</div>`, 1)), ""),
		"nested own card only":      quoteTestPage("", quoteTestCurrent(`<div class="quote">`+own+`</div>`), ""),
		"attachment quote":          quoteTestPage("", quoteTestCurrent(`<div class="attachments">`+own+`</div>`), ""),
		"unwrapped quote link":      quoteTestPage("", quoteTestCurrent(`<a class="quote-link" href="/thsottiaux/status/`+quoteTestTargetID+`#m"></a>`), ""),
		"ancestor quote":            quoteTestPage(feedTestStatus(quoteTestRootID, "thsottiaux", "earlier", "Oct 25, 2026 · 3:39 AM UTC", false)+own, quoteTestCurrent(""), ""),
		"after and reply quote":     quoteTestPage("", quoteTestCurrent(""), own),
		"link inside tweet content": quoteTestPage("", strings.Replace(quoteTestCurrent(""), quoteTestText, quoteTestText+`<a class="quote-link" href="/thsottiaux/status/`+quoteTestTargetID+`#m"></a>`, 1), ""),
	}
	for name, page := range tests {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				io.WriteString(w, page)
			}))
			defer server.Close()
			quoted, err := feedTestLocalClient(t, server).quoteContext(context.Background(), quoteTestPost())
			if err != nil || quoted != nil || requests != 1 {
				t.Fatalf("non-main or foreign quote followed: %+v, %v, requests=%d", quoted, err, requests)
			}
		})
	}
}

func TestFeedQuoteContextVerifiesCurrent(t *testing.T) {
	main := quoteTestCurrent(quoteTestCard("/thsottiaux/status/" + quoteTestTargetID + "#m"))
	good := quoteTestPage("", main, "")
	tests := map[string]string{
		"wrong ID":       strings.ReplaceAll(good, quoteTestCurrentID, quoteTestRootID),
		"foreign author": strings.ReplaceAll(good, "thsottiaux", "other"),
		"wrong text":     strings.Replace(good, quoteTestText, "different authored text", 1),
		"wrong minute":   strings.Replace(good, "6:06 AM UTC", "6:07 AM UTC", 1),
		"wrong main ID":  strings.Replace(good, `id="m"`, `id="other"`, 1),
		"ambiguous page": good + good,
		"outside main":   `<div class="timeline">` + main + `</div>`,
		"malformed HTML": strings.TrimSuffix(good, "</html>"),
	}
	for name, page := range tests {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				io.WriteString(w, page)
			}))
			defer server.Close()
			quoted, err := feedTestLocalClient(t, server).quoteContext(context.Background(), quoteTestPost())
			if err == nil || quoted != nil || requests != 1 {
				t.Fatalf("unverified current accepted: %+v, %v, requests=%d", quoted, err, requests)
			}
		})
	}
}

func TestFeedQuoteContextTargetFailureIsIDOnly(t *testing.T) {
	current := quoteTestPage("", quoteTestCurrent(quoteTestCard("/thsottiaux/status/"+quoteTestTargetID+"#m")), "")
	root := feedTestStatus(quoteTestRootID, "thsottiaux", "Day 20/ Rest and reset", "Oct 25, 2026 · 3:39 AM UTC", false)
	good := quoteTestPage("", quoteTestTarget(""), "")
	tests := []struct {
		name, page string
		status     int
		thirdFails bool
		requests   int
	}{
		{"unavailable", "", http.StatusNotFound, false, 2},
		{"foreign author", strings.ReplaceAll(good, "thsottiaux", "other"), http.StatusOK, false, 2},
		{"wrong ID", strings.ReplaceAll(good, quoteTestTargetID, quoteTestRootID), http.StatusOK, false, 2},
		{"malformed HTML", "<div>", http.StatusOK, false, 2},
		{"unavailable status", strings.Replace(good, `class="timeline-item"`, `class="timeline-item unavailable"`, 1), http.StatusOK, false, 2},
		{"missing reply ancestry", quoteTestPage("", quoteTestTarget(`<div class="replying-to">Replying to @thsottiaux</div>`), ""), http.StatusOK, false, 3},
		{"foreign ancestor", quoteTestPage(strings.ReplaceAll(root, "thsottiaux", "other"), quoteTestTarget(""), ""), http.StatusOK, false, 3},
		{"ancestor gap", strings.Replace(good, `<div class="main-thread">`, `<div class="main-thread"><div class="unavailable">Missing ancestor</div>`, 1), http.StatusOK, false, 3},
		{"ancestry fetch fails", quoteTestPage(root, quoteTestTarget(""), ""), http.StatusOK, true, 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path == "/thsottiaux/status/"+quoteTestCurrentID {
					io.WriteString(w, current)
					return
				}
				if test.thirdFails && requests == 3 {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(test.status)
				io.WriteString(w, test.page)
			}))
			defer server.Close()
			quoted, err := feedTestLocalClient(t, server).quoteContext(context.Background(), quoteTestPost())
			if err == nil || !reflect.DeepEqual(quoted, &feedPost{ID: quoteTestTargetID}) || requests != test.requests {
				t.Fatalf("partial target trusted: %+v, %v, requests=%d", quoted, err, requests)
			}
		})
	}
}

func TestFeedQuoteContextRejectsAmbiguousOrUnsafeOwnQuote(t *testing.T) {
	own := quoteTestCard("/thsottiaux/status/" + quoteTestTargetID + "#m")
	tests := map[string]string{
		"two cards":      own + own,
		"two links":      strings.Replace(own, `</a>`, `</a><a class="quote-link" href="/thsottiaux/status/`+quoteTestRootID+`#m"></a>`, 1),
		"cross origin":   quoteTestCard("https://xxcancel.com/thsottiaux/status/" + quoteTestTargetID + "#m"),
		"untrusted host": quoteTestCard("https://evil.example/thsottiaux/status/" + quoteTestTargetID),
		"query":          quoteTestCard("/thsottiaux/status/" + quoteTestTargetID + "?other=1"),
		"encoded path":   quoteTestCard("/%74hsottiaux/status/" + quoteTestTargetID),
		"malformed URL":  quoteTestCard("/thsottiaux/status/" + quoteTestTargetID + "#%zz"),
		"invalid ID":     quoteTestCard("/thsottiaux/status/123"),
		"self quote":     quoteTestCard("/thsottiaux/status/" + quoteTestCurrentID),
	}
	for name, appendix := range tests {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				io.WriteString(w, quoteTestPage("", quoteTestCurrent(appendix), ""))
			}))
			defer server.Close()
			quoted, err := feedTestLocalClient(t, server).quoteContext(context.Background(), quoteTestPost())
			if err == nil || quoted == nil || quoted.Text != "" || quoted.ParentID != "" || len(quoted.Context) != 0 || requests != 1 {
				t.Fatalf("invalid own quote accepted: %+v, %v, requests=%d", quoted, err, requests)
			}
		})
	}
}

func TestFeedQuoteContextNonReplyTarget(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/thsottiaux/status/"+quoteTestCurrentID {
			io.WriteString(w, quoteTestPage("", quoteTestCurrent(quoteTestCard("/thsottiaux/status/"+quoteTestTargetID+"#m")), ""))
		} else {
			// A reply marker nested in this target's quote is not ancestry.
			io.WriteString(w, quoteTestPage("", quoteTestTarget(quoteTestCard("/thsottiaux/status/"+quoteTestRootID+"#m")), ""))
		}
	}))
	defer server.Close()
	quoted, err := feedTestLocalClient(t, server).quoteContext(context.Background(), quoteTestPost())
	if err != nil || quoted == nil || quoted.Reply || quoted.ParentID != "" || len(quoted.Context) != 0 || requests != 2 {
		t.Fatalf("quote marker misread as reply: %+v, %v, requests=%d", quoted, err, requests)
	}
}

func TestFeedQuoteContextCurrentFetchFailure(t *testing.T) {
	for _, test := range []string{"unavailable", "oversized", "cross-origin redirect"} {
		t.Run(test, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				switch test {
				case "unavailable":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "oversized":
					w.Header().Set("Content-Length", "2097153")
				case "cross-origin redirect":
					http.Redirect(w, r, "https://xxcancel.com/thsottiaux/status/"+quoteTestCurrentID, http.StatusFound)
				}
			}))
			defer server.Close()
			quoted, err := feedTestLocalClient(t, server).quoteContext(context.Background(), quoteTestPost())
			if err == nil || quoted != nil || requests != 1 {
				t.Fatalf("current failure trusted: %+v, %v, requests=%d", quoted, err, requests)
			}
		})
	}
}

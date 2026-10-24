package hub

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	usagehistory "codex-usage-dashboard/internal/history"
	"codex-usage-dashboard/internal/model"
	"codex-usage-dashboard/internal/notices"
	"codex-usage-dashboard/internal/web"
)

func testHTTPHandler(t *testing.T, config HTTPHandler) http.Handler {
	t.Helper()
	if config.AllowedHosts == nil {
		config.AllowedHosts = []string{"127.0.0.1"}
	}
	handler, err := config.Handler()
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestHTTPStatusHealthAndSecurityHeaders(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state, Assets: web.Files()}))
	defer server.Close()

	for _, path := range []string{"/healthz", "/api/v1/status"} {
		response, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, response.StatusCode)
		}
		if response.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s missing no-store", path)
		}
		csp := response.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Fatalf("%s has weak CSP: %q", path, csp)
		}
		if response.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s missing nosniff", path)
		}
	}

	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/status", nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed || response.Header.Get("Allow") != "GET" {
		t.Fatalf("POST status contract = %d Allow %q", response.StatusCode, response.Header.Get("Allow"))
	}
}

func TestStaticDashboardPutsFilteredAccountOverviewFirst(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state, Assets: web.Files()}))
	defer server.Close()

	response, err := http.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	page := string(payload)
	overview := strings.Index(page, `id="accounts-heading"`)
	timeline := strings.Index(page, `id="timeline-heading"`)
	if overview < 0 || timeline < 0 || overview >= timeline {
		t.Fatalf("dashboard section order is wrong: overview=%d timeline=%d", overview, timeline)
	}
	for _, required := range []string{
		`id="localunitarity-filter" type="checkbox" checked`,
		`localunitarity*@gmail.com`,
		`id="sort-mode"`,
		`value="remaining" checked`,
		`/assets/account_logic.js`,
	} {
		if !strings.Contains(page, required) {
			t.Fatalf("dashboard page is missing %q", required)
		}
	}
}

func TestDashboardEmbedsAndServesLocalFonts(t *testing.T) {
	assets := web.Files()
	fonts, err := fs.Glob(assets, "assets/fonts/*.woff2")
	if err != nil || len(fonts) == 0 {
		t.Fatalf("bundled dashboard fonts: %v, %v", fonts, err)
	}
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	handler := testHTTPHandler(t, HTTPHandler{Hub: state, Assets: assets})
	for _, font := range fonts {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/"+font, nil)
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "font/woff2" {
			t.Fatalf("%s: status %d, MIME %q", font, response.Code, response.Header().Get("Content-Type"))
		}
		if !strings.HasPrefix(response.Body.String(), "wOF2") {
			t.Fatalf("%s is not a WOFF2 font", font)
		}
		if !strings.Contains(response.Header().Get("Content-Security-Policy"), "font-src 'self'") {
			t.Fatalf("%s must keep fonts same-origin", font)
		}
	}
}

func TestStatusExposesOnlyAggregateResetCreditCount(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	if err := state.Apply(123, testSnapshot("codex", time.Now().UTC(), 19)); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state}))
	defer server.Close()

	response, err := http.Get(server.URL + "/api/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"resetCreditsAvailable":2`) {
		t.Fatalf("status omitted aggregate reset-credit count: %s", payload)
	}
	if !strings.Contains(string(payload), `"usageCredits":{"hasCredits":true,"unlimited":false,"balance":"62500"}`) {
		t.Fatalf("status omitted canonical usage-credit balance: %s", payload)
	}
	for _, forbidden := range []string{"rateLimitResetCredits", "opaque-secret"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("status exposed reset-credit detail %q: %s", forbidden, payload)
		}
	}
}

func TestSSEStartsWithSnapshotAndReconnects(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state}))
	defer server.Close()

	readInitial := func() model.StatusResponse {
		t.Helper()
		client := &http.Client{Timeout: 2 * time.Second}
		response, err := client.Get(server.URL + "/api/v1/events")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		reader := bufio.NewReader(response.Body)
		var data string
		var sawID, sawEvent bool
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if strings.HasPrefix(line, "id: ") {
				sawID = true
			}
			if line == "event: snapshot" {
				sawEvent = true
			}
			if strings.HasPrefix(line, "data: ") {
				data = strings.TrimPrefix(line, "data: ")
			}
		}
		if !sawID || !sawEvent || data == "" {
			t.Fatalf("incomplete SSE event: id=%v event=%v data=%q", sawID, sawEvent, data)
		}
		var status model.StatusResponse
		if err := json.Unmarshal([]byte(data), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}

	first := readInitial()
	second := readInitial()
	if len(first.Accounts) != 0 || len(second.Accounts) != 0 ||
		len(first.UnassignedUsers) != 1 || len(second.UnassignedUsers) != 1 {
		t.Fatal("reconnect did not receive an immediate full state")
	}
}

func TestHistoryEndpointIsReadOnlyAndOmitsAccountIdentity(t *testing.T) {
	retained, err := usagehistory.Open("", 14*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state, History: retained}))
	defer server.Close()

	response, err := http.Get(server.URL + "/api/v1/history")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(payload), `"schemaVersion":4`) ||
		!strings.Contains(string(payload), `"accounts":[]`) {
		t.Fatalf("unexpected history response: status=%d body=%q", response.StatusCode, payload)
	}
	for _, forbidden := range []string{"username", "email", "planType", "credits", "resetCreditsAvailable", "Spark", "coreRevisionBefore"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("history response contains %q", forbidden)
		}
	}

	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/history", nil)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed || response.Header.Get("Allow") != "GET" {
		t.Fatalf("POST history status = %d Allow %q", response.StatusCode, response.Header.Get("Allow"))
	}
}

func TestNoticesEndpointReturnsOnlyCachedSnapshot(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	resetAt := now.Add(time.Hour)
	path := filepath.Join(t.TempDir(), "notices.json")
	snapshot := notices.Snapshot{
		SchemaVersion: 1, UpdatedAt: now, LastFetchedAt: &now,
		LastAnalyzedAt: &now, LatestPostAt: &now, CoverageSince: &now,
		Status: "pending", PendingPosts: 2, AnalyzedPosts: 3,
		Notices: []notices.Notice{{
			ID: "reset-1234567890123456789", Summary: "Codex quota reset announced",
			Timing: "In one hour", Audience: "Codex users",
			PublishedAt: now, ExpiresAt: resetAt, ResetAt: &resetAt,
			Sources: []notices.Source{{ID: "1234567890123456789", Quote: "We will reset Codex limits",
				URL: "https://xxcancel.com/thsottiaux/status/1234567890123456789"}},
		}},
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	cache := notices.Open(path)
	if err := cache.Refresh(now); err != nil {
		t.Fatal(err)
	}
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	handler := testHTTPHandler(t, HTTPHandler{Hub: state, Notices: cache})

	for _, changeFile := range []func() error{
		func() error { return os.WriteFile(path, []byte("invalid replacement"), 0600) },
		func() error { return os.Remove(path) },
	} {
		if err := changeFile(); err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/notices?path=/etc/passwd&refresh=true", nil)
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatalf("notices response = %d, type %q", response.Code, response.Header().Get("Content-Type"))
		}
		if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal("notices endpoint bypassed security headers")
		}
		var got notices.Snapshot
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Status != "pending" || got.Stale || got.PendingPosts != 2 || got.AnalyzedPosts != 3 || len(got.Notices) != 1 ||
			got.Notices[0].Sources[0].URL != snapshot.Notices[0].Sources[0].URL || got.Notices[0].ResetAt == nil {
			t.Fatalf("unexpected cached notices response: %s", response.Body.String())
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 11 {
			t.Fatalf("unexpected API shape: %s", response.Body.String())
		}
		for _, key := range []string{"schemaVersion", "updatedAt", "lastFetchedAt", "lastAnalyzedAt", "latestPostAt", "coverageSince", "status", "pendingPosts", "analyzedPosts", "notices", "stale"} {
			if _, ok := fields[key]; !ok {
				t.Fatalf("missing %s from %s", key, response.Body.String())
			}
		}
	}
}

func TestNoticesEndpointDisabledUnavailableAndReadOnly(t *testing.T) {
	for _, test := range []struct {
		name   string
		cache  *notices.Cache
		status string
		stale  bool
	}{
		{"nil", nil, "disabled", false},
		{"disabled", notices.Open(""), "disabled", false},
		{"missing", notices.Open(filepath.Join(t.TempDir(), "missing.json")), "unavailable", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := testHTTPHandler(t, HTTPHandler{Notices: test.cache})
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/notices", nil))
			var snapshot notices.Snapshot
			if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || snapshot.Status != test.status || snapshot.Stale != test.stale || snapshot.Notices == nil || len(snapshot.Notices) != 0 {
				t.Fatalf("optional feed response = %d %s", response.Code, response.Body.String())
			}
			for _, method := range []string{http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete} {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(method, "http://127.0.0.1/api/v1/notices", nil))
				if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET" {
					t.Fatalf("%s notices response = %d Allow %q", method, response.Code, response.Header().Get("Allow"))
				}
			}
			response = httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://attacker.example/api/v1/notices", nil))
			if response.Code != http.StatusMisdirectedRequest {
				t.Fatalf("foreign host notices response = %d", response.Code)
			}
		})
	}
}

func TestSSEStreamsUpdatesAndStaleTransition(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, 40*time.Millisecond)
	if err := state.Apply(123, testSnapshot("codex", time.Now().UTC(), 19)); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(testHTTPHandler(t, HTTPHandler{Hub: state}))
	defer server.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(server.URL + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	first := readSnapshotEvent(t, reader)
	if first.Accounts[0].Stale {
		t.Fatal("fresh initial SSE snapshot was stale")
	}

	updated := testSnapshot("codex", time.Now().UTC(), 41)
	if err := state.Apply(123, updated); err != nil {
		t.Fatal(err)
	}
	second := readSnapshotEvent(t, reader)
	if got := second.Accounts[0].Limits[0].Primary.UsedPercent; got != 41 {
		t.Fatalf("streamed update used percentage = %d", got)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		status := readSnapshotEvent(t, reader)
		if status.Accounts[0].Stale {
			return
		}
	}
	t.Fatal("periodic SSE snapshots never reported the stale transition")
}

func readSnapshotEvent(t *testing.T, reader *bufio.Reader) model.StatusResponse {
	t.Helper()
	var data string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if strings.HasPrefix(line, "data: ") {
			data = strings.TrimPrefix(line, "data: ")
		}
	}
	if data == "" {
		t.Fatal("SSE event had no data")
	}
	var status model.StatusResponse
	if err := json.Unmarshal([]byte(data), &status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestSSEConnectionLimit(t *testing.T) {
	state, _ := New([]Identity{{Username: "codex", UID: 123}}, time.Minute)
	handler := testHTTPHandler(t, HTTPHandler{Hub: state, sseSlots: make(chan struct{}, 1)})
	server := httptest.NewServer(handler)
	defer server.Close()

	first, err := http.Get(server.URL + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Body.Close()

	client := &http.Client{Timeout: time.Second}
	second, err := client.Get(server.URL + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Body.Close()
	if second.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second stream status = %d, want 503", second.StatusCode)
	}
}

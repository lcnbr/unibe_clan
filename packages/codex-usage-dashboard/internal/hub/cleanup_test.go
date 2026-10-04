package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"codex-usage-dashboard/internal/cleanup"
)

func cleanupFixture(t *testing.T) (HTTPHandler, *atomic.Int32) {
	t.Helper()
	started := &atomic.Int32{}
	m, err := cleanup.New(context.Background(), []string{"alice"}, func(context.Context, string) cleanup.Result { started.Add(1); return cleanup.Result{State: "no-cache"} })
	if err != nil {
		t.Fatal(err)
	}
	return HTTPHandler{Cleanup: m}, started
}

func cleanupRequest(method, body string) *http.Request {
	r := httptest.NewRequest(method, "https://capacity.example.test/api/v1/cleanup", strings.NewReader(body))
	r.Header.Set("Origin", "https://capacity.example.test")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Cleanup-Intent", "uv-prune")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	return r
}

func TestCleanupHTTPStatusAndDisabledMode(t *testing.T) {
	h, _ := cleanupFixture(t)
	for _, config := range []HTTPHandler{h, {}} {
		r := cleanupRequest(http.MethodGet, "")
		w := httptest.NewRecorder()
		config.cleanup(w, r)
		var result cleanup.Status
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("status=%d/%s", w.Code, w.Body.String())
		}
		if result.Enabled != (config.Cleanup != nil) {
			t.Fatal("wrong enabled status")
		}
	}
	w := httptest.NewRecorder()
	HTTPHandler{}.cleanup(w, cleanupRequest(http.MethodPost, `{"username":"alice","action":"uv-prune"}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled cleanup POST=%d", w.Code)
	}
	for _, method := range []string{http.MethodDelete, http.MethodPut, http.MethodOptions} {
		w := httptest.NewRecorder()
		h.cleanup(w, cleanupRequest(method, ""))
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, POST" {
			t.Fatalf("%s=%d/%q", method, w.Code, w.Header().Get("Allow"))
		}
	}
}

func TestCleanupHTTPRejectsCSRF(t *testing.T) {
	for name, mutate := range map[string]func(*http.Request){
		"missing-origin":  func(r *http.Request) { r.Header.Del("Origin") },
		"foreign-origin":  func(r *http.Request) { r.Header.Set("Origin", "https://evil.example.test") },
		"wrong-port":      func(r *http.Request) { r.Header.Set("Origin", "https://capacity.example.test:8443") },
		"origin-userinfo": func(r *http.Request) { r.Header.Set("Origin", "https://attacker@capacity.example.test") },
		"origin-path":     func(r *http.Request) { r.Header.Set("Origin", "https://capacity.example.test/path") },
		"origin-query":    func(r *http.Request) { r.Header.Set("Origin", "https://capacity.example.test?x=1") },
		"origin-fragment": func(r *http.Request) { r.Header.Set("Origin", "https://capacity.example.test#x") },
		"origin-opaque":   func(r *http.Request) { r.Header.Set("Origin", "null") },
		"missing-intent":  func(r *http.Request) { r.Header.Del("X-Cleanup-Intent") },
		"wrong-intent":    func(r *http.Request) { r.Header.Set("X-Cleanup-Intent", "delete") },
		"cross-site":      func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"same-site":       func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
	} {
		t.Run(name, func(t *testing.T) {
			h, started := cleanupFixture(t)
			r := cleanupRequest(http.MethodPost, `{"username":"alice","action":"uv-prune"}`)
			mutate(r)
			w := httptest.NewRecorder()
			h.cleanup(w, r)
			if w.Code != http.StatusForbidden || started.Load() != 0 {
				t.Fatalf("CSRF %s=%d/runs%d", name, w.Code, started.Load())
			}
		})
	}
}

func TestCleanupHTTPStrictJSONAndFixedActions(t *testing.T) {
	for name, body := range map[string]string{
		"malformed":      "{",
		"unknown-path":   `{"username":"alice","action":"uv-prune","path":"/home/alice/project"}`,
		"unknown-action": `{"username":"alice","action":"delete-target"}`,
		"second-object":  `{"username":"alice","action":"uv-prune"} {}`,
		"trailing":       `{"username":"alice","action":"uv-prune"} trailing`,
		"oversize":       `{"username":"alice","action":"uv-prune"}` + strings.Repeat(" ", 1024),
	} {
		t.Run(name, func(t *testing.T) {
			h, started := cleanupFixture(t)
			w := httptest.NewRecorder()
			h.cleanup(w, cleanupRequest(http.MethodPost, body))
			if w.Code != http.StatusBadRequest || started.Load() != 0 {
				t.Fatalf("bad body %s=%d/runs%d", name, w.Code, started.Load())
			}
		})
	}
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		h, started := cleanupFixture(t)
		r := cleanupRequest(http.MethodPost, `{"username":"alice","action":"uv-prune"}`)
		r.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		h.cleanup(w, r)
		if w.Code != http.StatusUnsupportedMediaType || started.Load() != 0 {
			t.Fatalf("content-type %q accepted", contentType)
		}
	}
	for _, username := range []string{"mallory", "../alice", "alice/project"} {
		h, started := cleanupFixture(t)
		body, _ := json.Marshal(map[string]string{"username": username, "action": "uv-prune"})
		w := httptest.NewRecorder()
		h.cleanup(w, cleanupRequest(http.MethodPost, string(body)))
		if w.Code != http.StatusNotFound || started.Load() != 0 {
			t.Fatalf("unknown user %q accepted", username)
		}
	}
}

func TestCleanupHTTPAcceptedAndDuplicateRequest(t *testing.T) {
	h, _ := cleanupFixture(t)
	body := `{"username":"alice","action":"uv-prune"}`
	w := httptest.NewRecorder()
	h.cleanup(w, cleanupRequest(http.MethodPost, body))
	var action cleanup.Action
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &action) != nil || action.Username != "alice" || action.State != "running" {
		t.Fatalf("accepted=%d/%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.cleanup(w, cleanupRequest(http.MethodPost, body))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate=%d", w.Code)
	}
}

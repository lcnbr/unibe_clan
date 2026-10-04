package hub

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"codex-usage-dashboard/internal/cleanup"
)

func (h HTTPHandler) cleanup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(h.Cleanup.Status())
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "GET, POST")
		return
	}
	// No cookie/Basic-auth ambient authority is enough to mutate storage.
	// Exact Origin and a non-simple custom-header JSON request prevent CSRF;
	// the existing outer Host allowlist also prevents DNS-rebinding requests.
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.User != nil || (origin.Scheme != "https" && origin.Scheme != "http") || origin.Host == "" || !strings.EqualFold(origin.Host, r.Host) || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" || r.Header.Get("X-Cleanup-Intent") != "uv-prune" || (r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin") {
		http.Error(w, "same-origin cleanup confirmation required", http.StatusForbidden)
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return
	}
	var request struct {
		Username string `json:"username"`
		Action   string `json:"action"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.Action != "uv-prune" || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid cleanup request", http.StatusBadRequest)
		return
	}
	action, err := h.Cleanup.Start(request.Username)
	if err != nil {
		code := http.StatusNotFound
		if errors.Is(err, cleanup.ErrBusy) {
			code = http.StatusConflict
		}
		if errors.Is(err, cleanup.ErrCapacity) {
			code = http.StatusTooManyRequests
		}
		http.Error(w, err.Error(), code)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(action)
}

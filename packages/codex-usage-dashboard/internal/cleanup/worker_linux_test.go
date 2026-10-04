//go:build linux

package cleanup

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func acceptedFixtureSocket(t *testing.T) (*os.File, *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	server := os.NewFile(uintptr(fds[0]), "cleanup-fixture-server")
	clientFile := os.NewFile(uintptr(fds[1]), "cleanup-fixture-client")
	client, err := net.FileConn(clientFile)
	clientFile.Close()
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	unix := client.(*net.UnixConn)
	t.Cleanup(func() { server.Close(); unix.Close() })
	return server, unix
}

func fixtureWorker(t *testing.T, allowedUID uint32, payload string) (error, string) {
	t.Helper()
	server, client := acceptedFixtureSocket(t)
	result := make(chan error, 1)
	// A deliberately nonexistent identity avoids all live cache access even
	// when testing authenticated valid requests.
	username := "codex_cleanup_fixture_nonexistent"
	if _, err := os.Lstat(filepath.Join("/home", username)); !os.IsNotExist(err) {
		t.Skip("fixture identity unexpectedly exists")
	}
	go func() {
		err := ServeConnection(context.Background(), server, allowedUID, username, "/nonexistent-fixture-uv")
		_ = server.Close()
		result <- err
	}()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(client, payload)
	_ = client.CloseWrite()
	response, _ := io.ReadAll(client)
	select {
	case err := <-result:
		return err, string(response)
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not finish bounded fixture request")
	}
	return nil, ""
}

func TestWorkerRejectsUnauthorizedPeerBeforeAction(t *testing.T) {
	uid := uint32(os.Getuid()) + 1
	err, response := fixtureWorker(t, uid, "{\"action\":\"uv-prune\"}\n")
	if err == nil || !strings.Contains(err.Error(), "not authorized") || response != "" {
		t.Fatalf("unauthorized peer accepted: %v/%q", err, response)
	}
}

func TestWorkerRejectsMalformedOrExpandedActions(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("workers explicitly reject root configuration")
	}
	for name, payload := range map[string]string{
		"invalid":        "not-json\n",
		"unknown-action": "{\"action\":\"delete-target\"}\n",
		"unknown-path":   "{\"action\":\"uv-prune\",\"path\":\"/home/alice/project\"}\n",
		"extra-object":   "{\"action\":\"uv-prune\"}\n{\"action\":\"anything\"}\n",
		"trailing-data":  "{\"action\":\"uv-prune\"} trailing\n",
		"oversize":       "{\"action\":\"uv-prune\"}" + strings.Repeat(" ", 1024),
	} {
		t.Run(name, func(t *testing.T) {
			err, response := fixtureWorker(t, uint32(os.Getuid()), payload)
			if err == nil || response != "" {
				t.Fatalf("malformed action accepted: %v/%q", err, response)
			}
		})
	}
}

func TestWorkerAuthenticatedMissingCacheDoesNotExecute(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("workers explicitly reject root configuration")
	}
	err, response := fixtureWorker(t, uint32(os.Getuid()), "{\"action\":\"uv-prune\"}\n")
	var result Result
	if err != nil || json.Unmarshal([]byte(response), &result) != nil || result.State != "no-cache" {
		t.Fatalf("missing cache=%v/%q", err, response)
	}
}

func TestWorkerRejectsInvalidConfigurationAndRootCache(t *testing.T) {
	for _, cfg := range []struct {
		uid              uint32
		username, binary string
	}{{0, "alice", "/uv"}, {123, "../alice", "/uv"}, {123, "alice", "uv"}} {
		server, _ := acceptedFixtureSocket(t)
		if err := ServeConnection(context.Background(), server, cfg.uid, cfg.username, cfg.binary); err == nil {
			t.Fatalf("invalid worker config accepted: %+v", cfg)
		}
	}
	for _, cfg := range []struct {
		username string
		uid      uint32
	}{{"alice", 0}, {"../alice", 123}, {"alice/.cache", 123}} {
		cache, err := openCache(cfg.username, cfg.uid)
		if cache != nil {
			cache.Close()
		}
		if err == nil {
			t.Fatalf("unsafe cache identity accepted: %+v", cfg)
		}
	}
}

func TestLimitedOutputDiscardsAfterBound(t *testing.T) {
	output := &limitedOutput{remaining: 16 << 10}
	payload := []byte(strings.Repeat("x", 100000))
	for i := 0; i < 2; i++ {
		if n, err := output.Write(payload); n != len(payload) || err != nil {
			t.Fatal("output short write would block subprocess")
		}
	}
	if output.Len() != 16<<10 || output.remaining != 0 {
		t.Fatalf("output bound=%d/%d", output.Len(), output.remaining)
	}
}

func TestClientRejectsPathsBeforeDial(t *testing.T) {
	runner := Client(t.TempDir())
	for _, username := range []string{"../alice", "alice/.cache", "/home/alice", "alice;command"} {
		if result := runner(context.Background(), username); result.State != "failed" {
			t.Fatalf("client accepted path %q", username)
		}
	}
}

func fakeUV(t *testing.T, body string) string {
	t.Helper()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell unavailable for fixture executable")
	}
	binary := filepath.Join(t.TempDir(), "uv-fixture")
	if err := os.WriteFile(binary, []byte("#!"+shell+"\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return binary
}

func cacheFixture(t *testing.T) *os.File {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sentinel"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cache, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cache.Close() })
	return cache
}

func TestPruneCacheOnlyFixedSafeArgumentsAndEnvironment(t *testing.T) {
	cache := cacheFixture(t)
	binary := fakeUV(t, `set -eu
test "$#" -eq 7
test "$*" = 'cache prune --cache-dir /proc/self/fd/3 --no-config --offline --no-progress'
test "$PATH" = '/no-such-path'
test "$HOME" = '/var/empty'
test "$UV_LOCK_TIMEOUT" = '5'
test "$UV_OFFLINE" = '1'
test "$UV_NO_PROGRESS" = '1'
test -r /proc/self/fd/3/sentinel
printf 'SECRET fixture-only diagnostic\n'`)
	result := pruneCache(context.Background(), cache, binary)
	if result.State != "succeeded" {
		t.Fatalf("fixed safe invocation failed: %+v", result)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "SECRET") || strings.Contains(string(encoded), "diagnostic") {
		t.Fatal("subprocess output leaked")
	}
}

func TestPruneCacheBusyFailureAndCancellation(t *testing.T) {
	for _, tc := range []struct{ name, body, state string }{
		{"lock", `printf 'Timed out waiting for cache lock SECRET\n' >&2; exit 1`, "busy"},
		{"other", `printf 'SECRET failure details\n' >&2; exit 1`, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := pruneCache(context.Background(), cacheFixture(t), fakeUV(t, tc.body))
			if result.State != tc.state {
				t.Fatalf("result=%+v", result)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := pruneCache(ctx, cacheFixture(t), fakeUV(t, "exit 0"))
	if result.State != "failed" {
		t.Fatalf("cancelled prune=%+v", result)
	}
}

func TestPruneDescriptorRemainsPinnedAfterRenameAndSymlinkReplacement(t *testing.T) {
	base := t.TempDir()
	cachePath := filepath.Join(base, "uv")
	replacement := filepath.Join(base, "project")
	if err := os.Mkdir(cachePath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(replacement, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cachePath, "cache-marker"), []byte("cache"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(replacement, "project-marker"), []byte("project"), 0600); err != nil {
		t.Fatal(err)
	}
	cache, err := os.Open(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	if err := os.Rename(cachePath, filepath.Join(base, "renamed-cache")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, cachePath); err != nil {
		t.Fatal(err)
	}
	binary := fakeUV(t, `set -eu
test -e /proc/self/fd/3/cache-marker
test ! -e /proc/self/fd/3/project-marker`)
	if result := pruneCache(context.Background(), cache, binary); result.State != "succeeded" {
		t.Fatalf("descriptor was redirected: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(replacement, "project-marker")); err != nil {
		t.Fatal("replacement project changed")
	}
}

func TestRealUVFixturePruneKeepsExternalSymlinkAndPinnedRoot(t *testing.T) {
	// Opt-in integration test: the fixture is wholly temporary; no cache from
	// any real user is passed to uv.
	binary := os.Getenv("CLEANUP_TEST_UV_BIN")
	if binary == "" {
		t.Skip("set CLEANUP_TEST_UV_BIN for installed uv fixture integration")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("fixture uv binary must be absolute")
	}
	base := t.TempDir()
	cachePath := filepath.Join(base, "uv")
	external := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(cachePath, "environments-v0"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(external, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(external, "must-survive")
	if err := os.WriteFile(marker, []byte("fixture project source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(cachePath, "environments-v0", "outside")); err != nil {
		t.Fatal(err)
	}
	cache, err := os.Open(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	if err := os.Rename(cachePath, filepath.Join(base, "renamed-uv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, cachePath); err != nil {
		t.Fatal(err)
	}
	if result := pruneCache(context.Background(), cache, binary); result.State != "succeeded" {
		t.Fatalf("real uv fixture prune=%+v", result)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "fixture project source" {
		t.Fatalf("real uv escaped temporary cache: %q/%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(base, "renamed-uv", ".lock")); err != nil {
		t.Fatalf("uv did not initialize pinned cache: %v", err)
	}
	if _, err := os.Stat(filepath.Join(external, ".lock")); !os.IsNotExist(err) {
		t.Fatalf("uv initialized replacement project instead of pinned cache: %v", err)
	}
}

func TestRealUVFixtureRespectsSharedCacheLock(t *testing.T) {
	binary := os.Getenv("CLEANUP_TEST_UV_BIN")
	if binary == "" {
		t.Skip("set CLEANUP_TEST_UV_BIN for installed uv fixture integration")
	}
	cache := cacheFixture(t)
	lock, err := os.OpenFile(filepath.Join(cache.Name(), ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	started := time.Now()
	if result := pruneCache(context.Background(), cache, binary); result.State != "busy" {
		t.Fatalf("uv ignored fixture lock: %+v", result)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("cache lock wait not bounded: %s", elapsed)
	}
	if data, err := os.ReadFile(filepath.Join(cache.Name(), "sentinel")); err != nil || string(data) != "fixture" {
		t.Fatalf("locked fixture data changed: %q/%v", data, err)
	}
}

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	osuser "os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"codex-usage-dashboard/internal/quota"
)

func TestValidateListenAddress(t *testing.T) {
	valid := map[string]string{
		"127.0.0.1:8787": "127.0.0.1",
		"127.12.4.9:443": "127.12.4.9",
		"[::1]:8787":     "::1",
	}
	for address, expectedHost := range valid {
		host, err := validateListenAddress(address)
		if err != nil {
			t.Errorf("validateListenAddress(%q): %v", address, err)
		} else if host != expectedHost {
			t.Errorf("validateListenAddress(%q) host = %q, want %q", address, host, expectedHost)
		}
	}
	invalid := []string{
		"0.0.0.0:8787",
		"[::]:8787",
		"192.168.1.2:8787",
		"localhost:8787",
		"127.0.0.1:0",
		"127.0.0.1:-1",
		"127.0.0.1:65536",
		"127.0.0.1",
		"::1:8787",
	}
	for _, address := range invalid {
		if _, err := validateListenAddress(address); err == nil {
			t.Errorf("validateListenAddress(%q) unexpectedly succeeded", address)
		}
	}
}

func TestCleanupAndCommonCommandsRejectUnsafeArguments(t *testing.T) {
	for _, args := range [][]string{
		{"serve", "--cleanup-socket-dir", "/tmp/attacker"},
		{"serve", "--demo", "--cleanup-socket-dir", "/run/codex-safe-cleanup"},
		{"cleanup-worker", "--username", "root", "--allowed-user", "root", "--uv-bin", "uv"},
		{"cleanup-worker", "--username", "root", "--allowed-user", "root", "--uv-bin", "/bin/true"},
		{"common-storage-collector", "--socket", "relative.sock"},
		{"common-storage-collector", "--scan-timeout", "24h"},
		{"common-storage-collector", "--max-entries", "0"},
		{"common-storage-collector", "--max-entries", "250001"},
		{"common-storage-collector", "--path", "/home/lcnbr"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if err := run(context.Background(), args, io.Discard, io.Discard); err == nil {
				t.Fatal("unsafe command accepted")
			}
		})
	}
}

func TestHookReportFailsOpenAfterValidConfiguration(t *testing.T) {
	var output bytes.Buffer
	err := runHookReport(
		context.Background(),
		[]string{"--socket", filepath.Join(t.TempDir(), "missing.sock")},
		strings.NewReader(`{"prompt":"must not leak"}`),
		&output,
		io.Discard,
	)
	if err != nil {
		t.Fatalf("runHookReport: %v", err)
	}
	if output.String() != "{}\n" {
		t.Fatalf("hook output = %q, want empty JSON object", output.String())
	}
}

func TestHookReportRejectsRelativeSocketConfiguration(t *testing.T) {
	err := runHookReport(
		context.Background(),
		[]string{"--socket", "activity.sock"},
		strings.NewReader(`{}`),
		io.Discard,
		io.Discard,
	)
	if err == nil {
		t.Fatal("runHookReport unexpectedly accepted a relative socket")
	}
}

func TestAnchorList(t *testing.T) {
	anchors := anchorList{}
	if err := anchors.Set("codex-dummy-0=localunitarity@gmail.com"); err != nil {
		t.Fatalf("Set first anchor: %v", err)
	}
	if err := anchors.Set("codex-dummy-1=localunitarity+1@gmail.com"); err != nil {
		t.Fatalf("Set second anchor: %v", err)
	}
	if got := anchors["codex-dummy-1"]; got != "localunitarity+1@gmail.com" {
		t.Fatalf("second anchor = %q", got)
	}
	if err := anchors.Set("codex-dummy-0=other@example.com"); err == nil {
		t.Fatal("duplicate anchor user unexpectedly accepted")
	}
	if err := anchors.Set("missing-separator"); err == nil {
		t.Fatal("malformed anchor unexpectedly accepted")
	}
}

func TestCodexVersionTargetList(t *testing.T) {
	targets := codexVersionTargetList{}
	first := "/nix/store/lp8pgfpak48rdgxn3pqgjq51i05kjj7i-codex-0.151.0/bin/.codex-wrapped=0.151.0"
	second := "/nix/store/wv1vgl2264lvq80c2zgxqmqbsm07yj8z-codex-0.153.4/bin/codex=0.153.4"
	if err := targets.Set(second); err != nil {
		t.Fatal(err)
	}
	if err := targets.Set(first); err != nil {
		t.Fatal(err)
	}
	if got := targets.String(); got != first+","+second {
		t.Fatalf("deterministic targets = %q", got)
	}
	if err := targets.Set(first); err == nil {
		t.Fatal("duplicate target accepted")
	}
	if err := targets.Set("missing-separator"); err == nil {
		t.Fatal("malformed target accepted")
	}
}

func TestServeRejectsUnsafeActivityConfigurationBeforeUserLookup(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "relative socket",
			args: []string{"--activity-socket", "activity.sock"},
			want: "activity socket must be an absolute path",
		},
		{
			name: "shared socket",
			args: []string{
				"--socket", "/tmp/codex-dashboard.sock",
				"--activity-socket", "/tmp/codex-dashboard.sock",
			},
			want: "activity and ingest sockets must use different paths",
		},
		{
			name: "unbounded lease",
			args: []string{"--activity-lease", "25h"},
			want: "activity-lease must be greater than zero and no more than 24 hours",
		},
		{
			name: "unknown socket group",
			args: []string{"--activity-socket-group", "codex-dashboard-group-that-does-not-exist"},
			want: "activity socket group \"codex-dashboard-group-that-does-not-exist\" does not exist",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := runServe(context.Background(), test.args, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("runServe() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestServeRejectsUnsafeStorageSocketBeforeUserLookup(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"relative", []string{"--storage-socket", "storage.sock"}, "storage socket must be an absolute path"},
		{"empty", []string{"--storage-socket", ""}, "storage socket must be an absolute path"},
		{"usage collision", []string{"--socket", "/tmp/usage.sock", "--storage-socket", "/tmp/usage.sock"}, "sockets must use different paths"},
		{"activity collision", []string{"--activity-socket", "/tmp/activity.sock", "--storage-socket", "/tmp/activity.sock"}, "sockets must use different paths"},
		{"normalized collision", []string{"--activity-socket", "/tmp/activity.sock", "--storage-socket", "/tmp/nested/../activity.sock"}, "sockets must use different paths"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := runServe(context.Background(), test.args, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("runServe error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestStorageCollectorRejectsUnsafeConfiguration(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no username", nil, "--username"},
		{"username path", []string{"--username", "../other"}, "--username"},
		{"relative socket", []string{"--username", "alice", "--socket", "storage.sock"}, "clean absolute path"},
		{"unclean socket", []string{"--username", "alice", "--socket", "/tmp/../run/storage.sock"}, "clean absolute path"},
		{"foreign home", []string{"--username", "alice", "--home-path", "/home/bob"}, "storage roots"},
		{"broad home", []string{"--username", "alice", "--home-path", "/home"}, "storage roots"},
		{"foreign shared", []string{"--username", "alice", "--shared-path", "/shared/bob"}, "storage roots"},
		{"zero time", []string{"--username", "alice", "--scan-timeout", "0s"}, "scan-timeout"},
		{"unbounded time", []string{"--username", "alice", "--scan-timeout", "21s"}, "scan-timeout"},
		{"zero entries", []string{"--username", "alice", "--max-entries", "0"}, "max-entries"},
		{"unbounded entries", []string{"--username", "alice", "--max-entries", "250001"}, "max-entries"},
		{"positionals", []string{"--username", "alice", "extra"}, "no positional arguments"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := runStorageCollector(context.Background(), test.args, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("runStorageCollector error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestDucCollectorArgumentValidation(t *testing.T) {
	const binary = "/nix/store/test-duc/bin/duc"
	const database = "/var/lib/codex-storage-alice"
	const lock = "/run/codex-storage-index.lock"
	for _, test := range []struct {
		name, binary, database, lock string
		timeout, maxAge              time.Duration
		valid                        bool
	}{
		{"pinned account", binary, database, lock, time.Hour, 6 * time.Hour, true},
		{"pinned common", binary, "/var/lib/codex-common-storage", lock, 2 * time.Hour, 6 * time.Hour, true},
		{"legacy", "", "", "", 20 * time.Second, 6 * time.Hour, true},
		{"relative binary", "duc", database, lock, time.Hour, 6 * time.Hour, false},
		{"unclean binary", "/usr/../bin/duc", database, lock, time.Hour, 6 * time.Hour, false},
		{"no binary", "", database, lock, time.Hour, 6 * time.Hour, false},
		{"home state", binary, "/home/alice/.duc", lock, time.Hour, 6 * time.Hour, false},
		{"foreign state", binary, "/var/lib/codex-storage-bob", lock, time.Hour, 6 * time.Hour, false},
		{"foreign lock", binary, database, "/tmp/lock", time.Hour, 6 * time.Hour, false},
		{"short refresh", binary, database, lock, time.Hour, time.Minute, false},
		{"long refresh", binary, database, lock, time.Hour, 25 * time.Hour, false},
		{"long index", binary, database, lock, 3 * time.Hour, 6 * time.Hour, false},
		{"zero index", binary, database, lock, 0, 6 * time.Hour, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			expected := database
			if test.name == "pinned common" {
				expected = "/var/lib/codex-common-storage"
			}
			err := validateDucArguments(test.binary, test.database, test.lock, expected, test.timeout, test.maxAge)
			if (err == nil) != test.valid {
				t.Fatalf("error = %v, valid = %v", err, test.valid)
			}
		})
	}
	for _, args := range [][]string{
		{"--username", "alice", "--duc-bin", binary, "--database-dir", "/home/alice", "--index-lock", lock},
		{"--username", "alice", "--database-dir", database, "--index-lock", lock},
		{"--username", "alice", "--duc-bin", binary, "--database-dir", database, "--index-lock", lock, "--scan-timeout", "3h"},
	} {
		if err := runStorageCollector(context.Background(), args, io.Discard); err == nil {
			t.Fatalf("unsafe Duc arguments accepted: %v", args)
		}
	}
}

func TestServeRejectsUnsafeFilesystemQuotaSocketBeforeUserLookup(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"relative", []string{"--filesystem-quota-socket", "quota.sock"}, "clean absolute path"},
		{"empty", []string{"--filesystem-quota-socket", ""}, "clean absolute path"},
		{"unclean", []string{"--filesystem-quota-socket", "/tmp/nested/../quota.sock"}, "clean absolute path"},
		{"usage collision", []string{"--socket", "/tmp/quota.sock", "--filesystem-quota-socket", "/tmp/quota.sock"}, "sockets must use different paths"},
		{"activity collision", []string{"--activity-socket", "/tmp/quota.sock", "--filesystem-quota-socket", "/tmp/quota.sock"}, "sockets must use different paths"},
		{"storage collision", []string{"--storage-socket", "/tmp/quota.sock", "--filesystem-quota-socket", "/tmp/quota.sock"}, "sockets must use different paths"},
		{"normalized collision", []string{"--storage-socket", "/tmp/nested/../quota.sock", "--filesystem-quota-socket", "/tmp/quota.sock"}, "sockets must use different paths"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := runServe(context.Background(), test.args, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("runServe error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestFilesystemQuotaCollectorRejectsUnsafeConfiguration(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"missing executable", nil, "zfs-bin"},
		{"relative executable", []string{"--zfs-bin", "zfs"}, "zfs-bin"},
		{"unclean executable", []string{"--zfs-bin", "/usr/../bin/zfs"}, "zfs-bin"},
		{"no users", []string{"--zfs-bin", "/bin/zfs"}, "at least one --user"},
		{"relative socket", []string{"--socket", "quota.sock"}, "clean absolute path"},
		{"root uid", []string{"--user", "root=0"}, "nonzero numeric UID"},
		{"bad uid", []string{"--user", "alice=-1"}, "nonzero numeric UID"},
		{"overflow uid", []string{"--user", "alice=4294967296"}, "nonzero numeric UID"},
		{"leading-zero uid", []string{"--user", "alice=01000"}, "nonzero numeric UID"},
		{"path username", []string{"--user", "../alice=1000"}, "valid Linux username"},
		{"malformed user", []string{"--user", "alice"}, "username=UID"},
		{"duplicate name", []string{"--user", "alice=1000", "--user", "alice=1001"}, "must not be repeated"},
		{"duplicate uid", []string{"--user", "alice=1000", "--user", "bob=1000"}, "must not be repeated"},
		{"broad home prefix", []string{"--zfs-bin", "/bin/zfs", "--user", "alice=1000", "--home-dataset-prefix", "zroot"}, "pool/dataset"},
		{"unclean home prefix", []string{"--zfs-bin", "/bin/zfs", "--user", "alice=1000", "--home-dataset-prefix", "zroot/local/../home"}, "pool/dataset"},
		{"snapshot dataset", []string{"--zfs-bin", "/bin/zfs", "--user", "alice=1000", "--shared-dataset", "zroot/local/shared@snapshot"}, "pool/dataset"},
		{"dataset option", []string{"--zfs-bin", "/bin/zfs", "--user", "alice=1000", "--shared-dataset", "-o/name"}, "pool/dataset"},
		{"positionals", []string{"extra"}, "no positional arguments"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := runFilesystemQuotaCollector(context.Background(), test.args, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("runFilesystemQuotaCollector error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestFilesystemQuotaCollectorPassesConfiguredUIDsWithoutLookup(t *testing.T) {
	previous := runFilesystemQuota
	defer func() { runFilesystemQuota = previous }()
	var got quota.Config
	runFilesystemQuota = func(_ context.Context, cfg quota.Config) error {
		got = cfg
		return nil
	}
	err := run(context.Background(), []string{
		"filesystem-quota-collector", "--zfs-bin", "/nix/store/trusted-zfs/bin/zfs",
		"--socket", "/run/dashboard/quota.sock", "--home-dataset-prefix", "tank/home",
		"--shared-dataset", "tank/shared", "--user", "not-a-local-account=1001", "--user", "codex-dummy-0=1002",
	}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got.SocketPath != "/run/dashboard/quota.sock" || got.ZFSBin != "/nix/store/trusted-zfs/bin/zfs" || got.HomeDatasetPrefix != "tank/home" || got.SharedDataset != "tank/shared" {
		t.Fatalf("collector configuration = %+v", got)
	}
	if len(got.Users) != 2 || got.Users[0].Username != "not-a-local-account" || got.Users[0].UID != 1001 || got.Users[1].Username != "codex-dummy-0" || got.Users[1].UID != 1002 {
		t.Fatalf("configured users = %+v", got.Users)
	}
}

func TestServeStopsAllIngestSockets(t *testing.T) {
	currentUser, err := osuser.Current()
	if err != nil {
		t.Fatal(err)
	}
	// Keep Unix socket paths short even when the Go test name is long.
	directory, err := os.MkdirTemp("", "storage-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	httpListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpAddress := httpListener.Addr().String()
	if err := httpListener.Close(); err != nil {
		t.Fatal(err)
	}
	sockets := []string{
		filepath.Join(directory, "usage.sock"),
		filepath.Join(directory, "activity.sock"),
		filepath.Join(directory, "storage.sock"),
		filepath.Join(directory, "filesystem-quota.sock"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runServe(ctx, []string{
			"--listen", httpAddress,
			"--user", currentUser.Username,
			"--socket", sockets[0],
			"--activity-socket", sockets[1],
			"--storage-socket", sockets[2],
			"--filesystem-quota-socket", sockets[3],
		}, io.Discard, io.Discard)
	}()
	deadline := time.After(5 * time.Second)
	for {
		ready := true
		for _, path := range sockets {
			info, err := os.Lstat(path)
			ready = ready && err == nil && info.Mode()&os.ModeSocket != 0
		}
		if ready {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("serve exited before sockets were ready: %v", err)
		case <-deadline:
			t.Fatal("serve did not create all ingest sockets")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve shutdown: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("serve did not stop")
	}
	for _, path := range sockets {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("ingest socket %s was not removed: %v", path, err)
		}
	}
}

func TestServeIngestFailureStopsOtherServers(t *testing.T) {
	for _, failedSocketName := range []string{"storage.sock", "filesystem-quota.sock"} {
		t.Run(failedSocketName, func(t *testing.T) {
			testServeIngestFailureStopsOtherServers(t, failedSocketName)
		})
	}
}

func testServeIngestFailureStopsOtherServers(t *testing.T, failedSocketName string) {
	t.Helper()
	currentUser, err := osuser.Current()
	if err != nil {
		t.Fatal(err)
	}
	directory, err := os.MkdirTemp("", "storage-fail-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	failedPath := filepath.Join(directory, failedSocketName)
	if err := os.WriteFile(failedPath, []byte("must remain intact"), 0o600); err != nil {
		t.Fatal(err)
	}
	httpListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpAddress := httpListener.Addr().String()
	if err := httpListener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	err = runServe(ctx, []string{
		"--listen", httpAddress,
		"--user", currentUser.Username,
		"--socket", filepath.Join(directory, "usage.sock"),
		"--activity-socket", filepath.Join(directory, "activity.sock"),
		"--storage-socket", filepath.Join(directory, "storage.sock"),
		"--filesystem-quota-socket", filepath.Join(directory, "filesystem-quota.sock"),
	}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "dashboard service stopped") {
		t.Fatalf("serve error = %v, want ingest startup failure", err)
	}
	for _, name := range []string{"usage.sock", "activity.sock", "storage.sock", "filesystem-quota.sock"} {
		if name == failedSocketName {
			continue
		}
		if _, err := os.Lstat(filepath.Join(directory, name)); !os.IsNotExist(err) {
			t.Errorf("surviving ingest socket %s: %v", name, err)
		}
	}
	data, err := os.ReadFile(failedPath)
	if err != nil || string(data) != "must remain intact" {
		t.Fatalf("ingest startup replaced a non-socket path: %q, %v", data, err)
	}
	listener, err := net.Listen("tcp", httpAddress)
	if err != nil {
		t.Fatalf("HTTP listener was not stopped after ingest failure: %v", err)
	}
	_ = listener.Close()
}

//go:build linux

package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

// The test executable doubles as a deterministic Duc-shaped process. It
// receives the same fixed environment, file descriptor, argv, process-group,
// and cancellation treatment as the real package, without shell scripts.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "index" || os.Args[1] == "json") {
		ducTestHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func ducTestHelper() {
	root := os.Args[len(os.Args)-1]
	var db string
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "--database=") {
			db = strings.TrimPrefix(arg, "--database=")
		}
	}
	marker := func(name string) bool { _, err := os.Stat(filepath.Join(root, ".duc-test-"+name)); return err == nil }
	if os.Args[1] == "index" {
		if marker("progress") {
			fmt.Print("private-file-name-must-never-be-published\r\x1b[K[---#----] Indexed 100b in 2 files and 1 directories\r")
			time.Sleep(80 * time.Millisecond)
			fmt.Print("\x1b[K[----#---] Indexed 300b in 10 files and 2 directories\r")
		}
		if marker("slow") {
			time.Sleep(time.Minute)
		}
		if marker("fail") {
			os.Exit(3)
		}
		if marker("warn") {
			fmt.Fprintln(os.Stderr, "skipping private-file-name: Permission denied")
		}
		if os.WriteFile(db, []byte("fixture database"), 0600) != nil {
			os.Exit(4)
		}
		return
	}
	if marker("malformed") {
		fmt.Print("{invalid")
		return
	}
	if marker("progress") {
		time.Sleep(80 * time.Millisecond)
	}
	type fixtureNode struct {
		Name     string        `json:"name"`
		Count    int64         `json:"count"`
		Actual   int64         `json:"size_actual"`
		Apparent int64         `json:"size_apparent"`
		Children []fixtureNode `json:"children"`
	}
	json.NewEncoder(os.Stdout).Encode(fixtureNode{root, 500000, 300, 300, []fixtureNode{
		{"early-small", 2, 10, 10, []fixtureNode{}},
		{"late-big", 499998, 290, 290, []fixtureNode{}},
	}})
}

func fakeDucConfig(t *testing.T) Config {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Race-instrumented helper binaries pause for one second at exit; the
	// successful fixture deadline must accommodate that diagnostic behavior.
	return Config{Username: "codex", DucBin: bin, DatabaseDir: privateDucTempDir(t), Roots: []RootConfig{{Label: "home", Path: t.TempDir()}}, IndexMaxAge: time.Hour, ScanTimeout: 5 * time.Second, MaxEntries: 1}
}

func privateDucTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeDucMarker(t *testing.T, cfg Config, marker string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cfg.Roots[0].Path, ".duc-test-"+marker), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDucCompleteCacheHasNoEntryCapAndKeepsLargestLateDirectory(t *testing.T) {
	cfg := fakeDucConfig(t)
	snapshot, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := snapshot.Roots[0]
	if root.State != "ok" || !root.Complete || root.Scanner != "duc" || root.IndexedAt == nil || root.Entries != 500001 || root.ScanLimit != "" || len(root.Directories) != 2 || root.Directories[0].Name != "late-big" {
		t.Fatalf("incomplete/misleading Duc root: %+v", root)
	}
	for _, name := range []string{"home.db", "home.json"} {
		st, err := os.Stat(filepath.Join(cfg.DatabaseDir, name))
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("cache file %s not private: %v %v", name, st, err)
		}
	}
	writeDucMarker(t, cfg, "fail")
	second, err := Scan(context.Background(), cfg)
	if err != nil || second.Roots[0].IndexedAt == nil || !second.Roots[0].IndexedAt.Equal(*root.IndexedAt) || second.Roots[0].AllocatedBytes != root.AllocatedBytes {
		t.Fatalf("fresh cache was unnecessarily rescanned: %+v %v", second, err)
	}
}

func TestDucFailedRefreshRetainsActualCompletionTimestamp(t *testing.T) {
	for _, failure := range []string{"fail", "malformed", "slow"} {
		t.Run(failure, func(t *testing.T) {
			cfg := fakeDucConfig(t)
			first, err := Scan(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
			if err != nil {
				t.Fatal(err)
			}
			writeDucMarker(t, cfg, failure)
			cfg.IndexMaxAge, cfg.ScanTimeout = time.Nanosecond, 30*time.Millisecond
			second, err := Scan(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			root := second.Roots[0]
			if !root.Complete || root.IndexedAt == nil || !root.IndexedAt.Equal(*first.Roots[0].IndexedAt) || root.AllocatedBytes != first.Roots[0].AllocatedBytes {
				t.Fatalf("failure replaced last complete report: %+v", root)
			}
			after, _ := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
			if !bytes.Equal(before, after) {
				t.Fatal("failed refresh rewrote cached timestamp or report")
			}
		})
	}
}

func TestDucCompletedTraversalWithWarningsIsHonestPartialIndex(t *testing.T) {
	cfg := fakeDucConfig(t)
	writeDucMarker(t, cfg, "warn")
	snapshot, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := snapshot.Roots[0]
	if root.State != "partial" || root.Complete || root.SkippedEntries != 1 || root.IndexedAt == nil || root.ScanLimit != "" || root.Entries != 500001 || len(root.Directories) != 2 {
		t.Fatalf("warning hidden or treated as prefix interruption: %+v", root)
	}
	cache, err := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
	if err != nil || bytes.Contains(cache, []byte("private-file-name")) {
		t.Fatalf("private warning names leaked to cache: %s %v", cache, err)
	}
	writeDucMarker(t, cfg, "fail")
	second, err := Scan(context.Background(), cfg)
	if err != nil || second.Roots[0].IndexedAt == nil || !second.Roots[0].IndexedAt.Equal(*root.IndexedAt) {
		t.Fatalf("partial but finished index not reused: %+v %v", second, err)
	}
}

func TestDucBusyGlobalLockPublishesCacheOrUnavailableWithoutWaiting(t *testing.T) {
	cfg := fakeDucConfig(t)
	first, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lockFile := filepath.Join(t.TempDir(), "index.lock")
	if err := os.WriteFile(lockFile, nil, 0400); err != nil {
		t.Fatal(err)
	}
	unlock, acquired, err := acquireDucLock(lockFile)
	if err != nil || !acquired {
		t.Fatalf("lock acquisition failed: %v", err)
	}
	defer unlock()
	cfg.IndexLock, cfg.IndexMaxAge = lockFile, time.Nanosecond
	writeDucMarker(t, cfg, "slow")
	started := time.Now()
	snapshot, err := Scan(context.Background(), cfg)
	if err != nil || time.Since(started) > 200*time.Millisecond || snapshot.Roots[0].IndexedAt == nil || !snapshot.Roots[0].IndexedAt.Equal(*first.Roots[0].IndexedAt) {
		t.Fatalf("busy lock did not reuse cache promptly: %+v %v", snapshot, err)
	}
	cfg.DatabaseDir = privateDucTempDir(t)
	snapshot, err = Scan(context.Background(), cfg)
	if err != nil || snapshot.Roots[0].State != "unavailable" || snapshot.Roots[0].IndexedAt != nil || snapshot.Roots[0].AllocatedBytes != 0 || snapshot.Roots[0].Complete {
		t.Fatalf("busy index without cache invented totals: %+v %v", snapshot, err)
	}
}

func TestDucStateAndCacheFailClosedForSymlinksAndForeignReports(t *testing.T) {
	cfg := fakeDucConfig(t)
	state := cfg.DatabaseDir
	link := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink(state, link); err != nil {
		t.Fatal(err)
	}
	cfg.DatabaseDir = link
	if _, err := Scan(context.Background(), cfg); err == nil {
		t.Fatal("symlink state accepted")
	}
	cfg.DatabaseDir = state
	if err := os.Chmod(state, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(context.Background(), cfg); err == nil {
		t.Fatal("public state accepted")
	}
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "foreign"), filepath.Join(state, "home.json")); err != nil {
		t.Fatal(err)
	}
	root, cached := readDucCache(state, cfg.Roots[0])
	if cached || root.State != "unavailable" {
		t.Fatal("symlink cache accepted")
	}
}

func TestDucCancellationDoesNotCommitPrefix(t *testing.T) {
	cfg := fakeDucConfig(t)
	writeDucMarker(t, cfg, "slow")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := Scan(ctx, cfg); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected cancellation result: %v", err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("child process not killed promptly")
	}
	if _, err := os.Stat(filepath.Join(cfg.DatabaseDir, "home.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled prefix was committed")
	}
}

func TestDucStreamingExportRejectsUntrustedStructures(t *testing.T) {
	good := `{"name":"/tmp/root","count":300000,"size_actual":20,"size_apparent":20,"children":[{"name":"a","count":1,"size_actual":20,"size_apparent":20,"children":[]}]}`
	for _, malformed := range []string{
		strings.Replace(good, `"count":300000`, `"count":0`, 1),
		strings.Replace(good, `"count":1`, `"count":0`, 1),
		strings.Replace(good, `"count":1`, `"count":1,"count":1`, 1),
		strings.Replace(good, `"size_actual":20`, `"size_actual":-1`, 1),
		strings.Replace(good, `"count":1`, `"count":1,"file":"secret"`, 1),
		strings.Replace(good, `"size_actual":20`, `"size_actual":1`, 1),
		good + `{}`,
	} {
		if _, err := parseDucExport(strings.NewReader(malformed), RootConfig{"home", "/tmp/root"}, time.Now().UTC()); err == nil {
			t.Errorf("invalid export accepted: %s", malformed)
		}
	}
	root, err := parseDucExport(strings.NewReader(good), RootConfig{"home", "/tmp/root"}, time.Now().UTC())
	if err != nil || root.Entries != 300001 || len(root.Directories) != 1 {
		t.Fatalf("valid large-count export rejected: %+v %v", root, err)
	}
}

func TestDucUnsafeDisplayNamesKeepTheirMetadataTotalsButNotTheirNames(t *testing.T) {
	for _, name := range []string{"unsafe\nname", "..", strings.Repeat("x", 256), string([]byte{'n', 0xff})} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			encoded, _ := json.Marshal(name)
			if !strings.Contains(name, "\ufffd") && !strings.Contains(name, "\n") && !strings.Contains(name, "..") && len(name) < 256 {
				// Preserve invalid raw UTF-8 to exercise Duc's raw byte JSON
				// output rather than Go's replacement-character marshaling.
				encoded = append([]byte{'"'}, []byte(name)...)
				encoded = append(encoded, '"')
			}
			input := fmt.Sprintf(`{"name":"/tmp/root","count":1,"size_actual":100,"size_apparent":100,"children":[{"name":%s,"count":1,"size_actual":100,"size_apparent":100,"children":[]}]}`, encoded)
			root, err := parseDucExport(strings.NewReader(input), RootConfig{"home", "/tmp/root"}, time.Now().UTC())
			if err != nil || root.AllocatedBytes != 100 || root.ApparentBytes != 100 || root.Entries != 2 || len(root.Directories) != 0 || !root.Complete {
				t.Fatalf("unsafe name invalidated or escaped metadata-only report: %+v %v", root, err)
			}
		})
	}
}

func TestDucMergedCachedRootsKeepGlobalNodeBudget(t *testing.T) {
	var makeChildren func(string, int) []model.StorageDirectory
	makeChildren = func(parent string, depth int) []model.StorageDirectory {
		if depth > model.MaxStorageDirectoryDepth {
			return nil
		}
		var children []model.StorageDirectory
		for i := range 8 {
			name := fmt.Sprintf("d%d", i)
			path := name
			if parent != "" {
				path = parent + "/" + name
			}
			children = append(children, model.StorageDirectory{Name: name, Path: path, AllocatedBytes: 1_000_000, ApparentBytes: 1_000_000, Directories: makeChildren(path, depth+1)})
		}
		return children
	}
	roots := []model.StorageRoot{{Directories: makeChildren("", 1)}, {Directories: makeChildren("", 1)}}
	boundDucSnapshot(roots)
	var countChildren func([]model.StorageDirectory) int
	countChildren = func(children []model.StorageDirectory) int {
		count := len(children)
		for _, child := range children {
			count += countChildren(child.Directories)
		}
		return count
	}
	count := countChildren(roots[0].Directories) + countChildren(roots[1].Directories)
	if count != model.MaxStorageDirectoryNodes || len(roots[0].Directories) != 8 || len(roots[1].Directories) != 8 {
		t.Fatalf("global cache merge budget violated or root starved: %d nodes", count)
	}
}

func TestDucActualMetadataFixture(t *testing.T) {
	bin := os.Getenv("DUC_TEST_BIN")
	if bin == "" {
		t.Skip("DUC_TEST_BIN selects the pinned hardened Duc integration package")
	}
	rootPath := t.TempDir()
	for _, name := range []string{"early-small", "late-big", `quote"and\slash`, "unsafe\ncontrol"} {
		if err := os.Mkdir(filepath.Join(rootPath, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	privateName := "private-auth-token.json"
	file := filepath.Join(rootPath, "late-big", privateName)
	if err := os.WriteFile(file, bytes.Repeat([]byte("x"), 65536), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(rootPath, "early-small", "hardlink")); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(rootPath, `quote"and\slash`, "level2", "level3", "level4", "level5", "level6")
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "deep-private-file"), bytes.Repeat([]byte("x"), 4096), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "root-private-file"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	external := t.TempDir()
	if err := os.WriteFile(filepath.Join(external, "must-not-follow"), bytes.Repeat([]byte("x"), 1024*1024), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(rootPath, "linked-external-directory")); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Username: "codex", DucBin: bin, DatabaseDir: privateDucTempDir(t), Roots: []RootConfig{{Label: "home", Path: rootPath}}, ScanTimeout: 5 * time.Second, MaxEntries: 1}
	snapshot, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := snapshot.Roots[0]
	if root.State != "ok" || !root.Complete || root.ApparentBytes >= 1024*1024 || root.ApparentBytes < 65536 || root.IndexedAt == nil || len(root.Directories) != 3 {
		t.Fatalf("real Duc metadata scan incomplete or followed link: %+v", root)
	}
	if root.ApparentBytes >= 2*65536 {
		t.Fatalf("hardlinked file was counted twice: %d", root.ApparentBytes)
	}
	cache, err := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
	if err != nil || bytes.Contains(cache, []byte(privateName)) || bytes.Contains(cache, []byte("must-not-follow")) || bytes.Contains(cache, []byte("deep-private-file")) || bytes.Contains(cache, []byte("root-private-file")) {
		t.Fatalf("individual file names leaked: %s %v", cache, err)
	}
	// Directory names are preserved and correctly JSON-escaped.
	var found bool
	for _, dir := range root.Directories {
		found = found || dir.Name == `quote"and\slash`
		if dir.Name == `quote"and\slash` {
			if dir.ApparentBytes < 4096 {
				t.Fatal("deep files below stored/displayed depth missing from aggregate")
			}
			if len(dir.Directories) != 1 || len(dir.Directories[0].Directories) != 1 || len(dir.Directories[0].Directories[0].Directories) != 1 || len(dir.Directories[0].Directories[0].Directories[0].Directories) != 0 {
				t.Fatal("Duc --max-depth5 did not produce exactly four visible directory levels")
			}
		}
	}
	if !found {
		t.Fatal("quoted/backslash directory name did not survive export")
	}
	// Private caches remain bounded even when directory totals cover all
	// metadata. The public schema rejects any accidental file/path expansion.
	public := snapshot.Roots[0]
	public.Path = "/home/codex"
	if err := (model.StorageSnapshot{SchemaVersion: 1, Username: "codex", ObservedAt: snapshot.ObservedAt, Roots: []model.StorageRoot{public}}).Validate(); err != nil {
		t.Fatal(err)
	}
	var dbStat syscall.Stat_t
	if err := syscall.Stat(filepath.Join(cfg.DatabaseDir, "home.db"), &dbStat); err != nil || dbStat.Mode&0077 != 0 {
		t.Fatalf("real Duc database permissions invalid: %v", err)
	}
}

func TestDucActualEmptyRootIsCompleteAndMissingRootIsUnavailable(t *testing.T) {
	bin := os.Getenv("DUC_TEST_BIN")
	if bin == "" {
		t.Skip("DUC_TEST_BIN selects the pinned hardened Duc integration package")
	}
	cfg := Config{Username: "codex", DucBin: bin, DatabaseDir: privateDucTempDir(t), Roots: []RootConfig{{Label: "home", Path: t.TempDir()}}, ScanTimeout: 5 * time.Second}
	snapshot, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := snapshot.Roots[0]
	if root.State != "ok" || !root.Complete || root.IndexedAt == nil || root.Entries != 1 || root.AllocatedBytes != 0 || root.ApparentBytes != 0 || len(root.Directories) != 0 {
		t.Fatalf("legitimate empty Duc index misclassified: %+v", root)
	}
	cfg.Roots[0].Path = filepath.Join(t.TempDir(), "does-not-exist")
	cfg.DatabaseDir = privateDucTempDir(t)
	snapshot, err = Scan(context.Background(), cfg)
	if err != nil || snapshot.Roots[0].State != "unavailable" || snapshot.Roots[0].Complete || snapshot.Roots[0].IndexedAt != nil {
		t.Fatalf("missing root invented empty index: %+v %v", snapshot, err)
	}
}

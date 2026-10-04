//go:build linux

package storage

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func scanFixture(t *testing.T, root string, maxEntries int) model.StorageSnapshot {
	t.Helper()
	snapshot, err := Scan(context.Background(), Config{Username: "codex", Roots: []RootConfig{{Label: "home", Path: root}}, MaxEntries: maxEntries})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}
func inodeBytes(t *testing.T, path string) (int64, int64) {
	t.Helper()
	var stat syscall.Stat_t
	if err := syscall.Lstat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return stat.Blocks * 512, stat.Size
}
func writeFixture(t *testing.T, path string, size int) {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestScanInodeMetadataSparseHardlinkAndSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "auth.json")
	writeFixture(t, file, 16384)
	if err := os.Link(file, filepath.Join(root, "auth-alias")); err != nil {
		t.Fatal(err)
	}
	sparse := filepath.Join(dir, "sparse.sqlite")
	fd, err := os.Create(sparse)
	if err != nil {
		t.Fatal(err)
	}
	if err = fd.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	fd.Close()
	outside := filepath.Join(t.TempDir(), "outside")
	writeFixture(t, outside, 1<<20)
	link := filepath.Join(root, "external")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	snapshot := scanFixture(t, root, 0)
	observed := snapshot.Roots[0]
	var allocated, apparent int64
	for _, path := range []string{root, dir, file, sparse, link} {
		a, b := inodeBytes(t, path)
		allocated += a
		apparent += b
	}
	if observed.AllocatedBytes != allocated || observed.ApparentBytes != apparent {
		t.Fatalf("metadata totals allocated=%d/%d apparent=%d/%d", observed.AllocatedBytes, allocated, observed.ApparentBytes, apparent)
	}
	if !observed.Complete || observed.State != "ok" || observed.SkippedEntries != 0 || observed.Entries != 6 {
		t.Fatalf("unexpected scan state: %+v", observed)
	}
	if len(observed.Directories) != 1 || observed.Directories[0].Name != ".codex" {
		t.Fatal("expected only directory names in tree")
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if json.Unmarshal(payload, &raw) != nil {
		t.Fatal("invalid json")
	}
	if observed.ApparentBytes < 1<<30 || observed.AllocatedBytes >= 1<<20 {
		t.Fatal("sparse file confused with allocated disk")
	}
	// Replacing fixture paths with conventional paths permits wire validation.
	snapshot.Roots[0].Path = "/home/codex"
	if err = snapshot.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestScanDoesNotFollowRootOrAncestorSymlinks(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(real, "nested", "large"), 16384)
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{link, filepath.Join(link, "nested"), filepath.Join(base, "missing")} {
		observed := scanFixture(t, root, 0).Roots[0]
		if observed.State != "unavailable" || observed.Complete || observed.AllocatedBytes != 0 || observed.Entries != 0 {
			t.Fatalf("followed unavailable root %q", root)
		}
	}
}

func TestScanDirectorySymlinkIsOnlyItsOwnInode(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFixture(t, filepath.Join(outside, "outside"), 16384)
	if err := os.Symlink(outside, filepath.Join(root, "other-account")); err != nil {
		t.Fatal(err)
	}
	observed := scanFixture(t, root, 0).Roots[0]
	rootA, rootB := inodeBytes(t, root)
	linkA, linkB := inodeBytes(t, filepath.Join(root, "other-account"))
	if observed.AllocatedBytes != rootA+linkA || observed.ApparentBytes != rootB+linkB || len(observed.Directories) != 0 {
		t.Fatal("directory symlink was traversed")
	}
}

func TestScanLimitsArePartial(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 100; i++ {
		writeFixture(t, filepath.Join(root, fmt.Sprintf("file-%03d", i)), 1)
	}
	observed := scanFixture(t, root, 10).Roots[0]
	if observed.State != "partial" || observed.Complete || observed.Entries != 10 || observed.SkippedEntries == 0 || observed.ScanLimit != "entry_limit" {
		t.Fatalf("dishonest entry-limited state: %+v", observed)
	}
	snapshot, err := Scan(context.Background(), Config{Username: "codex", Roots: []RootConfig{{Label: "home", Path: root}}, ScanTimeout: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Roots[0].State != "unavailable" || snapshot.Roots[0].Complete || snapshot.Roots[0].Entries != 0 || snapshot.Roots[0].ScanLimit != "time_limit" {
		t.Fatal("expired deadline reported complete")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = Scan(ctx, Config{Username: "codex", Roots: []RootConfig{{Label: "home", Path: root}}}); !errors.Is(err, context.Canceled) {
		t.Fatal("parent cancellation not propagated")
	}
}

func TestScanEntryBudgetCannotStarveSharedRoot(t *testing.T) {
	home, shared := t.TempDir(), t.TempDir()
	for i := 0; i < 30; i++ {
		writeFixture(t, filepath.Join(home, fmt.Sprintf("file-%03d", i)), 1)
	}
	project := filepath.Join(shared, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(project, "data"), 4096)
	snapshot, err := Scan(context.Background(), Config{Username: "codex", Roots: []RootConfig{{Label: "home", Path: home}, {Label: "shared", Path: shared}}, MaxEntries: 10})
	if err != nil {
		t.Fatal(err)
	}
	if root := snapshot.Roots[0]; root.Entries != 10 || root.ScanLimit != "entry_limit" || root.State != "partial" {
		t.Fatalf("home did not reach its own bounded budget: %+v", root)
	}
	if root := snapshot.Roots[1]; root.State != "ok" || !root.Complete || root.Entries != 3 || len(root.Directories) != 1 || root.Directories[0].Name != "project" {
		t.Fatalf("entry-limited home starved shared: %+v", root)
	}
}

func TestUnvisitedRootIsUnknownNotZeroMeasurement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := walker{ctx: ctx, remaining: 10}
	root, dirs := w.scanRoot(RootConfig{Label: "shared", Path: t.TempDir()})
	if root.State != "unavailable" || root.Complete || root.Entries != 0 || root.ScanLimit != "cancelled" || len(dirs) != 0 {
		t.Fatalf("unvisited root appears measured: %+v", root)
	}
}

func TestScanVisibleTreeIsBoundedAndLargestFirst(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 12; i++ {
		first := filepath.Join(root, fmt.Sprintf("branch-%02d", i))
		for j := 0; j < 8; j++ {
			second := filepath.Join(first, fmt.Sprintf("nested-%02d", j))
			for k := 0; k < 4; k++ {
				third := filepath.Join(second, fmt.Sprintf("leaf-%02d", k))
				if err := os.MkdirAll(filepath.Join(third, "deep", "beyond"), 0700); err != nil {
					t.Fatal(err)
				}
				writeFixture(t, filepath.Join(third, "payload"), (i+1)*4096)
			}
		}
	}
	for i := 0; i < 12; i++ {
		// On ZFS, freshly written files can have equal reserved st_blocks until
		// transaction commit regardless of apparent size. Vary inode count too.
		first := filepath.Join(root, fmt.Sprintf("branch-%02d", i))
		for j := 0; j < i; j++ {
			writeFixture(t, filepath.Join(first, fmt.Sprintf("extra-%02d", j)), 4096)
		}
	}
	type branchSize struct {
		name      string
		allocated int64
	}
	expected := make([]branchSize, 0, 12)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("branch-%02d", i)
		branch := branchSize{name: name}
		if err := filepath.WalkDir(filepath.Join(root, name), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			allocated, _ := inodeBytes(t, path)
			branch.allocated += allocated
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		expected = append(expected, branch)
	}
	sort.Slice(expected, func(i, j int) bool {
		if expected[i].allocated != expected[j].allocated {
			return expected[i].allocated > expected[j].allocated
		}
		return expected[i].name < expected[j].name
	})
	snapshot := scanFixture(t, root, 0)
	observed := snapshot.Roots[0]
	if len(observed.Directories) != 8 {
		t.Fatalf("expected eight retained root directories, got %d", len(observed.Directories))
	}
	for i, dir := range observed.Directories {
		if dir.Name != expected[i].name {
			t.Fatalf("directory rank %d: got %s want %s", i, dir.Name, expected[i].name)
		}
	}
	nodes := 0
	truncated := false
	var inspect func([]model.StorageDirectory, int)
	inspect = func(dirs []model.StorageDirectory, depth int) {
		if depth > 4 && len(dirs) > 0 {
			t.Fatal("excess tree depth")
		}
		if len(dirs) > 8 {
			t.Fatal("excess siblings")
		}
		var previous int64 = model.MaxStorageBytes
		for _, dir := range dirs {
			nodes++
			if dir.AllocatedBytes > previous {
				t.Fatal("directories not sorted largest first")
			}
			previous = dir.AllocatedBytes
			truncated = truncated || dir.ChildrenTruncated
			inspect(dir.Directories, depth+1)
		}
	}
	inspect(observed.Directories, 1)
	if nodes != 128 || !truncated || !observed.Complete {
		t.Fatalf("expected complete metadata scan, 128 bounded tree nodes with truncation: nodes=%d truncated=%v complete=%v", nodes, truncated, observed.Complete)
	}
	snapshot.Roots[0].Path = "/home/codex"
	if err := snapshot.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestScanInvalidDirectoryNamesStayOutOfOutput(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "unsafe\nname")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(dir, "file"), 8192)
	observed := scanFixture(t, root, 0).Roots[0]
	var expected int64
	for _, path := range []string{root, dir, filepath.Join(dir, "file")} {
		allocated, _ := inodeBytes(t, path)
		expected += allocated
	}
	if len(observed.Directories) != 0 || observed.AllocatedBytes != expected || !observed.Complete {
		t.Fatalf("unsafe display name leaked or bytes omitted: %+v expectedAllocated=%d", observed, expected)
	}
}

func TestScanInaccessibleDirectoryIsPartial(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses fixture directory permissions")
	}
	root := t.TempDir()
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	observed := scanFixture(t, root, 0).Roots[0]
	if observed.State != "partial" || observed.Complete || observed.SkippedEntries == 0 {
		t.Fatal("inaccessible directory reported complete")
	}
}

func TestScanCrossDeviceDirectoryIsSkipped(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "mount"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "mount", "outside"), 8192)
	fd, err := openRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	var rootStat syscall.Stat_t
	if syscall.Fstat(fd, &rootStat) != nil {
		t.Fatal("root stat")
	}
	// Inject a differing recorded root device into the real fd-relative walk.
	// This exercises the mount-boundary branch without privileged mounts.
	observed := model.StorageRoot{Complete: true}
	rw := rootWalk{root: &observed, device: uint64(rootStat.Dev) + 1, seen: make(map[inodeKey]bool)}
	w := walker{ctx: context.Background(), remaining: 100}
	result := w.walk(fd, "", "", 0, rootStat, &rw)
	if observed.Complete || observed.SkippedEntries != 1 || observed.Entries != 1 || result.allocated != rootStat.Blocks*512 || len(result.node.children) != 0 {
		t.Fatal("different-device directory was traversed or counted")
	}
}

func TestRunRejectsOutOfScopeBeforeScanning(t *testing.T) {
	root := t.TempDir()
	if err := Run(context.Background(), Config{Username: "codex", SocketPath: "/tmp/missing.sock", Roots: []RootConfig{{Label: "home", Path: root}}}); err == nil || err.Error() != "storage roots are outside account scope" {
		t.Fatal("production Run accepted an arbitrary fixture root")
	}
}

func TestTreeIncludesEachRootsTopDirectories(t *testing.T) {
	var home []*directoryNode
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("home-%d", i)
		node := &directoryNode{name: name, path: name, allocated: 100000, apparent: 100000, childCount: 8}
		for j := 0; j < 8; j++ {
			childName := fmt.Sprintf("child-%d", j)
			child := &directoryNode{name: childName, path: name + "/" + childName, allocated: 10000, apparent: 10000, childCount: 8}
			for k := 0; k < 8; k++ {
				leafName := fmt.Sprintf("leaf-%d", k)
				child.children = append(child.children, &directoryNode{name: leafName, path: child.path + "/" + leafName, allocated: 1000, apparent: 1000})
			}
			node.children = append(node.children, child)
		}
		home = append(home, node)
	}
	shared := []*directoryNode{{name: "small-project", path: "small-project", allocated: 1, apparent: 1}}
	roots := []model.StorageRoot{{}, {}}
	selectDirectories(roots, [][]*directoryNode{home, shared})
	if len(roots[1].Directories) != 1 || roots[1].Directories[0].Name != "small-project" {
		t.Fatal("large home's descendants hid the shared root's largest directory")
	}
	count := 0
	var walk func([]model.StorageDirectory)
	walk = func(dirs []model.StorageDirectory) {
		for _, dir := range dirs {
			count++
			walk(dir.Directories)
		}
	}
	for _, root := range roots {
		walk(root.Directories)
	}
	if count != model.MaxStorageDirectoryNodes {
		t.Fatalf("global nodes=%d", count)
	}
}

func TestScanConfiguration(t *testing.T) {
	for _, cfg := range []Config{{}, {Username: "codex", Roots: []RootConfig{{Label: "home", Path: "relative"}}}, {Username: "codex", Roots: []RootConfig{{Label: "home", Path: "/"}}}, {Username: "codex", Roots: []RootConfig{{Label: "home", Path: "/tmp"}, {Label: "home", Path: "/var"}}}} {
		if _, err := Scan(context.Background(), cfg); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

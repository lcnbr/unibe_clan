//go:build linux

package storage

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestCommonScanUsesBoundedMetadataWalker(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(project, "data"), 16384)
	outside := t.TempDir()
	writeFixture(t, filepath.Join(outside, "private"), 1<<20)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Roots: []RootConfig{{Label: "common", Path: root}}, MaxEntries: 250_000}
	snapshot, err := ScanCommon(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Scope != "common" || len(snapshot.Roots) != 1 || len(snapshot.Roots[0].Directories) != 1 || snapshot.Roots[0].Directories[0].Name != "project" || !snapshot.Roots[0].Complete || snapshot.Roots[0].ApparentBytes >= 1<<20 {
		t.Fatalf("invalid common scan: %+v", snapshot)
	}
	snapshot.Roots[0].Path = "/common"
	if err := snapshot.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.MaxEntries = 2
	snapshot, err = ScanCommon(context.Background(), cfg)
	if err != nil || snapshot.Roots[0].Complete || snapshot.Roots[0].ScanLimit != "entry_limit" {
		t.Fatal("common scan entry cap ignored")
	}
	cfg.ScanTimeout = time.Nanosecond
	snapshot, err = ScanCommon(context.Background(), cfg)
	if err != nil || snapshot.Roots[0].Complete || snapshot.Roots[0].ScanLimit != "time_limit" {
		t.Fatal("common scan deadline ignored")
	}
}

func TestCommonRunRejectsUnscopedRootsBeforeTraversal(t *testing.T) {
	for _, cfg := range []Config{
		{Username: "codex", SocketPath: "/tmp/nonexistent.sock"},
		{SocketPath: "/tmp/nonexistent.sock", Roots: []RootConfig{{Label: "common", Path: "/home/codex"}}},
		{SocketPath: "/tmp/nonexistent.sock", Roots: []RootConfig{{Label: "common", Path: "/common/project"}}},
		{SocketPath: "/tmp/nonexistent.sock", Roots: []RootConfig{{Label: "home", Path: "/common"}}},
	} {
		if RunCommon(context.Background(), cfg) == nil {
			t.Fatal("unscoped production common scan accepted")
		}
	}
	if _, err := Scan(context.Background(), Config{Username: "codex", Roots: []RootConfig{{Label: "common", Path: t.TempDir()}}}); err == nil {
		t.Fatal("account scanner accepted common label")
	}
}

func TestMetadataOpenRefusesMountCrossingsAndAncestorTraversal(t *testing.T) {
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	rootInfo, err := os.Stat("/")
	if err != nil {
		t.Fatal(err)
	}
	procInfo, err := os.Stat("/proc")
	if err != nil {
		t.Skip("proc mount unavailable")
	}
	if rootInfo.Sys().(*syscall.Stat_t).Dev == procInfo.Sys().(*syscall.Stat_t).Dev {
		t.Skip("proc is not a separate filesystem mount")
	}
	if opened, err := openWithinMount(fd, "proc", openPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC); err != syscall.EXDEV {
		if opened >= 0 {
			_ = syscall.Close(opened)
		}
		t.Fatalf("mount crossing not rejected: %v", err)
	}
	root := t.TempDir()
	rootFD, err := openRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(rootFD)
	if opened, err := openWithinMount(rootFD, "../", openPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC); err != syscall.EXDEV {
		if opened >= 0 {
			_ = syscall.Close(opened)
		}
		t.Fatalf("ancestor traversal not rejected: %v", err)
	}
}

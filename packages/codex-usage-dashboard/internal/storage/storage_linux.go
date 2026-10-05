//go:build linux

// Package storage measures inode metadata, never file contents. It runs under
// the account being measured; the receiving Unix socket authenticates its UID.
package storage

import (
	"container/heap"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"codex-usage-dashboard/internal/model"
)

const (
	defaultScanTimeout = 20 * time.Second
	defaultMaxEntries  = 250_000
	maxWalkDepth       = 128
	openPath           = 0x200000 // Linux O_PATH; obtain metadata without opening file data.
)

type RootConfig struct{ Label, Path string }

type Config struct {
	Username         string
	SocketPath       string
	Roots            []RootConfig
	ScanTimeout      time.Duration
	MaxEntries       int
	DucBin           string
	DatabaseDir      string
	IndexLock        string
	IndexMaxAge      time.Duration
	progressReporter func(context.Context, model.StorageSnapshot) error
	progressInterval time.Duration
}

// Run performs one bounded scan and publishes it. Scheduling is owned by the
// systemd timer, so no background app server or authentication reader is needed.
func Run(ctx context.Context, cfg Config) error {
	if cfg.SocketPath == "" {
		return errors.New("storage socket is required")
	}
	// Fail closed before traversing anything: the production command may only
	// measure the named account's conventional home and shared roots. Scan
	// remains independently testable with temporary fixture paths.
	scoped := model.StorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Username: cfg.Username, ObservedAt: time.Now().UTC()}
	for _, root := range cfg.Roots {
		scoped.Roots = append(scoped.Roots, model.StorageRoot{Label: root.Label, Path: root.Path, State: "unavailable"})
	}
	if scoped.Validate() != nil {
		return errors.New("storage roots are outside account scope")
	}
	if cfg.DucBin != "" {
		cfg.progressReporter = func(ctx context.Context, snapshot model.StorageSnapshot) error {
			if snapshot.Validate() != nil {
				return errors.New("invalid storage progress snapshot")
			}
			return publish(ctx, cfg.SocketPath, snapshot)
		}
	}
	snapshot, err := Scan(ctx, cfg)
	if err != nil {
		return err
	}
	if err := snapshot.Validate(); err != nil {
		return errors.New("invalid storage snapshot")
	}
	return publish(ctx, cfg.SocketPath, snapshot)
}

// Scan accepts any clean absolute fixture root; production publication and
// the hub independently enforce the conventional account-owned root paths.
func Scan(ctx context.Context, cfg Config) (model.StorageSnapshot, error) {
	return scan(ctx, cfg, false)
}

// RunCommon measures only /common as a dedicated service account. Its peer UID
// must be independently registered with the hub; normal account collectors
// cannot publish host-level data. No elevated filesystem capability is needed.
func RunCommon(ctx context.Context, cfg Config) error {
	if cfg.SocketPath == "" || cfg.Username != "" {
		return errors.New("common storage requires a socket and no account username")
	}
	if len(cfg.Roots) == 0 {
		cfg.Roots = []RootConfig{{Label: "common", Path: "/common"}}
	}
	if len(cfg.Roots) != 1 || cfg.Roots[0].Label != "common" || cfg.Roots[0].Path != "/common" {
		return errors.New("common storage root is outside host scope")
	}
	if cfg.DucBin != "" {
		cfg.progressReporter = func(ctx context.Context, snapshot model.StorageSnapshot) error {
			common := model.CommonStorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Scope: "common", ObservedAt: snapshot.ObservedAt, Roots: snapshot.Roots}
			if common.Validate() != nil {
				return errors.New("invalid common storage progress snapshot")
			}
			return publishSnapshot(ctx, cfg.SocketPath, common)
		}
	}
	snapshot, err := ScanCommon(ctx, cfg)
	if err != nil {
		return err
	}
	if snapshot.Validate() != nil {
		return errors.New("invalid common storage snapshot")
	}
	return publishSnapshot(ctx, cfg.SocketPath, snapshot)
}

// ScanCommon accepts clean fixture paths for tests; RunCommon and the receiving
// hub both require /common. It shares all bounded metadata-only walker rules.
func ScanCommon(ctx context.Context, cfg Config) (model.CommonStorageSnapshot, error) {
	snapshot, err := scan(ctx, cfg, true)
	if err != nil {
		return model.CommonStorageSnapshot{}, err
	}
	return model.CommonStorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Scope: "common", ObservedAt: snapshot.ObservedAt, Roots: snapshot.Roots}, nil
}

func scan(ctx context.Context, cfg Config, common bool) (model.StorageSnapshot, error) {
	if cfg.DucBin != "" {
		return scanDuc(ctx, cfg, common)
	}
	if (!common && cfg.Username == "") || (common && cfg.Username != "") || len(cfg.Roots) == 0 || len(cfg.Roots) > model.MaxStorageRoots || (common && len(cfg.Roots) != 1) {
		return model.StorageSnapshot{}, errors.New("storage account and roots are required")
	}
	labels := make(map[string]bool)
	for _, root := range cfg.Roots {
		validLabel := (common && root.Label == "common") || (!common && (root.Label == "home" || root.Label == "shared"))
		if !validLabel || labels[root.Label] || !filepath.IsAbs(root.Path) || filepath.Clean(root.Path) != root.Path || root.Path == "/" {
			return model.StorageSnapshot{}, errors.New("invalid storage root configuration")
		}
		labels[root.Label] = true
	}
	if cfg.ScanTimeout <= 0 || cfg.ScanTimeout > defaultScanTimeout {
		cfg.ScanTimeout = defaultScanTimeout
	}
	if cfg.MaxEntries <= 0 || cfg.MaxEntries > defaultMaxEntries {
		cfg.MaxEntries = defaultMaxEntries
	}
	scanCtx, cancel := context.WithTimeout(ctx, cfg.ScanTimeout)
	defer cancel()
	snapshot := model.StorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Username: cfg.Username, Roots: make([]model.StorageRoot, 0, len(cfg.Roots))}
	trees := make([][]*directoryNode, 0, len(cfg.Roots))
	// Reserve time and an entry budget for every root. A busy home must not
	// consume the shared directory's opportunity to report, and the total
	// account deadline stays unchanged to bound recurring metadata work.
	rootTimeout := cfg.ScanTimeout / time.Duration(len(cfg.Roots))
	if rootTimeout <= 0 {
		rootTimeout = time.Nanosecond
	}
	for _, rootCfg := range cfg.Roots {
		rootCtx, rootCancel := context.WithTimeout(scanCtx, rootTimeout)
		w := walker{ctx: rootCtx, remaining: cfg.MaxEntries}
		root, tree := w.scanRoot(rootCfg)
		rootCancel()
		snapshot.Roots = append(snapshot.Roots, root)
		trees = append(trees, tree)
	}
	if ctx.Err() != nil {
		return model.StorageSnapshot{}, ctx.Err()
	}
	selectDirectories(snapshot.Roots, trees)
	snapshot.ObservedAt = time.Now().UTC()
	return snapshot, nil
}

type inodeKey struct{ device, inode uint64 }
type directoryNode struct {
	name, path          string
	allocated, apparent int64
	children            []*directoryNode
	childCount          int
}
type walkResult struct {
	allocated, apparent int64
	node                *directoryNode
}
type walker struct {
	ctx       context.Context
	remaining int
}
type rootWalk struct {
	root   *model.StorageRoot
	device uint64
	seen   map[inodeKey]bool
}

func (w *walker) scanRoot(cfg RootConfig) (model.StorageRoot, []*directoryNode) {
	root := model.StorageRoot{Label: cfg.Label, Path: cfg.Path, State: "unavailable", Directories: []model.StorageDirectory{}}
	if w.stopped() {
		root.ScanLimit = w.scanLimit()
		return root, nil
	}
	fd, err := openRoot(cfg.Path)
	if err != nil {
		root.SkippedEntries = 1
		return root, nil
	}
	defer syscall.Close(fd)
	var stat syscall.Stat_t
	if syscall.Fstat(fd, &stat) != nil {
		root.SkippedEntries = 1
		return root, nil
	}
	root.State, root.Complete = "ok", true
	rw := rootWalk{root: &root, device: uint64(stat.Dev), seen: make(map[inodeKey]bool)}
	w.remaining--
	root.Entries++
	rw.seen[inodeKey{uint64(stat.Dev), stat.Ino}] = true
	result := w.walk(fd, "", "", 0, stat, &rw)
	root.AllocatedBytes, root.ApparentBytes = result.allocated, result.apparent
	if !root.Complete {
		root.State = "partial"
		root.ScanLimit = w.scanLimit()
	}
	return root, result.node.children
}

// Opening every path component relative to the previous directory prohibits
// symlinks in ancestors as well as at the account root itself.
func openRoot(path string) (int, error) {
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, component := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		next, nextErr := syscall.Openat(fd, component, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		_ = syscall.Close(fd)
		if nextErr != nil {
			return -1, nextErr
		}
		fd = next
	}
	return fd, nil
}

func (w *walker) stopped() bool { return w.remaining <= 0 || w.ctx.Err() != nil }
func (w *walker) scanLimit() string {
	if errors.Is(w.ctx.Err(), context.Canceled) {
		return "cancelled"
	}
	if w.ctx.Err() != nil {
		return "time_limit"
	}
	if w.remaining <= 0 {
		return "entry_limit"
	}
	return ""
}
func (rw *rootWalk) skip() { rw.root.SkippedEntries++; rw.root.Complete = false }

func (w *walker) walk(fd int, name, path string, depth int, stat syscall.Stat_t, rw *rootWalk) walkResult {
	result := walkResult{allocated: blockBytes(stat.Blocks), apparent: positiveSize(stat.Size)}
	if depth <= model.MaxStorageDirectoryDepth {
		result.node = &directoryNode{name: name, path: path, allocated: result.allocated, apparent: result.apparent}
	}
	if depth >= maxWalkDepth || w.ctx.Err() != nil {
		rw.skip()
		return result
	}
	// Duplicate only the directory descriptor. No file data descriptor is
	// ever opened, and each directory is closed before leaving its recursion.
	readFD, err := syscall.Dup(fd)
	if err != nil {
		rw.skip()
		return result
	}
	syscall.CloseOnExec(readFD)
	directory := os.NewFile(uintptr(readFD), "storage-directory")
	defer directory.Close()
	for {
		if w.stopped() {
			rw.skip()
			break
		}
		entries, readErr := directory.ReadDir(128)
		for _, entry := range entries {
			if w.stopped() {
				rw.skip()
				break
			}
			entryName := entry.Name()
			w.remaining--
			rw.root.Entries++
			metadataFD, openErr := openWithinMount(fd, entryName, openPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC)
			if openErr != nil {
				rw.skip()
				continue
			}
			var childStat syscall.Stat_t
			statErr := syscall.Fstat(metadataFD, &childStat)
			_ = syscall.Close(metadataFD)
			if statErr != nil {
				rw.skip()
				continue
			}
			if uint64(childStat.Dev) != rw.device {
				rw.skip()
				continue
			}
			key := inodeKey{uint64(childStat.Dev), childStat.Ino}
			if rw.seen[key] {
				continue
			}
			rw.seen[key] = true
			isDir := childStat.Mode&syscall.S_IFMT == syscall.S_IFDIR
			childResult := walkResult{allocated: blockBytes(childStat.Blocks), apparent: positiveSize(childStat.Size)}
			if isDir {
				if result.node != nil {
					result.node.childCount++
				}
				childFD, childErr := openWithinMount(fd, entryName, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC)
				if childErr != nil {
					rw.skip()
				} else {
					var openedStat syscall.Stat_t
					if syscall.Fstat(childFD, &openedStat) != nil || openedStat.Dev != childStat.Dev || openedStat.Ino != childStat.Ino || openedStat.Mode&syscall.S_IFMT != syscall.S_IFDIR {
						rw.skip()
					} else {
						childPath := entryName
						if path != "" {
							childPath = path + "/" + entryName
						}
						childResult = w.walk(childFD, entryName, childPath, depth+1, childStat, rw)
					}
					_ = syscall.Close(childFD)
				}
				if result.node != nil && childResult.node != nil && safeName(entryName) && len(childResult.node.path) <= 1024 {
					result.node.children = retainLargest(result.node.children, childResult.node)
				}
			}
			result.allocated = safeAdd(result.allocated, childResult.allocated, rw)
			result.apparent = safeAdd(result.apparent, childResult.apparent, rw)
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				rw.skip()
			}
			break
		}
	}
	var finalStat syscall.Stat_t
	if syscall.Fstat(fd, &finalStat) != nil || finalStat.Mtim != stat.Mtim || finalStat.Ctim != stat.Ctim {
		// This is a live estimate rather than an atomic filesystem snapshot.
		// Detect observed directory mutations rather than claiming completeness
		// when entries may have appeared or disappeared during enumeration.
		rw.skip()
	}
	if result.node != nil {
		result.node.allocated, result.node.apparent = result.allocated, result.apparent
	}
	return result
}

func blockBytes(blocks int64) int64 {
	if blocks <= 0 {
		return 0
	}
	if blocks > model.MaxStorageBytes/512 {
		return model.MaxStorageBytes
	}
	return blocks * 512
}
func positiveSize(size int64) int64 {
	if size < 0 {
		return 0
	}
	if size > model.MaxStorageBytes {
		return model.MaxStorageBytes
	}
	return size
}
func safeAdd(a, b int64, rw *rootWalk) int64 {
	if b > model.MaxStorageBytes-a {
		rw.skip()
		return model.MaxStorageBytes
	}
	return a + b
}
func safeName(name string) bool {
	if !utf8.ValidString(name) || strings.TrimSpace(name) == "" || len(name) > 255 {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Cs, r) || unicode.Is(unicode.Co, r) {
			return false
		}
	}
	return true
}
func largestLess(a, b *directoryNode) bool {
	if a.allocated != b.allocated {
		return a.allocated > b.allocated
	}
	return a.path < b.path
}
func retainLargest(children []*directoryNode, child *directoryNode) []*directoryNode {
	children = append(children, child)
	sort.Slice(children, func(i, j int) bool { return largestLess(children[i], children[j]) })
	if len(children) > model.MaxStorageSiblings {
		children = children[:model.MaxStorageSiblings]
	}
	return children
}

type candidate struct {
	node   *directoryNode
	parent *model.StorageDirectory
}
type candidates []candidate

func (h candidates) Len() int           { return len(h) }
func (h candidates) Less(i, j int) bool { return largestLess(h[i].node, h[j].node) }
func (h candidates) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *candidates) Push(value any)    { *h = append(*h, value.(candidate)) }
func (h *candidates) Pop() any {
	old := *h
	value := old[len(old)-1]
	*h = old[:len(old)-1]
	return value
}

// Retaining eight children at each of four visible depths bounds temporary
// trees independently of scanned entry count. A global largest-first frontier
// then limits the public tree to 128 nodes across all account roots.
func selectDirectories(roots []model.StorageRoot, trees [][]*directoryNode) {
	queue := &candidates{}
	remaining := model.MaxStorageDirectoryNodes
	// Reserve each root's top-level directories before expanding the global
	// frontier. Otherwise a large home's descendants could hide all of a
	// smaller shared root's biggest directories despite a complete scan.
	for i, tree := range trees {
		roots[i].Directories = make([]model.StorageDirectory, 0, model.MaxStorageSiblings)
		for _, node := range tree {
			roots[i].Directories = append(roots[i].Directories, publicDirectory(node))
			selected := &roots[i].Directories[len(roots[i].Directories)-1]
			remaining--
			for _, child := range node.children {
				heap.Push(queue, candidate{node: child, parent: selected})
			}
		}
	}
	// Pointers remain valid because every destination slice is allocated with
	// capacity eight before any child is queued.
	for queue.Len() > 0 && remaining > 0 {
		choice := heap.Pop(queue).(candidate)
		node := choice.node
		choice.parent.Directories = append(choice.parent.Directories, publicDirectory(node))
		selected := &choice.parent.Directories[len(choice.parent.Directories)-1]
		remaining--
		for _, child := range node.children {
			heap.Push(queue, candidate{node: child, parent: selected})
		}
	}
	for queue.Len() > 0 {
		choice := heap.Pop(queue).(candidate)
		choice.parent.ChildrenTruncated = true
	}
}

func publicDirectory(node *directoryNode) model.StorageDirectory {
	return model.StorageDirectory{Name: node.name, Path: node.path, AllocatedBytes: node.allocated, ApparentBytes: node.apparent, Directories: make([]model.StorageDirectory, 0, model.MaxStorageSiblings), ChildrenTruncated: node.childCount > len(node.children)}
}

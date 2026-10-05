//go:build linux

package storage

// Duc owns the complete metadata index. This adapter only schedules refreshes,
// commits successful generations, and publishes a bounded directory-only view.
// In production the pinned Duc package has no-follow, no-cross-mount directory
// opens. The legacy scanner remains available for small compatibility fixtures.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"codex-usage-dashboard/internal/model"
)

const (
	defaultIndexMaxAge = 6 * time.Hour
	defaultDucTimeout  = time.Hour
	maxDucTimeout      = 2 * time.Hour
	maxDucCacheBytes   = 256 * 1024
	maxDucWarnings     = 64 * 1024
)

type ducCache struct {
	SchemaVersion int               `json:"schemaVersion"`
	Root          model.StorageRoot `json:"root"`
}

func scanDuc(ctx context.Context, cfg Config, common bool) (model.StorageSnapshot, error) {
	if err := validateDucConfig(cfg, common); err != nil {
		return model.StorageSnapshot{}, err
	}
	if cfg.ScanTimeout <= 0 || cfg.ScanTimeout > maxDucTimeout {
		cfg.ScanTimeout = defaultDucTimeout
	}
	if cfg.IndexMaxAge <= 0 || cfg.IndexMaxAge > 24*time.Hour {
		cfg.IndexMaxAge = defaultIndexMaxAge
	}
	state, err := openDucState(cfg.DatabaseDir)
	if err != nil {
		return model.StorageSnapshot{}, err
	}
	defer state.Close()
	// Referencing the pinned descriptor prevents a renamed/symlinked state
	// parent from redirecting database writes or cache cleanup elsewhere.
	statePath := fmt.Sprintf("/proc/self/fd/%d", state.Fd())
	snapshot := model.StorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Username: cfg.Username, Roots: make([]model.StorageRoot, len(cfg.Roots))}
	cached := make([]bool, len(cfg.Roots))
	for i, rootCfg := range cfg.Roots {
		snapshot.Roots[i], cached[i] = readDucCache(statePath, rootCfg)
	}
	for i, rootCfg := range cfg.Roots {
		if ctx.Err() != nil {
			return model.StorageSnapshot{}, ctx.Err()
		}
		root := snapshot.Roots[i]
		fresh := cached[i] && time.Since(*root.IndexedAt) <= cfg.IndexMaxAge
		if !fresh {
			unlock, acquired, lockErr := acquireDucLock(cfg.IndexLock)
			if lockErr != nil {
				root.IndexProgress = &model.StorageIndexProgress{State: "failed", UpdatedAt: time.Now().UTC()}
				snapshot.Roots[i] = root
				publishDucHeartbeat(ctx, cfg, snapshot)
				return model.StorageSnapshot{}, lockErr
			}
			if acquired {
				// Bound each root independently. In particular, a large home
				// never consumes the shared root's complete-index deadline.
				rootCtx, cancel := context.WithTimeout(ctx, cfg.ScanTimeout)
				progress := newDucProgress()
				type result struct {
					root model.StorageRoot
					err  error
				}
				done := make(chan result, 1)
				go func() {
					updated, err := refreshDucRoot(rootCtx, cfg, rootCfg, state, progress)
					done <- result{updated, err}
				}()
				root.IndexProgress = progress.snapshot("")
				snapshot.Roots[i] = root
				publishDucHeartbeat(ctx, cfg, snapshot)
				interval := cfg.progressInterval
				if interval <= 0 || interval > ducHeartbeatInterval {
					interval = ducHeartbeatInterval
				}
				ticker := time.NewTicker(interval)
				var finished result
			waitRefresh:
				for {
					select {
					case finished = <-done:
						break waitRefresh
					case <-ticker.C:
					case <-progress.changed:
					}
					root.IndexProgress = progress.snapshot("")
					snapshot.Roots[i] = root
					publishDucHeartbeat(ctx, cfg, snapshot)
				}
				ticker.Stop()
				cancel()
				unlock()
				if finished.err == nil {
					root = finished.root
				} else {
					root.IndexProgress = progress.snapshot("failed")
					// Adapter errors are fixed messages. Never log Duc's raw
					// diagnostics, which may contain private file names.
					log.Printf("Duc %s refresh did not publish a new index: %v", rootCfg.Label, finished.err)
				}
				snapshot.Roots[i] = root
				publishDucHeartbeat(ctx, cfg, snapshot)
			} else {
				root.IndexProgress = &model.StorageIndexProgress{State: "waiting", UpdatedAt: time.Now().UTC()}
				snapshot.Roots[i] = root
				publishDucHeartbeat(ctx, cfg, snapshot)
			}
		}
		// A timeout, error, or another account's active refresh does not
		// replace a previously complete report with a misleading prefix.
		snapshot.Roots[i] = root
	}
	if ctx.Err() != nil {
		return model.StorageSnapshot{}, ctx.Err()
	}
	boundDucSnapshot(snapshot.Roots)
	// Root IndexedAt, not publication time, describes cache freshness.
	snapshot.ObservedAt = time.Now().UTC()
	return snapshot, nil
}

func validateDucConfig(cfg Config, common bool) error {
	if (!common && cfg.Username == "") || (common && cfg.Username != "") || len(cfg.Roots) == 0 || len(cfg.Roots) > model.MaxStorageRoots || (common && len(cfg.Roots) != 1) {
		return errors.New("storage account and roots are required")
	}
	labels := make(map[string]bool)
	for _, root := range cfg.Roots {
		validLabel := (common && root.Label == "common") || (!common && (root.Label == "home" || root.Label == "shared"))
		if !validLabel || labels[root.Label] || !cleanAbsolutePath(root.Path) || root.Path == "/" {
			return errors.New("invalid storage root configuration")
		}
		labels[root.Label] = true
	}
	if !cleanAbsolutePath(cfg.DucBin) || !cleanAbsolutePath(cfg.DatabaseDir) || cfg.DatabaseDir == "/" || (cfg.IndexLock != "" && !cleanAbsolutePath(cfg.IndexLock)) {
		return errors.New("invalid Duc configuration")
	}
	return nil
}

func cleanAbsolutePath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && !strings.ContainsRune(path, 0)
}

func openDucState(path string) (*os.File, error) {
	fd, err := openRoot(path)
	if err != nil {
		return nil, errors.New("cannot open private Duc state directory")
	}
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		_ = syscall.Close(fd)
		return nil, errors.New("Duc state directory must be private and service-owned")
	}
	return os.NewFile(uintptr(fd), "duc-state"), nil
}

// All services share a single pre-created, read-only lock file. An account can
// flock it without having write access to the file or its parent directory.
func acquireDucLock(path string) (func(), bool, error) {
	if path == "" {
		return func() {}, true, nil
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, errors.New("cannot open Duc index lock")
	}
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		_ = syscall.Close(fd)
		return nil, false, errors.New("invalid Duc index lock")
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return func() {}, false, nil
		}
		return nil, false, errors.New("cannot acquire Duc index lock")
	}
	return func() { _ = syscall.Flock(fd, syscall.LOCK_UN); _ = syscall.Close(fd) }, true, nil
}

func unavailableDucRoot(cfg RootConfig) model.StorageRoot {
	return model.StorageRoot{Label: cfg.Label, Path: cfg.Path, Scanner: "duc", State: "unavailable", Directories: []model.StorageDirectory{}}
}

func readDucCache(statePath string, cfg RootConfig) (model.StorageRoot, bool) {
	unavailable := unavailableDucRoot(cfg)
	fd, err := syscall.Open(filepath.Join(statePath, cfg.Label+".json"), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return unavailable, false
	}
	file := os.NewFile(uintptr(fd), "duc-cache")
	defer file.Close()
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || st.Size <= 0 || st.Size > maxDucCacheBytes {
		return unavailable, false
	}
	decoder := json.NewDecoder(io.LimitReader(file, maxDucCacheBytes+1))
	decoder.DisallowUnknownFields()
	var cache ducCache
	if decoder.Decode(&cache) != nil || requireJSONEnd(decoder) != nil || cache.SchemaVersion != 1 || cache.Root.Label != cfg.Label || cache.Root.Path != cfg.Path || !validDucRoot(cache.Root) {
		return unavailable, false
	}
	return cache.Root, true
}

func validDucRoot(root model.StorageRoot) bool {
	if root.Scanner != "duc" || root.IndexProgress != nil || (root.State != "ok" && root.State != "partial") || root.Entries < 1 || root.ScanLimit != "" || root.IndexedAt == nil || root.IndexedAt.After(time.Now().Add(5*time.Minute)) {
		return false
	}
	// Reuse the public model's bounds even for arbitrary fixture root paths.
	root.Label, root.Path = "home", "/home/codex"
	return (model.StorageSnapshot{SchemaVersion: model.StorageSchemaVersion, Username: "codex", ObservedAt: time.Now().UTC(), Roots: []model.StorageRoot{root}}).Validate() == nil
}

func refreshDucRoot(ctx context.Context, cfg Config, rootCfg RootConfig, state *os.File, progress *ducProgress) (model.StorageRoot, error) {
	rootFD, err := openRoot(rootCfg.Path)
	if err != nil {
		return model.StorageRoot{}, errors.New("cannot open Duc scan root")
	}
	defer syscall.Close(rootFD)
	var before syscall.Stat_t
	if syscall.Fstat(rootFD, &before) != nil {
		return model.StorageRoot{}, errors.New("cannot stat Duc scan root")
	}
	statePath := fmt.Sprintf("/proc/self/fd/%d", state.Fd())
	stage, err := os.MkdirTemp(statePath, ".duc-stage-")
	if err != nil {
		return model.StorageRoot{}, errors.New("cannot stage Duc index")
	}
	// Only these fixed, service-owned outputs are removed. Never recursively
	// delete a path or directory from the measured account's tree.
	defer func() {
		_ = os.Remove(filepath.Join(stage, "index.db"))
		_ = os.Remove(filepath.Join(stage, "report.json"))
		_ = os.Remove(stage)
	}()
	stageName := filepath.Base(stage)
	childStage := "/proc/self/fd/3/" + stageName
	database := childStage + "/index.db"
	index := ducCommand(ctx, cfg.DucBin, state, childStage, "index", "--database="+database, "--one-file-system", "--check-hard-links", "--hide-file-names", "--max-depth=5", "--progress", "--bytes", rootCfg.Path)
	index.Stdout = &ducProgressWriter{progress: progress}
	warnings := &boundedWarnings{}
	index.Stderr = warnings
	if index.Run() != nil {
		return model.StorageRoot{}, errors.New("Duc index did not finish")
	}
	indexWarnings := warnings.entries()
	// Do not commit an index whose conventional root was swapped while the
	// helper was running. The hardened Duc child pins every opened directory.
	afterFD, err := openRoot(rootCfg.Path)
	if err != nil {
		return model.StorageRoot{}, errors.New("Duc scan root changed")
	}
	var after syscall.Stat_t
	statErr := syscall.Fstat(afterFD, &after)
	_ = syscall.Close(afterFD)
	if statErr != nil || before.Dev != after.Dev || before.Ino != after.Ino {
		return model.StorageRoot{}, errors.New("Duc scan root changed")
	}
	completed := time.Now().UTC()
	progress.phase("exporting")
	export := ducCommand(ctx, cfg.DucBin, state, childStage, "json", "--database="+database, "--exclude-files", rootCfg.Path)
	warnings = &boundedWarnings{}
	export.Stderr = warnings
	stdout, err := export.StdoutPipe()
	if err != nil {
		return model.StorageRoot{}, errors.New("cannot read Duc directory export")
	}
	if export.Start() != nil {
		return model.StorageRoot{}, errors.New("cannot start Duc directory export")
	}
	root, parseErr := parseDucExport(stdout, rootCfg, completed)
	if indexWarnings != 0 {
		root.State, root.Complete, root.SkippedEntries = "partial", false, indexWarnings
	}
	if parseErr != nil {
		_ = syscall.Kill(-export.Process.Pid, syscall.SIGKILL)
	}
	waitErr := export.Wait()
	if parseErr != nil || waitErr != nil || warnings.count != 0 || !validDucRoot(root) {
		return model.StorageRoot{}, errors.New("invalid Duc directory export")
	}
	encoded, err := json.Marshal(ducCache{SchemaVersion: 1, Root: root})
	if err != nil || len(encoded) > maxDucCacheBytes {
		return model.StorageRoot{}, errors.New("Duc cache exceeds report bounds")
	}
	if err := writePrivateDucReport(filepath.Join(stage, "report.json"), encoded); err != nil {
		return model.StorageRoot{}, err
	}
	dbPath := filepath.Join(stage, "index.db")
	if err := protectDucDatabase(dbPath); err != nil {
		return model.StorageRoot{}, errors.New("cannot protect Duc database")
	}
	if err := os.Rename(dbPath, filepath.Join(statePath, rootCfg.Label+".db")); err != nil {
		return model.StorageRoot{}, errors.New("cannot commit Duc database")
	}
	if err := os.Rename(filepath.Join(stage, "report.json"), filepath.Join(statePath, rootCfg.Label+".json")); err != nil {
		return model.StorageRoot{}, errors.New("cannot commit Duc report")
	}
	_ = state.Sync()
	return root, nil
}

func protectDucDatabase(path string) error {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Uid != uint32(os.Geteuid()) {
		return errors.New("invalid Duc database file")
	}
	return syscall.Fchmod(fd, 0600)
}

func writePrivateDucReport(path string, encoded []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("cannot stage Duc report")
	}
	_, writeErr := file.Write(encoded)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errors.New("cannot stage Duc report")
	}
	return nil
}

func ducCommand(ctx context.Context, binary string, state *os.File, home string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "LC_ALL=C", "LANG=C", "PATH=/nonexistent"}
	cmd.ExtraFiles = []*os.File{state}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// Warnings can contain private names; only their presence matters. Consume
// them without retaining any names or letting a noisy process fill memory.
type boundedWarnings struct{ count, lines int }

func (b *boundedWarnings) Write(p []byte) (int, error) {
	if b.count < maxDucWarnings {
		for _, c := range p {
			if c == '\n' && b.lines < maxDucWarnings {
				b.lines++
			}
		}
		b.count += len(p)
		if b.count > maxDucWarnings {
			b.count = maxDucWarnings
		}
	}
	return len(p), nil
}

func (b *boundedWarnings) entries() int64 {
	if b.count == 0 {
		return 0
	}
	if b.lines == 0 {
		return 1
	}
	return int64(b.lines)
}

func requireJSONEnd(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing Duc JSON")
	}
	return nil
}

func parseDucExport(reader io.Reader, cfg RootConfig, completed time.Time) (model.StorageRoot, error) {
	decoder := json.NewDecoder(reader)
	node, count, err := parseDucNode(decoder, "", 0)
	if err != nil || requireJSONEnd(decoder) != nil || node.name != cfg.Path || count >= model.MaxStorageBytes {
		return model.StorageRoot{}, errors.New("invalid Duc JSON root")
	}
	// Duc's root JSON count sums the indexed entries and excludes the root
	// directory itself. Keep our original root-inclusive entry convention.
	root := model.StorageRoot{Label: cfg.Label, Path: cfg.Path, Scanner: "duc", IndexedAt: &completed, State: "ok", Complete: true, AllocatedBytes: node.allocated, ApparentBytes: node.apparent, Entries: count + 1}
	roots := []model.StorageRoot{root}
	selectDirectories(roots, [][]*directoryNode{node.children})
	return roots[0], nil
}

// Streaming parsing bounds memory independently of directory count. The Duc
// index stores at most four directory levels, and only eight largest safe
// children at each level survive in the temporary/public report tree.
func parseDucNode(decoder *json.Decoder, parent string, depth int) (*directoryNode, int64, error) {
	if depth > model.MaxStorageDirectoryDepth {
		return nil, 0, errors.New("Duc export exceeds directory depth")
	}
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, 0, errors.New("invalid Duc directory object")
	}
	node := &directoryNode{}
	visible := true
	var count int64
	seen := make(map[string]bool, 5)
	var childAllocated, childApparent int64
	for decoder.More() {
		keyToken, err := decoder.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok || seen[key] {
			return nil, 0, errors.New("invalid Duc directory field")
		}
		seen[key] = true
		switch key {
		case "name":
			var raw json.RawMessage
			if err := decoder.Decode(&raw); err != nil || json.Unmarshal(raw, &node.name) != nil || len(node.name) > 4096 {
				return nil, 0, errors.New("invalid Duc directory name")
			}
			if depth > 0 && (!utf8.Valid(raw) || !safeName(node.name) || node.name == "." || node.name == ".." || strings.Contains(node.name, "/")) {
				visible = false
			}
			node.path = node.name
			if depth == 0 {
				node.path = ""
			} else if parent != "" {
				node.path = parent + "/" + node.name
			}
			if len(node.path) > 1024 {
				visible = false
			}
		case "count":
			if err := decoder.Decode(&count); err != nil || count < 0 || (depth > 0 && count == 0) || count > model.MaxStorageBytes {
				return nil, 0, errors.New("invalid Duc metadata count")
			}
		case "size_actual":
			if err := decoder.Decode(&node.allocated); err != nil || node.allocated < 0 || node.allocated > model.MaxStorageBytes {
				return nil, 0, errors.New("invalid Duc allocated size")
			}
		case "size_apparent":
			if err := decoder.Decode(&node.apparent); err != nil || node.apparent < 0 || node.apparent > model.MaxStorageBytes {
				return nil, 0, errors.New("invalid Duc apparent size")
			}
		case "children":
			// Duc emits name before children. Requiring that order avoids
			// retaining an unbounded tree just to reconstruct its paths.
			if !seen["name"] {
				return nil, 0, errors.New("Duc directory name must precede children")
			}
			start, err := decoder.Token()
			if err != nil || start != json.Delim('[') {
				return nil, 0, errors.New("invalid Duc directory children")
			}
			for decoder.More() {
				child, _, err := parseDucNode(decoder, node.path, depth+1)
				if err != nil || child.allocated > model.MaxStorageBytes-childAllocated || child.apparent > model.MaxStorageBytes-childApparent {
					return nil, 0, errors.New("invalid Duc child totals")
				}
				childAllocated += child.allocated
				childApparent += child.apparent
				node.childCount++
				if child.name != "" {
					node.children = retainLargest(node.children, child)
				}
			}
			end, err := decoder.Token()
			if err != nil || end != json.Delim(']') {
				return nil, 0, errors.New("invalid Duc directory children terminator")
			}
		default:
			return nil, 0, errors.New("unknown Duc directory field")
		}
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') || len(seen) != 5 || childAllocated > node.allocated || childApparent > node.apparent || (count == 0 && (node.allocated != 0 || node.apparent != 0 || node.childCount != 0)) {
		return nil, 0, errors.New("inconsistent Duc directory totals")
	}
	if !visible {
		// Metadata totals still include this directory. Only its unsafe
		// display name/subtree is omitted, never exposed or made into a
		// fabricated replacement-character name by encoding/json.
		node.name, node.children = "", nil
	}
	return node, count, nil
}

func boundDucSnapshot(roots []model.StorageRoot) {
	// Each private per-root cache has at most128nodes. Reapply the existing
	// global128-node budget when two independently cached roots are merged.
	trees := make([][]*directoryNode, 0, len(roots))
	var convert func(model.StorageDirectory) *directoryNode
	convert = func(dir model.StorageDirectory) *directoryNode {
		node := &directoryNode{name: dir.Name, path: dir.Path, allocated: dir.AllocatedBytes, apparent: dir.ApparentBytes, childCount: len(dir.Directories)}
		if dir.ChildrenTruncated {
			node.childCount++
		}
		for _, child := range dir.Directories {
			node.children = append(node.children, convert(child))
		}
		return node
	}
	for _, root := range roots {
		tree := make([]*directoryNode, 0, len(root.Directories))
		for _, dir := range root.Directories {
			tree = append(tree, convert(dir))
		}
		trees = append(trees, tree)
	}
	selectDirectories(roots, trees)
}

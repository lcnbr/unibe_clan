//go:build linux

package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func TestDucProgressCRFramesAreBoundedStrictMonotonicAndPrivate(t *testing.T) {
	progress := newDucProgress()
	writer := &ducProgressWriter{progress: progress}
	frame := "\x1b[K[---#----] Indexed 123456b in 123 files and 45 directories\r"
	for _, b := range []byte(frame) {
		if n, err := writer.Write([]byte{b}); n != 1 || err != nil {
			t.Fatal("chunked progress write failed")
		}
	}
	p := progress.snapshot("")
	if p.Files == nil || *p.Files != 123 || p.Directories == nil || *p.Directories != 45 || p.AllocatedBytes == nil || *p.AllocatedBytes != 123456 {
		t.Fatalf("valid exact counters missing: %+v", p)
	}
	for _, invalid := range []string{
		"filename-private-key-token\r",
		"\x1b[K[---#----] Indexed 123456b in 123 private files and 45 directories\r",
		"\x1b[K[---#----] Indexed 9223372036854775808b in 123 files and 45 directories\r",
		"\x1b[K[---#----] Indexed 12b in 1 files and 1 directories\r",
		strings.Repeat("secret-name", 100000) + "\r",
	} {
		writer.Write([]byte(invalid))
	}
	p = progress.snapshot("")
	encoded, _ := json.Marshal(p)
	if *p.Files != 123 || *p.Directories != 45 || *p.AllocatedBytes != 123456 || bytes.Contains(encoded, []byte("private")) || bytes.Contains(encoded, []byte("secret")) || writer.used != 0 || writer.overlong {
		t.Fatalf("invalid frame changed counters or leaked diagnostics: %s", encoded)
	}
	writer.Write([]byte("\x1b[K[----#---] Indexed 123457b in 124 files and 46 directories\r\n"))
	if got := progress.snapshot(""); *got.Files != 124 || *got.Directories != 46 || *got.AllocatedBytes != 123457 {
		t.Fatalf("parser did not recover after oversized garbage: %+v", got)
	}
}

func recordDucHeartbeats(t *testing.T, cfg *Config) *[]model.StorageSnapshot {
	t.Helper()
	reports := &[]model.StorageSnapshot{}
	cfg.progressInterval = 10 * time.Millisecond
	cfg.progressReporter = func(ctx context.Context, snapshot model.StorageSnapshot) error {
		if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
			t.Error("heartbeat has no bounded live publishing context")
		}
		encoded, err := json.Marshal(snapshot)
		if err != nil || bytes.Contains(encoded, []byte("private-file-name-must-never-be-published")) {
			t.Error("heartbeat leaked diagnostic names")
		}
		var copy model.StorageSnapshot
		if err := json.Unmarshal(encoded, &copy); err != nil {
			return err
		}
		*reports = append(*reports, copy)
		return nil
	}
	return reports
}

func TestDucProgressLifecycleUsesHeartbeatsWithoutChangingCachedTotals(t *testing.T) {
	cfg := fakeDucConfig(t)
	first, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	indexedAt := *first.Roots[0].IndexedAt
	writeDucMarker(t, cfg, "progress")
	cfg.IndexMaxAge = time.Nanosecond
	reports := recordDucHeartbeats(t, &cfg)
	finished, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	var sawIndexing, sawCounter, sawExporting, sawQuietHeartbeat bool
	var previous *model.StorageIndexProgress
	for _, report := range *reports {
		root := report.Roots[0]
		p := root.IndexProgress
		if p == nil {
			continue
		}
		if root.IndexedAt == nil || !root.IndexedAt.Equal(indexedAt) || root.AllocatedBytes != first.Roots[0].AllocatedBytes || !root.Complete {
			t.Fatalf("progress changed committed totals/timestamp: %+v", root)
		}
		sawIndexing = sawIndexing || p.State == "indexing"
		sawExporting = sawExporting || p.State == "exporting"
		sawCounter = sawCounter || p.Files != nil && *p.Files == 2 && p.AllocatedBytes != nil && *p.AllocatedBytes == 100
		if previous != nil && previous.State == p.State && p.UpdatedAt.After(previous.UpdatedAt) {
			unchangedCounter := previous.Files == nil && p.Files == nil || previous.Files != nil && p.Files != nil && *previous.Files == *p.Files
			sawQuietHeartbeat = sawQuietHeartbeat || unchangedCounter
		}
		previous = p
	}
	if !sawIndexing || !sawCounter || !sawExporting || !sawQuietHeartbeat {
		t.Fatalf("missing lifecycle/counter/quiet heartbeat: indexing=%v counter=%v exporting=%v quiet=%v", sawIndexing, sawCounter, sawExporting, sawQuietHeartbeat)
	}
	if finished.Roots[0].IndexProgress != nil || len(*reports) == 0 || (*reports)[len(*reports)-1].Roots[0].IndexProgress != nil || !finished.Roots[0].IndexedAt.After(indexedAt) {
		t.Fatal("successful index did not clear live progress and update completion time")
	}
	cache, err := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
	if err != nil || bytes.Contains(cache, []byte("indexProgress")) {
		t.Fatal("live progress persisted into complete cache")
	}
}

func TestDucProgressFailureAndCancellationKeepCacheAndPublishTerminalState(t *testing.T) {
	for _, failure := range []string{"fail", "slow"} {
		t.Run(failure, func(t *testing.T) {
			cfg := fakeDucConfig(t)
			first, err := Scan(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
			writeDucMarker(t, cfg, failure)
			cfg.IndexMaxAge = time.Nanosecond
			reports := recordDucHeartbeats(t, &cfg)
			ctx := context.Background()
			if failure == "slow" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 60*time.Millisecond)
				defer cancel()
			}
			returned, err := Scan(ctx, cfg)
			if failure == "slow" && !errors.Is(err, context.DeadlineExceeded) || failure == "fail" && err != nil {
				t.Fatalf("unexpected terminal error: %v", err)
			}
			if len(*reports) < 2 {
				t.Fatal("no live/terminal heartbeats")
			}
			last := (*reports)[len(*reports)-1].Roots[0]
			if last.IndexProgress == nil || last.IndexProgress.State != "failed" || last.IndexedAt == nil || !last.IndexedAt.Equal(*first.Roots[0].IndexedAt) || last.AllocatedBytes != first.Roots[0].AllocatedBytes {
				t.Fatalf("failure/cancellation lost completed cache or live terminal state: %+v", last)
			}
			if failure == "fail" && (returned.Roots[0].IndexProgress == nil || returned.Roots[0].IndexProgress.State != "failed") {
				t.Fatal("normal failure return lacks terminal status")
			}
			after, _ := os.ReadFile(filepath.Join(cfg.DatabaseDir, "home.json"))
			if !bytes.Equal(before, after) {
				t.Fatal("failed progress refresh changed cache")
			}
		})
	}
}

func TestDucLockWaitingIsNotActiveAndHasNoInventedCounters(t *testing.T) {
	cfg := fakeDucConfig(t)
	cfg.IndexLock = filepath.Join(t.TempDir(), "index.lock")
	if err := os.WriteFile(cfg.IndexLock, nil, 0400); err != nil {
		t.Fatal(err)
	}
	unlock, acquired, err := acquireDucLock(cfg.IndexLock)
	if err != nil || !acquired {
		t.Fatal(err)
	}
	defer unlock()
	reports := recordDucHeartbeats(t, &cfg)
	snapshot, err := Scan(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(*reports) != 1 {
		t.Fatalf("busy lock emitted %d heartbeats", len(*reports))
	}
	p := snapshot.Roots[0].IndexProgress
	if p == nil || p.State != "waiting" || p.StartedAt != nil || p.Files != nil || p.Directories != nil || p.AllocatedBytes != nil || snapshot.Roots[0].State != "unavailable" {
		t.Fatalf("waiting collector invented active counters: %+v", snapshot.Roots[0])
	}
}

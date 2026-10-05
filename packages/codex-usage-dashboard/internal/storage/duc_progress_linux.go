//go:build linux

package storage

import (
	"context"
	"log"
	"regexp"
	"strconv"
	"sync"
	"time"

	"codex-usage-dashboard/internal/model"
)

const ducHeartbeatInterval = 5 * time.Second

// --progress --bytes emits CR-separated, exact numeric metadata counters. Its
// moving meter is deliberately ignored: it is an animation, not a percentage.
var ducProgressFrame = regexp.MustCompile("^\x1b\\[K\\[[#-]{8}\\] Indexed ([0-9]+)b in ([0-9]+) files and ([0-9]+) directories$")

type ducProgress struct {
	mu                            sync.Mutex
	state                         string
	startedAt                     time.Time
	files, directories, allocated int64
	haveCounters                  bool
	changed                       chan struct{}
}

func newDucProgress() *ducProgress {
	return &ducProgress{state: "indexing", startedAt: time.Now().UTC(), changed: make(chan struct{}, 1)}
}

func (p *ducProgress) phase(state string) {
	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

func (p *ducProgress) counters(allocated, files, directories int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.haveCounters && (allocated < p.allocated || files < p.files || directories < p.directories) {
		return
	}
	p.allocated, p.files, p.directories, p.haveCounters = allocated, files, directories, true
}

func (p *ducProgress) snapshot(override string) *model.StorageIndexProgress {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.state
	if override != "" {
		state = override
	}
	startedAt := p.startedAt
	progress := &model.StorageIndexProgress{State: state, StartedAt: &startedAt, UpdatedAt: time.Now().UTC()}
	if p.haveCounters {
		files, directories, allocated := p.files, p.directories, p.allocated
		progress.Files, progress.Directories, progress.AllocatedBytes = &files, &directories, &allocated
	}
	return progress
}

// Never buffer arbitrary stdout or publish raw text. Frames longer than this
// fixed buffer, malformed frames, private names, and overflowing numbers are
// discarded while consuming the stream without blocking the child process.
type ducProgressWriter struct {
	progress *ducProgress
	buffer   [256]byte
	used     int
	overlong bool
}

func (w *ducProgressWriter) Write(data []byte) (int, error) {
	for _, c := range data {
		if c == '\r' || c == '\n' {
			if !w.overlong && w.used != 0 {
				w.frame(w.buffer[:w.used])
			}
			w.used, w.overlong = 0, false
			continue
		}
		if w.used == len(w.buffer) {
			w.overlong = true
		}
		if !w.overlong {
			w.buffer[w.used] = c
			w.used++
		}
	}
	return len(data), nil
}

func (w *ducProgressWriter) frame(frame []byte) {
	match := ducProgressFrame.FindSubmatch(frame)
	if len(match) != 4 {
		return
	}
	var values [3]int64
	for i := range values {
		value, err := strconv.ParseInt(string(match[i+1]), 10, 64)
		if err != nil || value < 0 || value > model.MaxStorageBytes {
			return
		}
		values[i] = value
	}
	w.progress.counters(values[0], values[1], values[2])
}

func publishDucHeartbeat(ctx context.Context, cfg Config, snapshot model.StorageSnapshot) {
	if cfg.progressReporter == nil {
		return
	}
	// Preserve completed cache trees while reapplying the global report bounds.
	snapshot.Roots = append([]model.StorageRoot(nil), snapshot.Roots...)
	boundDucSnapshot(snapshot.Roots)
	snapshot.ObservedAt = time.Now().UTC()
	// A cancelled child still gets one bounded terminal notification. Missing
	// that notification is independently handled by the hub's heartbeat TTL.
	reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if cfg.progressReporter(reportCtx, snapshot) != nil {
		log.Print("Duc progress heartbeat could not be published")
	}
}

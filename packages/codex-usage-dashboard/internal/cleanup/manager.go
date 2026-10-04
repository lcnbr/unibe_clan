// Package cleanup exposes exactly one administrator-enabled maintenance action:
// uv's locked, offline cache prune. It never accepts paths or shell commands.
package cleanup

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"sync"
	"time"
)

var usernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,63}$`)

var (
	ErrUnknown  = errors.New("cleanup is unavailable for this user")
	ErrBusy     = errors.New("cleanup already running or cooling down")
	ErrCapacity = errors.New("cleanup capacity reached")
)

type Action struct {
	Username   string     `json:"username"`
	State      string     `json:"state"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Message    string     `json:"message,omitempty"`
}

type Status struct {
	Enabled bool     `json:"enabled"`
	Actions []Action `json:"actions"`
}

type Result struct {
	State string `json:"state"`
}

type Runner func(context.Context, string) Result

type Manager struct {
	mu      sync.Mutex
	ctx     context.Context
	run     Runner
	actions map[string]Action
	active  int
	now     func() time.Time
}

func New(ctx context.Context, users []string, run Runner) (*Manager, error) {
	if run == nil {
		return nil, errors.New("cleanup runner required")
	}
	m := &Manager{ctx: ctx, run: run, actions: make(map[string]Action), now: time.Now}
	for _, user := range users {
		if !usernamePattern.MatchString(user) || m.actions[user].Username != "" {
			return nil, ErrUnknown
		}
		m.actions[user] = Action{Username: user, State: "idle"}
	}
	return m, nil
}

func (m *Manager) Status() Status {
	if m == nil {
		return Status{Actions: []Action{}}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Enabled: true, Actions: make([]Action, 0, len(m.actions))}
	for _, a := range m.actions {
		s.Actions = append(s.Actions, a)
	}
	sort.Slice(s.Actions, func(i, j int) bool { return s.Actions[i].Username < s.Actions[j].Username })
	return s
}

func (m *Manager) Start(user string) (Action, error) {
	if m == nil {
		return Action{}, ErrUnknown
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actions[user]
	if !ok {
		return Action{}, ErrUnknown
	}
	now := m.now().UTC()
	if a.State == "running" || (a.StartedAt != nil && now.Sub(*a.StartedAt) < time.Minute) {
		return Action{}, ErrBusy
	}
	if m.active >= 2 {
		return Action{}, ErrCapacity
	}
	if m.ctx.Err() != nil {
		return Action{}, ErrCapacity
	}
	a = Action{Username: user, State: "running", StartedAt: &now, Message: "Pruning unused uv cache; active apps are not stopped."}
	m.actions[user] = a
	m.active++
	go m.finish(user)
	return a, nil
}

func (m *Manager) finish(user string) {
	ctx, cancel := context.WithTimeout(m.ctx, 95*time.Second)
	defer cancel()
	r := m.run(ctx, user)
	message := "Cleanup failed safely. No apps were stopped; inspect the service journal."
	switch r.State {
	case "succeeded":
		message = "Unused uv cache pruned. ZFS quota counters refresh within about a minute."
	case "busy":
		message = "uv cache is in use. Nothing was forced and no apps were stopped; try again when idle."
	case "no-cache":
		message = "No uv cache directory exists for this user. Nothing was removed."
	default:
		r.State = "failed"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.actions[user]
	finished := m.now().UTC()
	a.State = r.State
	a.FinishedAt = &finished
	a.Message = message
	m.actions[user] = a
	m.active--
}

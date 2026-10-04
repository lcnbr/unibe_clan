package cleanup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func awaitAction(t *testing.T, m *Manager, user, state string) Action {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, action := range m.Status().Actions {
			if action.Username == user && action.State == state {
				return action
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("cleanup %s did not enter %s: %+v", user, state, m.Status())
	return Action{}
}

func TestManagerOnlyConfiguredUsersAndSortedStatus(t *testing.T) {
	for _, users := range [][]string{{"alice", "alice"}, {"../alice"}, {"alice/target"}, {""}, {"Alice"}, {"alice;rm"}} {
		if _, err := New(context.Background(), users, func(context.Context, string) Result { return Result{} }); err == nil {
			t.Fatalf("accepted unsafe users: %q", users)
		}
	}
	if _, err := New(context.Background(), []string{"alice"}, nil); err == nil {
		t.Fatal("accepted missing runner")
	}
	m, err := New(context.Background(), []string{"bob", "alice"}, func(context.Context, string) Result { return Result{State: "no-cache"} })
	if err != nil {
		t.Fatal(err)
	}
	status := m.Status()
	if !status.Enabled || len(status.Actions) != 2 || status.Actions[0].Username != "alice" || status.Actions[1].Username != "bob" {
		t.Fatalf("bad status: %+v", status)
	}
	for _, user := range []string{"mallory", "../alice", "alice/.cache/uv", "/home/alice"} {
		if _, err := m.Start(user); !errors.Is(err, ErrUnknown) {
			t.Fatalf("Start(%q)=%v", user, err)
		}
	}
	var disabled *Manager
	if disabled.Status().Enabled || len(disabled.Status().Actions) != 0 {
		t.Fatal("nil manager enables cleanup")
	}
	if _, err := disabled.Start("alice"); !errors.Is(err, ErrUnknown) {
		t.Fatal("nil manager accepted cleanup")
	}
}

func TestManagerAsyncConcurrencyCooldownAndDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan string, 3)
	release := make(chan struct{})
	m, err := New(ctx, []string{"alice", "bob", "cedric"}, func(ctx context.Context, user string) Result {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 95*time.Second {
			t.Error("runner is not deadline bounded")
		}
		started <- user
		select {
		case <-release:
			return Result{State: "succeeded"}
		case <-ctx.Done():
			return Result{State: "failed"}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return clock }
	for _, user := range []string{"alice", "bob"} {
		action, err := m.Start(user)
		if err != nil || action.State != "running" || action.StartedAt == nil {
			t.Fatalf("start %s=%+v/%v", user, action, err)
		}
	}
	if _, err := m.Start("alice"); !errors.Is(err, ErrBusy) {
		t.Fatalf("duplicate start=%v", err)
	}
	if _, err := m.Start("cedric"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("third active job=%v", err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("job did not start asynchronously")
		}
	}
	close(release)
	for _, user := range []string{"alice", "bob"} {
		action := awaitAction(t, m, user, "succeeded")
		if action.FinishedAt == nil {
			t.Fatal("finished job missing timestamp")
		}
	}
	if _, err := m.Start("alice"); !errors.Is(err, ErrBusy) {
		t.Fatalf("cooldown missing: %v", err)
	}
	m.mu.Lock()
	clock = clock.Add(time.Minute)
	m.mu.Unlock()
	if _, err := m.Start("alice"); err != nil {
		t.Fatalf("expired cooldown rejected: %v", err)
	}
	awaitAction(t, m, "alice", "succeeded")
	cancel()
	if _, err := m.Start("cedric"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("accepted job after cancellation: %v", err)
	}
}

func TestManagerOnlyPublicStatesAndMessages(t *testing.T) {
	for _, state := range []string{"succeeded", "busy", "no-cache", "failed", "private /home/alice/auth.json SECRET"} {
		t.Run(state, func(t *testing.T) {
			m, err := New(context.Background(), []string{"alice"}, func(context.Context, string) Result { return Result{State: state} })
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Start("alice"); err != nil {
				t.Fatal(err)
			}
			expected := state
			if strings.Contains(state, "SECRET") {
				expected = "failed"
			}
			action := awaitAction(t, m, "alice", expected)
			payload, _ := json.Marshal(m.Status())
			if strings.Contains(string(payload), "SECRET") || strings.Contains(string(payload), "/home/") || action.Message == "" {
				t.Fatalf("unsafe public result: %s", payload)
			}
		})
	}
}

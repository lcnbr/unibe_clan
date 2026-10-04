package storage

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"codex-usage-dashboard/internal/model"
)

func TestPublishStorageAcknowledgement(t *testing.T) {
	for _, ok := range []bool{true, false} {
		t.Run(map[bool]string{true: "accepted", false: "rejected"}[ok], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "storage.sock")
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan error, 1)
			go func() {
				conn, err := listener.AcceptUnix()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				payload, err := io.ReadAll(io.LimitReader(conn, maxPayload+1))
				if err != nil {
					done <- err
					return
				}
				var got model.StorageSnapshot
				if err = json.Unmarshal(payload, &got); err != nil {
					done <- err
					return
				}
				if got.Username != "codex" {
					done <- errPublish
					return
				}
				err = json.NewEncoder(conn).Encode(struct {
					OK bool `json:"ok"`
				}{OK: ok})
				done <- err
			}()
			snapshot := model.StorageSnapshot{SchemaVersion: 1, Username: "codex", ObservedAt: time.Now(), Roots: []model.StorageRoot{}}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err = publish(ctx, path, snapshot)
			if (err == nil) != ok {
				t.Fatalf("publish acknowledgement error=%v accepted=%v", err, ok)
			}
			if serverErr := <-done; serverErr != nil {
				t.Fatal(serverErr)
			}
		})
	}
}

func TestPublishDeadlineAndMissingSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if publish(ctx, filepath.Join(t.TempDir(), "missing.sock"), model.StorageSnapshot{}) == nil {
		t.Fatal("missing socket accepted")
	}
}

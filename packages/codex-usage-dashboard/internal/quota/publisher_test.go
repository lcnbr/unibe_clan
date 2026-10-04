package quota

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

func testQuotaSnapshot() model.FilesystemQuotaSnapshot {
	return model.FilesystemQuotaSnapshot{SchemaVersion: 1, Username: "codex", ObservedAt: time.Now().UTC(),
		Roots: []model.FilesystemQuotaRoot{unavailableRoot("home", "/home/codex", "tank/home/codex", "dataset")}}
}

func TestPublishFilesystemQuotaAcknowledgment(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "quota.sock")
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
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
			var got model.FilesystemQuotaSnapshot
			if json.Unmarshal(payload, &got) != nil || got.Username != "codex" || got.Validate() != nil {
				done <- errPublish
				return
			}
			done <- json.NewEncoder(conn).Encode(struct {
				OK bool `json:"ok"`
			}{OK: accepted})
		}()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err = publish(ctx, path, testQuotaSnapshot())
		cancel()
		if (err == nil) != accepted {
			t.Fatal("publisher ignored acknowledgment")
		}
		if serverErr := <-done; serverErr != nil {
			t.Fatal(serverErr)
		}
		listener.Close()
	}
}

func TestPublishQuotaInvalidAndMissingSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if publish(ctx, filepath.Join(t.TempDir(), "missing.sock"), testQuotaSnapshot()) == nil {
		t.Fatal("missing socket accepted")
	}
	if publish(ctx, "/does-not-exist", model.FilesystemQuotaSnapshot{}) == nil {
		t.Fatal("invalid trusted snapshot published")
	}
}

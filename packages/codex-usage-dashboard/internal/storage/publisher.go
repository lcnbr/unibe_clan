package storage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"

	"codex-usage-dashboard/internal/model"
)

const maxPayload = 256 << 10

var errPublish = errors.New("storage publish failed")

func publish(ctx context.Context, socketPath string, snapshot model.StorageSnapshot) error {
	return publishSnapshot(ctx, socketPath, snapshot)
}

func publishSnapshot(ctx context.Context, socketPath string, snapshot any) error {
	payload, err := json.Marshal(snapshot)
	if err != nil || len(payload)+1 > maxPayload {
		return errPublish
	}
	payload = append(payload, '\n')
	deadline := time.Now().Add(5 * time.Second)
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	publishCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(publishCtx, "unix", socketPath)
	if err != nil {
		return errPublish
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	for len(payload) > 0 {
		n, writeErr := conn.Write(payload)
		if writeErr != nil || n <= 0 {
			return errPublish
		}
		payload = payload[n:]
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok || unixConn.CloseWrite() != nil {
		return errPublish
	}
	reply, err := bufio.NewReader(io.LimitReader(conn, 4097)).ReadBytes('\n')
	if err != nil || len(reply) > 4096 {
		return errPublish
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if json.Unmarshal(reply, &result) != nil || !result.OK {
		return errPublish
	}
	return nil
}

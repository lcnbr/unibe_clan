//go:build linux

package cleanup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Client only dials administrator-created per-account sockets. User input
// cannot select a path, binary, flag, cache directory, or process to stop.
func Client(socketDirectory string) Runner {
	return func(ctx context.Context, user string) Result {
		if !usernamePattern.MatchString(user) {
			return Result{State: "failed"}
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(socketDirectory, user+".sock"))
		if err != nil {
			return Result{State: "failed"}
		}
		defer conn.Close()
		stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stopCancel()
		_ = conn.SetDeadline(time.Now().Add(94 * time.Second))
		if _, err = io.WriteString(conn, "{\"action\":\"uv-prune\"}\n"); err != nil {
			return Result{State: "failed"}
		}
		unix, ok := conn.(*net.UnixConn)
		if !ok || unix.CloseWrite() != nil {
			return Result{State: "failed"}
		}
		var result Result
		decoder := json.NewDecoder(io.LimitReader(conn, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&result) != nil {
			return Result{State: "failed"}
		}
		return result
	}
}

// ServeConnection handles systemd Accept=yes's accepted socket on stdin.
// SO_PEERCRED must be the dashboard service UID, not a user-selected identity.
func ServeConnection(ctx context.Context, socket *os.File, allowedUID uint32, username, uvBin string) error {
	if allowedUID == 0 || !usernamePattern.MatchString(username) || !filepath.IsAbs(uvBin) {
		return errors.New("invalid cleanup worker configuration")
	}
	conn, err := net.FileConn(socket)
	if err != nil {
		return errors.New("cleanup requires an accepted Unix socket")
	}
	defer conn.Close()
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("cleanup requires a Unix socket")
	}
	raw, err := unix.SyscallConn()
	if err != nil {
		return err
	}
	var cred *syscall.Ucred
	var credErr error
	if raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}) != nil || credErr != nil || cred == nil || cred.Uid != allowedUID {
		return errors.New("cleanup peer not authorized")
	}
	_ = conn.SetDeadline(time.Now().Add(94 * time.Second))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var request struct {
		Action string `json:"action"`
	}
	data, err := io.ReadAll(io.LimitReader(conn, 1025))
	if err != nil || len(data) > 1024 {
		return errors.New("invalid cleanup action")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.Action != "uv-prune" || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid cleanup action")
	}
	result := prune(ctx, username, uvBin)
	return json.NewEncoder(conn).Encode(result)
}

func prune(ctx context.Context, username, uvBin string) Result {
	cache, err := openCache(username, uint32(os.Getuid()))
	if errors.Is(err, os.ErrNotExist) {
		return Result{State: "no-cache"}
	}
	if err != nil {
		return Result{State: "failed"}
	}
	defer cache.Close()
	return pruneCache(ctx, cache, uvBin)
}

func pruneCache(ctx context.Context, cache *os.File, uvBin string) Result {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	// Pin the checked cache inode through a descriptor. A renamed cache or
	// symlink replacement cannot redirect this invocation into a project tree.
	cmd := exec.CommandContext(ctx, uvBin, "cache", "prune", "--cache-dir", "/proc/self/fd/3", "--no-config", "--offline", "--no-progress")
	cmd.ExtraFiles = []*os.File{cache}
	cmd.WaitDelay = time.Second
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/no-such-path", "HOME=/var/empty", "UV_LOCK_TIMEOUT=5", "UV_NO_PROGRESS=1", "UV_OFFLINE=1"}
	output := &limitedOutput{remaining: 16 << 10}
	cmd.Stdout = output
	cmd.Stderr = output
	if cmd.Run() == nil {
		return Result{State: "succeeded"}
	}
	if bytes.Contains(bytes.ToLower(output.Bytes()), []byte("lock")) && (bytes.Contains(bytes.ToLower(output.Bytes()), []byte("timed out")) || bytes.Contains(bytes.ToLower(output.Bytes()), []byte("timeout"))) {
		return Result{State: "busy"}
	}
	return Result{State: "failed"}
}

type limitedOutput struct {
	bytes.Buffer
	remaining int
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if b.remaining > 0 {
		keep := min(n, b.remaining)
		_, _ = b.Buffer.Write(p[:keep])
		b.remaining -= keep
	}
	return n, nil
}

func openCache(username string, uid uint32) (*os.File, error) {
	if uid == 0 || !usernamePattern.MatchString(username) {
		return nil, errors.New("cleanup must run as the target user")
	}
	fd, err := syscall.Open("/home", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for _, part := range []string{username, ".cache", "uv"} {
		next, openErr := syscall.Openat(fd, part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		_ = syscall.Close(fd)
		if openErr != nil {
			return nil, openErr
		}
		fd = next
		var stat syscall.Stat_t
		if syscall.Fstat(fd, &stat) != nil || stat.Uid != uid {
			_ = syscall.Close(fd)
			return nil, errors.New("cache must be owned by cleanup user")
		}
	}
	return os.NewFile(uintptr(fd), strings.Join([]string{"/home", username, ".cache", "uv"}, "/")), nil
}

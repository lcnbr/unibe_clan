//go:build linux

package storage

import (
	"runtime"
	"syscall"
	"unsafe"
)

// openat2 has syscall number 437 on the repository's x86_64/aarch64 Linux
// targets. No openat fallback is permitted: st_dev alone cannot distinguish a
// same-filesystem bind mount. Unsupported kernels/architectures fail closed.
const (
	openat2Syscall    = 437
	resolveNoXdev     = 0x01
	resolveNoSymlinks = 0x04
	resolveBeneath    = 0x08
)

type openHow struct{ flags, mode, resolve uint64 }

func openWithinMount(fd int, name string, flags int) (int, error) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return -1, syscall.ENOSYS
	}
	nameBytes, err := syscall.BytePtrFromString(name)
	if err != nil {
		return -1, err
	}
	how := openHow{flags: uint64(flags), resolve: resolveNoXdev | resolveNoSymlinks | resolveBeneath}
	result, _, errno := syscall.Syscall6(openat2Syscall, uintptr(fd), uintptr(unsafe.Pointer(nameBytes)), uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(result), nil
}

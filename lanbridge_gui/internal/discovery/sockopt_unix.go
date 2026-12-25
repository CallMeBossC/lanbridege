//go:build !windows

package discovery

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func setReuseSocketOptions(_, _ string, c syscall.RawConn) error {
	var sockErr error
	if err := c.Control(func(fd uintptr) {
		sockErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
		// Best-effort SO_REUSEPORT; ignore errors on kernels/platforms without support.
		_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
	}); err != nil {
		return err
	}
	return sockErr
}

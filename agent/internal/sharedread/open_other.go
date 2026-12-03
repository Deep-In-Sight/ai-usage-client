//go:build !windows

package sharedread

import (
	"os"
	"syscall"
)

// openFlags: read-only and non-blocking, so that opening a FIFO returns
// at once (Open then refuses it); reads of a regular file are not affected.
const openFlags = os.O_RDONLY | syscall.O_NONBLOCK

func open(path string) (*os.File, error) {
	traceOpen(path, openFlags&(os.O_WRONLY|os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_TRUNC) != 0)
	return os.OpenFile(path, openFlags, 0)
}

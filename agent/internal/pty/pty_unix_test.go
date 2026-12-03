//go:build linux || darwin

package pty

import (
	"testing"

	"golang.org/x/sys/unix"
)

// stubbornKills makes SIGKILL do nothing until the test ends, so that a
// process that ignores SIGTERM survives End; the test's end kills pids.
func stubbornKills(t *testing.T, pids []int) {
	old := killProc
	killProc = func(pid int, sig unix.Signal) error {
		if sig == unix.SIGKILL {
			return nil
		}
		return old(pid, sig)
	}
	t.Cleanup(func() {
		killProc = old
		for _, p := range pids {
			_ = unix.Kill(p, unix.SIGKILL)
		}
	})
}

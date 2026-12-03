package renew

import (
	"errors"
	"syscall"
)

// alive: the process exists (launchd reaps an orphan at once).
func alive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

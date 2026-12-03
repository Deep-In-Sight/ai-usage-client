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

// Once the program has been reaped its pid may belong to another process:
// End then takes neither that pid, its children nor its process group,
// only the program's session.
func TestReapedLeaderPidIsNotTheGroup(t *testing.T) {
	const leader = 4242
	old := listProcs
	listProcs = func() []proc {
		return []proc{
			{pid: leader, ppid: 1, sid: 9000},    // a stranger with the recycled pid
			{pid: 4300, ppid: leader, sid: 9000}, // the stranger's child
			{pid: 4400, ppid: 1, sid: leader},    // still in the program's session
		}
	}
	t.Cleanup(func() { listProcs = old })
	if got := members(leader, false, nil); len(got) != 1 || !got[4400] {
		t.Errorf("reaped leader: group %v, want only 4400", got)
	}
	if got := members(leader, true, nil); len(got) != 3 {
		t.Errorf("live leader: group %v, want 4242, 4300 and 4400", got)
	}
	oldKill := killProc
	var sent []int
	killProc = func(pid int, _ unix.Signal) error { sent = append(sent, pid); return nil }
	t.Cleanup(func() { killProc = oldKill })
	signalAll(leader, false, map[int]bool{4400: true}, unix.SIGTERM)
	if len(sent) != 1 || sent[0] != 4400 {
		t.Errorf("reaped leader: signals went to %v, want only 4400", sent)
	}
}

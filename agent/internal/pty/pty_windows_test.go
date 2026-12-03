package pty

import (
	"testing"

	"golang.org/x/sys/windows"
)

// processAlive: the process can be opened and has not ended.
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// groupGone fails the test if the session's job still had a process in it
// when End finished (End asks the job before it lets the job go).
func groupGone(t *testing.T, s Session, _ int) {
	t.Helper()
	if n := s.(*session).leftInJob; n != 0 {
		t.Errorf("the job still has %d process(es) after End", n)
	}
}

// stubbornKills makes terminating the job do nothing and closing the pseudo
// console hang until the test ends, so that the program survives End (the
// job's last handle, closed by End, still ends it).
func stubbornKills(t *testing.T, _ []int) {
	oldTerm, oldClose := terminateJob, closePseudoConsole
	release := make(chan struct{})
	terminateJob = func(windows.Handle, uint32) error { return nil }
	closePseudoConsole = func(pc windows.Handle) {
		<-release
		oldClose(pc)
	}
	t.Cleanup(func() {
		close(release)
		terminateJob, closePseudoConsole = oldTerm, oldClose
	})
}

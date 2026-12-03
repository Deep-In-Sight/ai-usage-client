package pty

import (
	"testing"
	"time"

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

// A Write that blocks (the program reads no input) must not hold End up.
func TestEndIsNotHeldByAStuckWrite(t *testing.T) {
	s, sc := startFake(t, "-mode", "norenew")
	sc.waitFor(t, ">")
	ws := s.(*session)
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 0); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(r) // nobody reads it: a big write blocks
	windows.CloseHandle(ws.in)
	ws.in = w
	wrote := make(chan error, 1)
	go func() {
		_, err := s.Write(make([]byte, 4<<20))
		wrote <- err
	}()
	time.Sleep(300 * time.Millisecond)
	ended := make(chan error, 1)
	began := time.Now()
	go func() { ended <- s.End(time.Second) }()
	select {
	case <-ended:
		if d := time.Since(began); d > 2500*time.Millisecond {
			t.Errorf("End took %v behind a stuck Write", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("End is held by a stuck Write")
	}
	select {
	case err := <-wrote:
		t.Logf("the stuck Write returned: %v", err)
	case <-time.After(2 * time.Second):
		t.Log("the stuck Write has not returned (its handle is closed once it does)")
	}
}

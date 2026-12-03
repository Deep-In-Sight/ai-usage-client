//go:build linux || darwin

package pty

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type session struct {
	master *os.File
	cmd    *exec.Cmd
	exited chan struct{}

	endMu  sync.Mutex
	ended  bool
	endErr error
}

func start(c Cmd) (Session, error) {
	master, tty, err := openPTY(c.Cols, c.Rows)
	if err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{
		Path:   c.Path,
		Args:   append([]string{c.Path}, c.Args...),
		Env:    c.Env,
		Dir:    c.Dir,
		Stdin:  tty,
		Stdout: tty,
		Stderr: tty,
		// A new session whose controlling terminal is the new one (Ctty is
		// the child's descriptor 0, the terminal): everything the program
		// starts stays in that session unless it leaves it.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0},
	}
	err = cmd.Start()
	tty.Close() // the child has its own; the terminal ends when the last holder closes it
	if err != nil {
		master.Close()
		return nil, err
	}
	s := &session{master: master, cmd: cmd, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(s.exited)
	}()
	return s, nil
}

func (s *session) Read(b []byte) (int, error) {
	n, err := s.master.Read(b)
	if err != nil && (errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed)) {
		// EIO: the terminal's other side is closed (every process left it).
		err = io.EOF
	}
	return n, err
}

func (s *session) Write(b []byte) (int, error) { return s.master.Write(b) }

func (s *session) Exited() <-chan struct{} { return s.exited }

func (s *session) End(grace time.Duration) error {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	if s.ended {
		return s.endErr
	}
	s.ended = true
	leader := s.cmd.Process.Pid

	group := members(leader, s.unreaped(), nil)
	signalAll(leader, s.unreaped(), group, unix.SIGTERM)
	waitGone(group, grace)
	group = members(leader, s.unreaped(), group) // and whatever started meanwhile
	signalAll(leader, s.unreaped(), group, unix.SIGKILL)
	deadline := time.Now().Add(AfterKill)
	reaped := true
	select {
	case <-s.exited:
	case <-time.After(time.Until(deadline)):
		reaped = false
	}
	left := waitGone(group, time.Until(deadline))
	s.master.Close()
	var errs []error
	if len(left) > 0 {
		errs = append(errs, fmt.Errorf("pty: processes %v still running after End", left))
	}
	if !reaped {
		errs = append(errs, fmt.Errorf("pty: process %d not reaped after End", leader))
	}
	s.endErr = errors.Join(errs...)
	return s.endErr
}

// unreaped says whether the program has not been reaped yet, so that its
// pid (and process group id) is still its own and not possibly another
// process's.
func (s *session) unreaped() bool {
	select {
	case <-s.exited:
		return false
	default:
		return true
	}
}

// proc is one process as the system lists it.
type proc struct {
	pid, ppid, sid int
	zombie         bool
}

// members are the live processes of the program's group: every process in
// its session, every descendant of the program (only while leaderOurs: the
// program is not yet reaped) or of an earlier member (a process that left
// the session), and the earlier members still alive.
func members(leader int, leaderOurs bool, earlier map[int]bool) map[int]bool {
	ps := listProcs()
	out := map[int]bool{}
	children := map[int][]int{}
	live := map[int]bool{}
	for _, p := range ps {
		if p.zombie {
			continue
		}
		live[p.pid] = true
		children[p.ppid] = append(children[p.ppid], p.pid)
		if p.sid == leader || (leaderOurs && p.pid == leader) {
			out[p.pid] = true
		}
	}
	var queue []int
	if leaderOurs {
		queue = append(queue, leader)
	}
	for pid := range earlier {
		if live[pid] {
			out[pid] = true
			queue = append(queue, pid)
		}
	}
	for pid := range out {
		queue = append(queue, pid)
	}
	seen := map[int]bool{}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		for _, c := range children[pid] {
			out[c] = true
			queue = append(queue, c)
		}
	}
	return out
}

// listProcs lists every process (a variable so that tests can give a
// made-up list).
var listProcs = listProcsSys

// killProc sends a signal (a variable so that tests can make a process
// survive SIGKILL).
var killProc = unix.Kill

func signalAll(leader int, leaderOurs bool, group map[int]bool, sig unix.Signal) {
	if leaderOurs {
		_ = killProc(-leader, sig) // the program's process group
	}
	for pid := range group {
		if pid > 1 {
			_ = killProc(pid, sig)
		}
	}
}

// waitGone waits up to d until none of group is a live process, and
// returns those still alive.
func waitGone(group map[int]bool, d time.Duration) []int {
	end := time.Now().Add(d)
	for {
		live := map[int]bool{}
		for _, p := range listProcs() {
			if !p.zombie {
				live[p.pid] = true
			}
		}
		var left []int
		for pid := range group {
			if live[pid] {
				left = append(left, pid)
			}
		}
		if len(left) == 0 || time.Now().After(end) {
			sort.Ints(left)
			return left
		}
		time.Sleep(20 * time.Millisecond)
	}
}

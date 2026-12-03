// Package pty starts a program in a pseudo-terminal of its own, so that
// a vendor CLI that only works on a terminal (Claude Code) can be run
// without one: Linux and macOS through /dev/ptmx, Windows through a
// pseudo console (ConPTY, Windows 10 1809 or later). No cgo on any system;
// only golang.org/x/sys.
//
// The program runs in a group of its own (Unix: a new session with the
// terminal as its controlling terminal; Windows: a job object and no
// console window), and Session.End ends that whole group.
//
// The package keeps nothing of what the program shows: the terminal's
// output goes to the caller's Read and nowhere else. It never logs it.
package pty

import (
	"errors"
	"io"
	"time"
)

// Cmd says what to start.
type Cmd struct {
	// Path is the program to run, an absolute path (no PATH lookup).
	Path string
	// Args are the program's arguments, without the program's name.
	Args []string
	// Env is the program's whole environment ("NAME=value"); nil means the
	// environment of this process.
	Env []string
	// Dir is the working folder; "" means this process's.
	Dir string
	// Cols and Rows are the terminal's size; 0 means DefaultCols or
	// DefaultRows.
	Cols, Rows uint16
}

// The terminal size used when Cmd leaves it 0 (design D2: 120 × 40).
const (
	DefaultCols = 120
	DefaultRows = 40
)

// Session is a program running in its own pseudo-terminal.
type Session interface {
	// Read reads what the program shows (with its terminal's control
	// sequences). It returns io.EOF once the terminal is gone.
	io.Reader
	// Write sends keys to the program ("\r" is Enter).
	io.Writer
	// Exited is closed when the program itself has ended (what it started
	// may still run; End ends that too).
	Exited() <-chan struct{}
	// End ends the program and everything it started, and frees the
	// terminal. Unix: SIGTERM to every process of the group, up to grace
	// for them to end, then SIGKILL, and the program is reaped. Windows:
	// the pseudo console is closed (the program is told its console
	// closed), up to grace for it to end, then the job is terminated.
	// End takes at most grace plus AfterKill (design D2: 1 s + 1 s = 2 s
	// ending budget): if a process of the group, the reaping or the pseudo
	// console is not done by then, End stops waiting and its error says
	// what is left. Calling it again returns the same error.
	End(grace time.Duration) error
}

// ErrUnsupported is returned by Start on a system without a pseudo-terminal
// this package knows.
var ErrUnsupported = errors.New("pty: not supported on this system")

// Start starts c in a new pseudo-terminal.
func Start(c Cmd) (Session, error) {
	if c.Path == "" {
		return nil, errors.New("pty: no program")
	}
	if c.Cols == 0 {
		c.Cols = DefaultCols
	}
	if c.Rows == 0 {
		c.Rows = DefaultRows
	}
	return start(c)
}

// AfterKill is the most End waits after its kill (SIGKILL; terminating
// the job) for the group to be gone and the terminal to be freed, before
// it gives up and reports what is left.
const AfterKill = time.Second

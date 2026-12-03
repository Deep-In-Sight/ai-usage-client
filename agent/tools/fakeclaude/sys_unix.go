//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	return err == nil
}

func ttys() (in, out bool) { return isTerminal(0), isTerminal(1) }

func consoleWindow() string { return "none" }

// rawInput turns off the terminal's line editing and echo (fakeclaude
// echoes itself, like a full-screen program), keeping output processing.
func rawInput() (restore func()) {
	old, err := unix.IoctlGetTermios(0, ioctlGetTermios)
	if err != nil {
		return func() {}
	}
	t := *old
	t.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Iflag &^= unix.ICRNL | unix.IXON
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	if unix.IoctlSetTermios(0, ioctlSetTermios, &t) != nil {
		return func() {}
	}
	return func() { _ = unix.IoctlSetTermios(0, ioctlSetTermios, old) }
}

// startChild starts `<self> -sleep` in a process group of its own.
func startChild() (int, error) {
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	c := exec.Command(self, "-sleep")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return 0, err
	}
	return c.Process.Pid, nil
}

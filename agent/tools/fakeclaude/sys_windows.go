package main

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

var getConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")

func isConsole(h windows.Handle) bool {
	var mode uint32
	return windows.GetConsoleMode(h, &mode) == nil
}

func ttys() (in, out bool) {
	return isConsole(windows.Handle(os.Stdin.Fd())), isConsole(windows.Handle(os.Stdout.Fd()))
}

// consoleWindow says whether this process's console has a window and
// whether it is visible (a pseudo console's window never is).
func consoleWindow() string {
	if getConsoleWindow.Find() != nil {
		return "none"
	}
	w, _, _ := getConsoleWindow.Call()
	switch {
	case w == 0:
		return "none"
	case windows.IsWindowVisible(windows.HWND(w)):
		return "visible"
	}
	return "hidden"
}

// rawInput turns off the console's line editing and echo and asks for
// keys as terminal sequences (fakeclaude echoes itself).
func rawInput() (restore func()) {
	h := windows.Handle(os.Stdin.Fd())
	var old uint32
	if windows.GetConsoleMode(h, &old) != nil {
		return func() {}
	}
	mode := old&^(windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT|windows.ENABLE_PROCESSED_INPUT) | windows.ENABLE_VIRTUAL_TERMINAL_INPUT
	if windows.SetConsoleMode(h, mode) != nil {
		return func() {}
	}
	return func() { _ = windows.SetConsoleMode(h, old) }
}

// startChild starts `<self> -sleep` in a process group of its own.
func startChild() (int, error) {
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	c := exec.Command(self, "-sleep")
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := c.Start(); err != nil {
		return 0, err
	}
	return c.Process.Pid, nil
}

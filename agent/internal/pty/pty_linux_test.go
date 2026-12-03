package pty

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// procStat is a process's state and session from /proc (ok false: gone).
func procStat(pid int) (state byte, session int, ok bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, 0, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(s[i+1:]) // state ppid pgrp session ...
	if len(f) < 4 {
		return 0, 0, false
	}
	sid, _ := strconv.Atoi(f[3])
	return f[0][0], sid, true
}

// processAlive: the process exists and is not a zombie.
func processAlive(pid int) bool {
	st, _, ok := procStat(pid)
	return ok && st != 'Z' && st != 'X'
}

// groupGone fails the test if a live process is still in the leader's
// session (which every process the program started shares).
func groupGone(t *testing.T, _ Session, leader int) {
	t.Helper()
	ents, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if st, sid, ok := procStat(pid); ok && sid == leader && st != 'Z' && st != 'X' {
			t.Errorf("process %d of the session %d is still running", pid, leader)
		}
	}
}

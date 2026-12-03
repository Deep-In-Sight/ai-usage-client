package pty

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// processAlive: ps knows the process and it is not a zombie.
func processAlive(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	st := strings.TrimSpace(string(out))
	return err == nil && st != "" && !strings.HasPrefix(st, "Z")
}

// groupGone fails the test if ps still lists a live process of the
// leader's process group.
func groupGone(t *testing.T, _ Session, leader int) {
	t.Helper()
	out, err := exec.Command("ps", "-A", "-o", "pid=,pgid=,stat=").Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && f[1] == strconv.Itoa(leader) && !strings.HasPrefix(f[2], "Z") {
			t.Errorf("process %s of the group %d is still running", f[0], leader)
		}
	}
}

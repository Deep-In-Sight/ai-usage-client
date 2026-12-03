package pty

import (
	"bytes"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openPTY opens a new terminal pair through /dev/ptmx (grant, unlock, ask
// the name). The controlling side stays in blocking mode on macOS: a Read
// ends when the last process holding the program's side has ended, which
// End makes sure of.
func openPTY(cols, rows uint16) (master, tty *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	fail := func(e error) (*os.File, *os.File, error) {
		unix.Close(fd)
		return nil, nil, e
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		return fail(err)
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		return fail(err)
	}
	var buf [128]byte // TIOCPTYGNAME writes a NUL-terminated name of up to 128 bytes
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&buf[0]))); e != 0 {
		return fail(e)
	}
	name := string(buf[:bytes.IndexByte(buf[:], 0)])
	tfd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	if err := unix.IoctlSetWinsize(tfd, unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols}); err != nil {
		unix.Close(tfd)
		return fail(err)
	}
	return os.NewFile(uintptr(fd), "/dev/ptmx"), os.NewFile(uintptr(tfd), name), nil
}

// sZomb is a zombie's p_stat (<sys/proc.h>).
const sZomb = 5

// listProcsSys lists every process through sysctl kern.proc.all; the session
// comes from getsid.
func listProcsSys() []proc {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	out := make([]proc, 0, len(kps))
	for i := range kps {
		pid := int(kps[i].Proc.P_pid)
		sid, err := unix.Getsid(pid)
		if err != nil {
			sid = -1
		}
		out = append(out, proc{pid: pid, ppid: int(kps[i].Eproc.Ppid), sid: sid, zombie: kps[i].Proc.P_stat == sZomb})
	}
	return out
}

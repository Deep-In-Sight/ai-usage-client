package pty

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/procs"
	"golang.org/x/sys/windows"
)

// terminateJob and closePseudoConsole are variables so that tests can
// make a process survive or the pseudo console hang.
var (
	terminateJob       = windows.TerminateJobObject
	closePseudoConsole = windows.ClosePseudoConsole
)

// stillActive is GetExitCodeProcess's code for a running process.
const stillActive = 259

type session struct {
	pc   windows.Handle // the pseudo console
	out  windows.Handle // our end of its output
	proc windows.Handle
	job  windows.Handle

	inMu      sync.Mutex     // held while a Write uses in
	in        windows.Handle // our end of its input, closed once by End
	inClosing atomic.Bool    // set by End: Write refuses

	exited   chan struct{}
	chunks   chan []byte   // output read by the pump
	stop     chan struct{} // closed by End: the pump drops output
	pumpDone chan struct{}
	readMu   sync.Mutex
	pending  []byte

	endMu     sync.Mutex
	ended     bool
	endErr    error
	leftInJob int // processes in the job when End finished (for tests)
}

// jobAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION.
type jobAccounting struct {
	TotalUserTime, TotalKernelTime                       int64
	ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime   int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses uint32
	TotalTerminatedProcesses                             uint32
}

func start(c Cmd) (Session, error) {
	// The pseudo console needs Windows 10 1809 or later.
	if err := windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole").Find(); err != nil {
		return nil, ErrUnsupported
	}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, fmt.Errorf("pty: pipe: %w", err)
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		closeAll(inR, inW)
		return nil, fmt.Errorf("pty: pipe: %w", err)
	}
	var pc windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: int16(c.Cols), Y: int16(c.Rows)}, inR, outW, 0, &pc); err != nil {
		closeAll(inR, inW, outR, outW)
		return nil, fmt.Errorf("pty: pseudo console: %w", err)
	}
	// The pseudo console holds its own copies of its ends.
	closeAll(inR, outW)
	fail := func(err error) (Session, error) {
		windows.ClosePseudoConsole(pc)
		closeAll(inW, outR)
		return nil, err
	}

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(fmt.Errorf("pty: attributes: %w", err))
	}
	defer attrs.Delete()
	// The attribute's value is the pseudo console handle itself.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&pc)), unsafe.Sizeof(pc)); err != nil {
		return fail(fmt.Errorf("pty: attributes: %w", err))
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Standard handles explicitly invalid, so that the program uses the
	// pseudo console and never this process's (possibly redirected) ones.
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = windows.InvalidHandle, windows.InvalidHandle, windows.InvalidHandle

	app, err := windows.UTF16PtrFromString(c.Path)
	if err != nil {
		return fail(err)
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{c.Path}, c.Args...)))
	if err != nil {
		return fail(err)
	}
	var dir *uint16
	if c.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(c.Dir); err != nil {
			return fail(err)
		}
	}
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	block, err := envBlock(env)
	if err != nil {
		return fail(err)
	}
	// Suspended until it is in the job, so that nothing it starts is ever
	// outside the job. No CREATE_NO_WINDOW: with it the program gets no
	// console at all, not the pseudo console (CI, windows-2025: nothing
	// reached the terminal); a pseudo console has no visible window anyway
	// (TestNoConsoleWindow).
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT |
		windows.CREATE_SUSPENDED)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(app, line, nil, nil, false, flags, &block[0], dir, &si.StartupInfo, &pi); err != nil {
		return fail(&os.PathError{Op: "start", Path: c.Path, Err: err})
	}
	job, err := procs.NewJob()
	if err == nil {
		err = windows.AssignProcessToJobObject(job, pi.Process)
		if err != nil {
			windows.CloseHandle(job)
		}
	}
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		closeAll(pi.Thread, pi.Process)
		return fail(fmt.Errorf("pty: job: %w", err))
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		closeAll(pi.Thread, pi.Process, job)
		return fail(fmt.Errorf("pty: resume: %w", err))
	}
	windows.CloseHandle(pi.Thread)

	s := &session{pc: pc, in: inW, out: outR, proc: pi.Process, job: job,
		exited: make(chan struct{}), chunks: make(chan []byte, 16), stop: make(chan struct{}), pumpDone: make(chan struct{})}
	go func() {
		_, _ = windows.WaitForSingleObject(s.proc, windows.INFINITE)
		close(s.exited)
	}()
	go s.pump()
	return s, nil
}

// pump reads the pseudo console's output all the time (closing a pseudo
// console waits until its output is read); after End it drops it.
func (s *session) pump() {
	defer close(s.pumpDone)
	defer close(s.chunks)
	buf := make([]byte, 8192)
	for {
		var n uint32
		err := windows.ReadFile(s.out, buf, &n, nil)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			select {
			case s.chunks <- chunk:
			case <-s.stop:
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *session) Read(b []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if len(s.pending) == 0 {
		select {
		case c, ok := <-s.chunks:
			if !ok {
				return 0, io.EOF
			}
			s.pending = c
		case <-s.stop:
			return 0, io.EOF
		}
	}
	n := copy(b, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *session) Write(b []byte) (int, error) {
	if s.inClosing.Load() {
		return 0, os.ErrClosed
	}
	s.inMu.Lock()
	defer s.inMu.Unlock()
	if s.inClosing.Load() {
		return 0, os.ErrClosed
	}
	var n uint32
	err := windows.WriteFile(s.in, b, &n, nil)
	return int(n), err
}

func (s *session) Exited() <-chan struct{} { return s.exited }

func (s *session) End(grace time.Duration) error {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	if s.ended {
		return s.endErr
	}
	s.ended = true
	close(s.stop)

	// Closing the pseudo console tells the program its console closed.
	closed := make(chan struct{})
	go func() {
		closePseudoConsole(s.pc)
		close(closed)
	}()
	select {
	case <-s.exited:
	case <-time.After(grace):
	}
	_ = terminateJob(s.job, 1)
	deadline := time.Now().Add(AfterKill)
	left := s.activeInJob()
	for left != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		left = s.activeInJob()
	}
	s.leftInJob = left
	var errs []error
	if left != 0 {
		errs = append(errs, fmt.Errorf("pty: %d process(es) still in the job after End", left))
	}
	select {
	case <-s.exited:
	case <-time.After(time.Until(deadline)):
		errs = append(errs, errors.New("pty: the program has not ended after End"))
	}
	select {
	case <-closed:
	case <-time.After(time.Until(deadline)):
		errs = append(errs, errors.New("pty: the pseudo console did not close"))
	}
	s.closeInput()
	select {
	case <-s.pumpDone:
		closeAll(s.out)
	case <-time.After(time.Until(deadline)):
		// a read still waits on it; closing the handle under it is unsafe
	}
	closeAll(s.job)
	select {
	case <-s.exited:
		closeAll(s.proc)
	default:
	}
	s.endErr = errors.Join(errs...)
	return s.endErr
}

// closeInput closes our end of the input without waiting behind a Write
// that blocks (a program that reads no input): it cancels that write and,
// if the write still holds the handle, closes it once the write returns.
func (s *session) closeInput() {
	s.inClosing.Store(true)
	_ = windows.CancelIoEx(s.in, nil)
	if s.inMu.TryLock() {
		closeAll(s.in)
		s.inMu.Unlock()
		return
	}
	go func() {
		s.inMu.Lock()
		closeAll(s.in)
		s.inMu.Unlock()
	}()
}

// activeInJob is the number of processes in the job (-1 if unknown).
func (s *session) activeInJob() int {
	var info jobAccounting
	if err := windows.QueryInformationJobObject(s.job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return -1
	}
	return int(info.ActiveProcesses)
}

func closeAll(hs ...windows.Handle) {
	for _, h := range hs {
		if h != 0 && h != windows.InvalidHandle {
			windows.CloseHandle(h)
		}
	}
}

// envBlock is env as CreateProcess's Unicode environment block.
func envBlock(env []string) ([]uint16, error) {
	var b []uint16
	for _, kv := range env {
		for _, r := range kv {
			if r == 0 {
				return nil, errors.New("pty: environment holds a NUL")
			}
		}
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	return append(b, 0), nil
}

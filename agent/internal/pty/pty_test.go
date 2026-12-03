package pty

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClaudeBin is tools/fakeclaude built once for the package's tests.
var fakeClaudeBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakeclaude")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fakeClaudeBin = filepath.Join(dir, "claude")
	if runtime.GOOS == "windows" {
		fakeClaudeBin += ".exe"
	}
	cmd := exec.Command(goBin(), "build", "-o", fakeClaudeBin, "../../tools/fakeclaude")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building fakeclaude: %v: %s\n", err, b)
		os.RemoveAll(dir)
		os.Exit(2)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func goBin() string {
	p := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return "go"
}

// screen collects a session's output (in memory, for the test only).
type screen struct {
	// diag says, when a wait fails, what fakeclaude found (its record's
	// TTY line) and whether it has ended.
	diag func() string
	mu   sync.Mutex
	buf  bytes.Buffer
	done chan struct{}
}

func watch(s Session) *screen {
	sc := &screen{done: make(chan struct{})}
	go func() {
		defer close(sc.done)
		b := make([]byte, 4096)
		for {
			n, err := s.Read(b)
			sc.mu.Lock()
			sc.buf.Write(b[:n])
			sc.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return sc
}

// ansi matches terminal control sequences (CSI, OSC, and two-byte escapes).
var ansi = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[@-Z\\-_]`)

func (sc *screen) text() string {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return ansi.ReplaceAllString(sc.buf.String(), "")
}

// waitFor waits up to 15 s until the screen (control sequences removed)
// contains want.
func (sc *screen) waitFor(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); ; {
		if strings.Contains(sc.text(), want) {
			return
		}
		if time.Now().After(end) {
			d := ""
			if sc.diag != nil {
				d = sc.diag()
			}
			t.Fatalf("no %q on the terminal; it shows %q%s", want, sc.text(), d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startFake(t *testing.T, args ...string) (Session, *screen) {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "record")
	args = append([]string{"-record", rec}, args...)
	s, err := Start(Cmd{Path: fakeClaudeBin, Args: args, Dir: t.TempDir(), Env: testEnv(t)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = s.End(time.Second) })
	sc := watch(s)
	sc.diag = func() string {
		ended := "running"
		select {
		case <-s.Exited():
			ended = "ended"
		default:
		}
		b, _ := os.ReadFile(rec)
		var tty []string
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "TTY ") || strings.HasPrefix(l, "LINE ") {
				tty = append(tty, l)
			}
		}
		return fmt.Sprintf(" (fakeclaude %s; record %d bytes: %q)", ended, len(b), tty)
	}
	return s, sc
}

// testEnv is this process's environment with HOME (and USERPROFILE) in a
// temporary folder, so that fakeclaude never sees a real sign-in.
func testEnv(t *testing.T) []string {
	home := t.TempDir()
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR", "FAKECLAUDE_MODE":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+home, "USERPROFILE="+home)
}

func TestStartEchoesThroughTerminal(t *testing.T) {
	s, sc := startFake(t, "-mode", "norenew")
	sc.waitFor(t, ">")
	if _, err := s.Write([]byte("/usage\r")); err != nil {
		t.Fatal(err)
	}
	sc.waitFor(t, "/usage")
	sc.waitFor(t, "FAKE-USAGE-ANSWER")
}

func TestIsATerminal(t *testing.T) {
	_, sc := startFake(t, "-check-tty")
	sc.waitFor(t, "tty:stdin=yes,stdout=yes")
}

func TestNoConsoleWindow(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("console windows exist only on Windows")
	}
	_, sc := startFake(t, "-check-window")
	sc.waitFor(t, ":end")
	if !strings.Contains(sc.text(), "window:none:end") && !strings.Contains(sc.text(), "window:hidden:end") {
		t.Fatalf("the program's console window is not invisible: %q", sc.text())
	}
}

func TestEndKillsTheGroup(t *testing.T) {
	for _, mode := range []string{"child", "hang"} {
		t.Run(mode, func(t *testing.T) {
			pidfile := filepath.Join(t.TempDir(), "pids")
			s, sc := startFake(t, "-mode", mode, "-pidfile", pidfile)
			sc.waitFor(t, ">")
			pids := pidsIn(t, pidfile)
			if mode == "child" && len(pids) != 2 {
				t.Fatalf("pid file has %v, want the program and its child", pids)
			}
			began := time.Now()
			if err := s.End(time.Second); err != nil {
				t.Fatalf("End: %v", err)
			}
			if d := time.Since(began); d > 4*time.Second {
				t.Errorf("End took %v", d)
			}
			select {
			case <-s.Exited():
			default:
				t.Error("Exited is not closed after End")
			}
			for _, p := range pids {
				if processAlive(p) {
					t.Errorf("process %d is still running after End", p)
				}
			}
			groupGone(t, s, pids[0])
			select {
			case <-sc.done:
			case <-time.After(5 * time.Second):
				t.Error("Read does not end after End")
			}
			if err := s.End(time.Second); err != nil {
				t.Errorf("second End: %v", err)
			}
		})
	}
}

// End keeps design D2's ending budget (grace + at most 1 s) even when a
// process of the group will not end: it reports what is left instead of
// waiting longer.
func TestEndKeepsItsBudgetWhenAProcessSurvives(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pids")
	s, sc := startFake(t, "-mode", "hang", "-pidfile", pidfile)
	sc.waitFor(t, ">")
	stubbornKills(t, pidsIn(t, pidfile))
	began := time.Now()
	err := s.End(time.Second)
	if d := time.Since(began); d > 2500*time.Millisecond {
		t.Errorf("End(1s) took %v, want at most 2.5 s", d)
	}
	if err == nil {
		t.Error("End reported nothing left although the program survived")
	}
}

func TestExitedWhenTheProgramEnds(t *testing.T) {
	s, sc := startFake(t, "-mode", "norenew")
	sc.waitFor(t, ">")
	if _, err := s.Write([]byte("/exit\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("Exited not closed after the program ended")
	}
}

func TestStartFailsForAMissingProgram(t *testing.T) {
	_, err := Start(Cmd{Path: filepath.Join(t.TempDir(), "no-such-program")})
	if err == nil {
		t.Fatal("Start of a missing program succeeded")
	}
}

func TestNoNetHTTPImport(t *testing.T) {
	out, err := exec.Command(goBin(), "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == "net/http" || strings.HasPrefix(p, "net/http/") {
			t.Fatalf("internal/pty depends on %s", p)
		}
	}
}

// pidsIn reads the process ids fakeclaude wrote, waiting up to 10 s.
func pidsIn(t *testing.T, path string) []int {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; {
		b, err := os.ReadFile(path)
		if err == nil && strings.HasSuffix(string(b), "\n") {
			var out []int
			for _, f := range strings.Fields(string(b)) {
				n, err := strconv.Atoi(f)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, n)
			}
			return out
		}
		if time.Now().After(end) {
			t.Fatalf("no pid file %s", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

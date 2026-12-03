package renew

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/creds"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/sharedread"
)

// wantArgs are Claude Code's arguments, exactly (design D2).
var wantArgs = `ARGS "--allowed-tools" "" "--strict-mcp-config" "--settings" ` +
	strconv.Quote(`{"remoteControlAtStartup":false,"disableAllHooks":true}`)

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ra, rb)
	}
	return ra == rb
}

func TestUsageRenewsTheSignIn(t *testing.T) {
	t.Parallel()
	r := newRig(t, "renew")
	o, took := r.renew(t)
	if !o.OK || o.Problem != "" {
		t.Fatalf("outcome %+v; record %q", o, r.lines(t))
	}
	if d := time.Until(o.NewExpiry) - 8*time.Hour; d < -2*time.Minute || d > time.Minute {
		t.Fatalf("new expiry %v, want 8 h ahead", o.NewExpiry)
	}
	if o.Took >= SeeChange || took >= SeeChange {
		t.Fatalf("took %v (measured %v), want under %v", o.Took, took, SeeChange)
	}
	lines := r.lines(t)
	if !has(lines, wantArgs) {
		t.Fatalf("arguments: %q, want %q", lines[0], wantArgs)
	}
	if !has(lines, "LINE /usage") || !has(lines, "RENEWED") || hasPrefix(lines, "LINE /status") {
		t.Fatalf("record %q", lines)
	}
	var dir string
	for _, l := range lines {
		if d, ok := strings.CutPrefix(l, "DIR "); ok {
			dir = d
		}
	}
	if !sameDir(t, dir, r.c.Dir) {
		t.Fatalf("working folder %q, want %q", dir, r.c.Dir)
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR"} {
		if has(lines, "ENV "+name) || hasPrefix(lines, "ENV "+name+"=") {
			t.Fatalf("%s reached Claude Code", name)
		}
	}
	for _, want := range []string{"ENV DISABLE_AUTOUPDATER=1", "ENV TERM=xterm-256color"} {
		if !has(lines, want) {
			t.Fatalf("no %s in %q", want, lines)
		}
	}
	if st := r.reader.Current(context.Background()).State(time.Now()); st != "ok" {
		t.Fatalf("sign-in %s after the renewal", st)
	}
}

// With claude_config_dir, Claude Code gets the same folder the agent reads.
func TestUsageRenewsInTheConfigDir(t *testing.T) {
	t.Parallel()
	r := newRig(t, "renew")
	cfg := filepath.Join(filepath.Dir(r.home), "claude-config")
	must(t, os.MkdirAll(cfg, 0o700))
	must(t, os.Rename(r.cred, filepath.Join(cfg, ".credentials.json")))
	r.reader = creds.NewReader(creds.Options{Home: r.home, ClaudeConfigDir: cfg})
	r.c.Stamp, r.c.Reload, r.c.ConfigDir = r.reader.Stamp, r.reader.Reload, cfg
	o, _ := r.renew(t)
	if !o.OK {
		t.Fatalf("outcome %+v; record %q", o, r.lines(t))
	}
	if !has(r.lines(t), "ENV CLAUDE_CONFIG_DIR="+cfg) {
		t.Fatalf("CLAUDE_CONFIG_DIR not given: %q", r.lines(t))
	}
}

func TestSuccessOnlyWhenCredentialChanged(t *testing.T) {
	t.Parallel()
	t.Run("unchanged", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, "norenew")
		o, took := r.renew(t)
		if o.OK || o.Problem != NoChange {
			t.Fatalf("outcome %+v", o)
		}
		if took < SeeChange || o.Took > Budget {
			t.Fatalf("took %v (outcome %v), want %v to %v", took, o.Took, SeeChange, Budget)
		}
		if !has(r.lines(t), "LINE /usage") {
			t.Fatalf("/usage not sent: %q", r.lines(t))
		}
	})
	t.Run("changed, but the new expiry has passed", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, "renew")
		r.c.Reload = func(ctx context.Context) creds.Login {
			l := r.reader.Reload(ctx)
			l.ExpiresAt = time.Now().Add(-time.Minute)
			return l
		}
		o, took := r.renew(t)
		if o.OK || o.Problem != NoChange {
			t.Fatalf("outcome %+v", o)
		}
		if !has(r.lines(t), "RENEWED") || took < SeeChange {
			t.Fatalf("took %v; record %q", took, r.lines(t))
		}
	})
	t.Run("expiry less than a minute ahead", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, "renew")
		r.c.Reload = func(ctx context.Context) creds.Login {
			l := r.reader.Reload(ctx)
			l.ExpiresAt = time.Now().Add(30 * time.Second)
			return l
		}
		if o, _ := r.renew(t); o.OK || o.Problem != NoChange {
			t.Fatalf("outcome %+v", o)
		}
	})
}

func TestLoginScreenHoldsUntilCredentialChanges(t *testing.T) {
	t.Parallel()
	r := newRig(t, "login")
	o, _ := r.renew(t)
	if o.OK || o.Problem != SignInNeeded {
		t.Fatalf("outcome %+v", o)
	}
	if hasPrefix(r.lines(t), "LINE") {
		t.Fatalf("keys were sent to the login screen: %q", r.lines(t))
	}
	st, err := r.reader.Stamp(context.Background())
	must(t, err)
	now := time.Now()
	var s Schedule
	s.Record(o, now, st.Key())
	for _, later := range []time.Duration{time.Minute, 2 * time.Hour, 48 * time.Hour} {
		if due, why := s.Due(now.Add(later), st.Key()); due || why != SignInNeeded {
			t.Fatalf("after %v: due %v (%s), want held", later, due, why)
		}
	}
	// someone signs in: the file changes
	must(t, os.WriteFile(r.cred, []byte(fakeCreds()+" "), 0o600))
	st2, _ := r.reader.Stamp(context.Background())
	if due, why := s.Due(now.Add(MinGap), st2.Key()); !due {
		t.Fatalf("after a new sign-in: not due (%s)", why)
	}
}

func TestTrustOnlyInOwnFolder(t *testing.T) {
	t.Parallel()
	t.Run("own folder", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, "trust")
		o, _ := r.renew(t)
		if !o.OK || !has(r.lines(t), "TRUST yes") {
			t.Fatalf("outcome %+v; record %q", o, r.lines(t))
		}
	})
	t.Run("another folder", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, "trust")
		r.c.Dir = filepath.Join(filepath.Dir(r.c.Dir), "projects")
		o, _ := r.renew(t)
		if o.OK || o.Problem != NoChange || !has(r.lines(t), "TRUST esc") || has(r.lines(t), "RENEWED") {
			t.Fatalf("outcome %+v; record %q", o, r.lines(t))
		}
	})
}

func TestEndsInsideBudget(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"hang", "child"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, mode)
			o, took := r.renew(t)
			if o.OK || o.Problem != NoChange {
				t.Fatalf("outcome %+v", o)
			}
			if took > Budget || o.Took > Budget {
				t.Fatalf("took %v (outcome %v), want at most %v", took, o.Took, Budget)
			}
			b, err := os.ReadFile(r.pidfile)
			must(t, err)
			for _, f := range strings.Fields(string(b)) {
				pid, _ := strconv.Atoi(f)
				deadline := time.Now().Add(3 * time.Second)
				for alive(pid) && time.Now().Before(deadline) {
					time.Sleep(50 * time.Millisecond)
				}
				if alive(pid) {
					t.Fatalf("process %d still running after Renew", pid)
				}
			}
		})
	}
}

// What Claude Code shows stays in the renewer: not in the outcome, not in
// the log, not in any file.
func TestNoScreenTextLeaves(t *testing.T) {
	const marker = "bob@example.com"
	var logged bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	defer func() { log.SetOutput(prev); log.SetFlags(flags) }()
	for _, mode := range []string{"renew", "norenew", "login"} {
		r := newRig(t, mode, "-say Signed in as "+marker)
		o, _ := r.renew(t)
		if s := fmt.Sprintf("%+v %v %s", o, o, o.Problem); strings.Contains(s, marker) || strings.Contains(s, "FAKE-") {
			t.Fatalf("%s: outcome %q", mode, s)
		}
		_ = filepath.WalkDir(filepath.Dir(r.c.Dir), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(marker)) {
					t.Fatalf("%s: %s holds screen text", mode, p)
				}
			}
			return nil
		})
	}
	if strings.Contains(logged.String(), marker) || strings.Contains(logged.String(), "FAKE-") {
		t.Fatal("screen text was logged")
	}
}

// The renewer reads the sign-in only through sharedread, read-only; Claude
// Code (here fakeclaude) is what writes it, by its own rename.
func TestNeverOpensCredentialForWriting(t *testing.T) {
	r := newRig(t, "renew")
	if runtime.GOOS != "windows" { // on Windows a read-only file cannot be replaced by a rename
		must(t, os.Chmod(r.cred, 0o400))
	}
	var mu sync.Mutex
	var opens []sharedread.Opened
	restore := sharedread.SetOpenTrace(func(o sharedread.Opened) {
		mu.Lock()
		opens = append(opens, o)
		mu.Unlock()
	})
	o, _ := r.renew(t)
	restore()
	if !o.OK || !has(r.lines(t), "RENEWED") {
		t.Fatalf("outcome %+v; record %q", o, r.lines(t))
	}
	mu.Lock()
	defer mu.Unlock()
	credOpens := 0
	for _, op := range opens {
		if op.Write {
			t.Fatalf("%s opened for writing", op.Path)
		}
		if op.Path == r.cred {
			credOpens++
		}
	}
	if credOpens == 0 {
		t.Fatal("the sign-in was not read through sharedread")
	}

	// and no code of the package can write a file: no write call in its
	// sources
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		must(t, err)
		for _, bad := range []string{"os.Create", "os.WriteFile", "os.OpenFile", "os.Rename", "os.Remove", "O_WRONLY",
			"O_RDWR", "os.Chmod", "atomicfile", "ioutil."} {
			if bytes.Contains(b, []byte(bad)) {
				t.Fatalf("%s uses %s", f, bad)
			}
		}
	}
}

// internal/renew never makes a network request itself (design D2) and
// starts no program but through the pseudo-terminal.
func TestNoNetHTTPImport(t *testing.T) {
	out, err := exec.Command(goBin(), "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == "net/http" || strings.HasPrefix(p, "net/http/") {
			t.Fatalf("internal/renew depends on %s", p)
		}
	}
	out, err = exec.Command(goBin(), "list", "-f", "{{join .Imports \" \"}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == "os/exec" || p == "net" {
			t.Fatalf("internal/renew imports %s", p)
		}
	}
}

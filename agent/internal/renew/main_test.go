package renew

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/clock"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/creds"
)

// fakeClaudeBin is tools/fakeclaude built once for the package's tests.
// No test here ever runs a real Claude Code.
var fakeClaudeBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakeclaude")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fakeClaudeBin = filepath.Join(dir, "fakeclaude"+exe())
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

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func goBin() string {
	p := filepath.Join(runtime.GOROOT(), "bin", "go"+exe())
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return "go"
}

// installFake copies fakeclaude to dir/claude[.exe] with its flags in the
// ".args" file next to it (one per line), so that it behaves as asked when
// the renewer starts it with Claude Code's own arguments.
func installFake(t *testing.T, dir string, flags ...string) string {
	t.Helper()
	must(t, os.MkdirAll(dir, 0o755))
	p := filepath.Join(dir, "claude"+exe())
	src, err := os.Open(fakeClaudeBin)
	must(t, err)
	defer src.Close()
	dst, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	must(t, err)
	_, err = io.Copy(dst, src)
	must(t, err)
	must(t, dst.Close())
	must(t, os.WriteFile(p+".args", []byte(strings.Join(flags, "\n")+"\n"), 0o644))
	return p
}

// fakeCreds is a made-up sign-in, expired an hour ago.
func fakeCreds() string {
	return `{"claudeAiOauth":{"accessToken":"fake-access","refreshToken":"fake-refresh","expiresAt":` +
		strconv.FormatInt(time.Now().Add(-time.Hour).UnixMilli(), 10) + `,"subscriptionType":"pro"}}`
}

// rig is one renewer set up against a fake Claude Code in temporary
// folders: a home with an expired fake sign-in, the dedicated folder and a
// record of what fakeclaude saw.
type rig struct {
	home, cred, record, pidfile, bin string
	reader                           *creds.Reader
	c                                *Claude
}

func newRig(t *testing.T, mode string, flags ...string) *rig {
	t.Helper()
	root := t.TempDir()
	r := &rig{home: filepath.Join(root, "home"), record: filepath.Join(root, "record.txt"),
		pidfile: filepath.Join(root, "pids.txt")}
	r.cred = filepath.Join(r.home, ".claude", ".credentials.json")
	must(t, os.MkdirAll(filepath.Dir(r.cred), 0o700))
	must(t, os.WriteFile(r.cred, []byte(fakeCreds()), 0o600))
	r.bin = installFake(t, filepath.Join(root, "bin"),
		append([]string{"-mode " + mode, "-record " + r.record, "-pidfile " + r.pidfile}, flags...)...)
	r.reader = creds.NewReader(creds.Options{Home: r.home})
	r.c = &Claude{
		Finder:  &ClaudeFinder{ConfigPath: r.bin, Home: r.home, Getenv: func(string) string { return "" }},
		Dir:     filepath.Join(root, "data", DirName),
		Environ: testEnv(r.home),
		Stamp:   r.reader.Stamp,
		Reload:  r.reader.Reload,
		Clock:   clock.Real{},
	}
	return r
}

// testEnv is this process's environment with the home in a temporary
// folder (so that fakeclaude never sees a real sign-in), and fake values of
// the variables the renewer must drop.
func testEnv(home string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR", "FAKECLAUDE_MODE", "TERM", "DISABLE_AUTOUPDATER",
			"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+home, "USERPROFILE="+home, "TERM=dumb",
		"ANTHROPIC_API_KEY=fake-key", "ANTHROPIC_AUTH_TOKEN=fake-auth", "CLAUDE_CODE_OAUTH_TOKEN=fake-oauth",
		"CLAUDE_CONFIG_DIR="+filepath.Join(home, "elsewhere"))
}

// lines is fakeclaude's record, read after the run.
func (r *rig) lines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(r.record)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), "\n")
}

func (r *rig) renew(t *testing.T) (Outcome, time.Duration) {
	t.Helper()
	start := time.Now()
	o := r.c.Renew(context.Background())
	return o, time.Since(start)
}

func has(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

func hasPrefix(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

package renew

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/clock"
)

var (
	elfHead    = []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}
	scriptHead = []byte("#!/usr/bin/env node\nrequire('./cli.js')\n")
)

func put(t *testing.T, p string, b []byte) string {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, b, 0o755))
	return p
}

// finder is a ClaudeFinder for goos over a temporary home, with PATH from
// path and the Homebrew folders moved into the temporary root.
func finder(t *testing.T, goos string) (*ClaudeFinder, string, *string, *clock.Fake) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	must(t, os.MkdirAll(home, 0o755))
	path := new(string)
	clk := clock.NewFake(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC))
	f := &ClaudeFinder{Home: home, GOOS: goos, Clock: clk, Getenv: func(k string) string {
		if k == "PATH" {
			return *path
		}
		return ""
	}}
	old := brewDirs
	brewDirs = []string{filepath.Join(root, "opt", "homebrew", "bin"), filepath.Join(root, "usr", "local", "bin")}
	t.Cleanup(func() { brewDirs = old })
	return f, root, path, clk
}

func TestFindOrder(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			f, root, path, _ := finder(t, goos)
			x := ""
			if goos == "windows" {
				x = ".exe"
			}
			pathDir := filepath.Join(root, "pathbin")
			*path = "relative" + string(filepath.ListSeparator) + pathDir
			want := []string{
				put(t, filepath.Join(root, "custom", "claude"+x), elfHead),
				put(t, filepath.Join(f.Home, ".local", "bin", "claude"+x), elfHead),
				put(t, filepath.Join(f.Home, ".claude", "local", "claude"+x), elfHead),
				put(t, filepath.Join(f.Home, ".claude", "bin", "claude"+x), elfHead),
			}
			if goos == "darwin" {
				want = append(want,
					put(t, filepath.Join(brewDirs[0], "claude"), elfHead),
					put(t, filepath.Join(brewDirs[1], "claude"), elfHead))
			} else {
				// Homebrew's folders are looked at on macOS only
				put(t, filepath.Join(brewDirs[0], "claude"), elfHead)
			}
			want = append(want, put(t, filepath.Join(pathDir, "claude"+x), elfHead))
			// a relative PATH entry is never searched
			rel := put(t, filepath.Join("relative", "claude"+x), elfHead)
			t.Cleanup(func() { os.RemoveAll("relative") })
			_ = rel
			f.ConfigPath = want[0]
			for i, w := range want {
				got, problem := f.Scan()
				if got != w || problem != "" {
					t.Fatalf("step %d: found %q (%s), want %q", i, got, problem, w)
				}
				must(t, os.Remove(w))
			}
			if got, problem := f.Scan(); got != "" || problem != NoCLI {
				t.Fatalf("nothing left: found %q (%s)", got, problem)
			}
		})
	}
}

// claude_path is used as recorded: a link is not resolved (Claude Code's
// updater moves its target).
func TestConfigPathNotResolved(t *testing.T) {
	f, root, _, _ := finder(t, "linux")
	target := put(t, filepath.Join(root, "versions", "2.1.0"), elfHead)
	link := filepath.Join(f.Home, ".local", "bin", "claude")
	must(t, os.MkdirAll(filepath.Dir(link), 0o755))
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	f.ConfigPath = link
	if got, problem := f.Scan(); got != link || problem != "" {
		t.Fatalf("found %q (%s), want the link %q", got, problem, link)
	}
	// a relative claude_path is not used
	f.ConfigPath = "claude"
	if got, _ := f.Scan(); got != link {
		t.Fatalf("found %q", got)
	}
}

func TestScriptIsNotRun(t *testing.T) {
	t.Run("npm launcher", func(t *testing.T) {
		f, root, path, _ := finder(t, "linux")
		put(t, filepath.Join(f.Home, ".local", "bin", "claude"), scriptHead)
		*path = filepath.Join(root, "npm", "bin")
		put(t, filepath.Join(*path, "claude"), scriptHead)
		if got, problem := f.Scan(); got != "" || problem != ScriptCLI {
			t.Fatalf("found %q (%s), want %s", got, problem, ScriptCLI)
		}
		// a native one later in the order is still used
		nat := put(t, filepath.Join(f.Home, ".claude", "local", "claude"), elfHead)
		if got, problem := f.Scan(); got != nat || problem != "" {
			t.Fatalf("found %q (%s)", got, problem)
		}
	})
	t.Run("Windows .cmd", func(t *testing.T) {
		f, root, path, _ := finder(t, "windows")
		*path = filepath.Join(root, "npm")
		put(t, filepath.Join(*path, "claude.cmd"), []byte("@ECHO off\r\nnode \"%~dp0\\node_modules\\cli.js\" %*\r\n"))
		put(t, filepath.Join(*path, "claude.ps1"), []byte("#!/usr/bin/env pwsh\r\n"))
		put(t, filepath.Join(*path, "claude"), scriptHead) // npm's sh launcher, no extension
		if got, problem := f.Scan(); got != "" || problem != ScriptCLI {
			t.Fatalf("found %q (%s), want %s", got, problem, ScriptCLI)
		}
	})
}

func TestNative(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		head []byte
		want bool
	}{
		{"elf", elfHead, true},
		{"macho64", []byte{0xfe, 0xed, 0xfa, 0xcf, 7, 0, 0, 1}, true},
		{"macho64-le", []byte{0xcf, 0xfa, 0xed, 0xfe, 7, 0, 0, 1}, true},
		{"fat", []byte{0xca, 0xfe, 0xba, 0xbe, 0, 0, 0, 2}, true},
		{"pe", []byte("MZ\x90\x00\x03\x00"), true},
		{"pe-short", []byte("MZ"), true},
		{"script", scriptHead, false},
		{"cmd", []byte("@ECHO off\r\n"), false},
		{"empty", nil, false},
		{"short-elf", []byte{0x7f, 'E', 'L'}, false},
		{"one-byte", []byte{'M'}, false},
		{"text", []byte("hello world"), false},
	} {
		p := put(t, filepath.Join(dir, c.name), c.head)
		if got := Native(p); got != c.want {
			t.Errorf("%s: Native %v, want %v", c.name, got, c.want)
		}
	}
	if Native(filepath.Join(dir, "missing")) || Native(dir) {
		t.Error("a missing file or a folder is native")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "elf"), link); err == nil && !Native(link) {
		t.Error("a link to a native file is not native")
	}
}

// Finding claude never starts it: the finder has no way to start a
// program, and the fake (which records every start) records nothing.
func TestNeverRunsVersion(t *testing.T) {
	typ := reflect.TypeOf(ClaudeFinder{})
	for i := 0; i < typ.NumField(); i++ {
		if f := typ.Field(i); f.Type.Kind() == reflect.Func && f.Name != "Getenv" {
			t.Fatalf("ClaudeFinder.%s can start something", f.Name)
		}
	}
	f, root, _, _ := finder(t, "linux")
	record := filepath.Join(root, "record.txt")
	f.ConfigPath = installFake(t, filepath.Join(root, "bin"), "-record "+record)
	f.GOOS = ""
	for i := 0; i < 3; i++ {
		if got, problem := f.Scan(); got != f.ConfigPath || problem != "" {
			t.Fatalf("found %q (%s)", got, problem)
		}
		f.Find()
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("the finder started claude")
	}
}

// Find looks again every 10 minutes; Scan at once.
func TestFindRescansEvery10Minutes(t *testing.T) {
	f, _, _, clk := finder(t, "linux")
	if _, problem := f.Find(); problem != NoCLI {
		t.Fatal(problem)
	}
	p := put(t, filepath.Join(f.Home, ".local", "bin", "claude"), elfHead)
	clk.Advance(Rescan - time.Second)
	if got, _ := f.Find(); got != "" {
		t.Fatalf("found %q before the rescan", got)
	}
	clk.Advance(time.Second)
	if got, _ := f.Find(); got != p {
		t.Fatalf("found %q after 10 minutes", got)
	}
}

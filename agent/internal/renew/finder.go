package renew

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/clock"
)

// Rescan is how long Find keeps what it found before it looks again.
const Rescan = 10 * time.Minute

// brewDirs are Homebrew's bin folders (Apple silicon, Intel), looked at on
// macOS only. A var so that tests can move them.
var brewDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// ClaudeFinder finds a native claude executable (design D2, finding claude).
// It only looks at files: it never starts one (never `claude --version`),
// and it has no way to.
type ClaudeFinder struct {
	// ConfigPath is config.json's claude_path, as install recorded it
	// (a link is used as the link). Used only when absolute.
	ConfigPath string
	// Home is the user's home folder.
	Home string
	// Getenv gives the agent's PATH (and PATHEXT on Windows); nil: os.Getenv.
	Getenv func(string) string
	// GOOS is the system whose names and places are used; "": this one.
	GOOS  string
	Clock clock.Clock

	mu      sync.Mutex
	scanned time.Time
	done    bool
	path    string
	problem string
}

// Find returns the claude to run, or "" and NoCLI or ScriptCLI. What it
// found is kept for Rescan; then it looks again.
func (f *ClaudeFinder) Find() (path, problem string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock().Now()
	if f.done && now.Sub(f.scanned) < Rescan && !now.Before(f.scanned) {
		return f.path, f.problem
	}
	return f.scanLocked(now)
}

// Scan looks again at once (the renewer calls it right before a run).
func (f *ClaudeFinder) Scan() (path, problem string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scanLocked(f.clock().Now())
}

func (f *ClaudeFinder) clock() clock.Clock {
	if f.Clock == nil {
		return clock.Real{}
	}
	return f.Clock
}

func (f *ClaudeFinder) scanLocked(now time.Time) (string, string) {
	f.path, f.problem = f.look()
	f.scanned, f.done = now, true
	return f.path, f.problem
}

func (f *ClaudeFinder) look() (string, string) {
	sawScript := false
	for _, p := range f.candidates() {
		st, err := os.Stat(p) // follows a link
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		// not executable: the shell would not run it either (the bits are
		// those of this system's files, whatever names GOOS asks for)
		if runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0 {
			continue
		}
		if Native(p) {
			return p, ""
		}
		sawScript = true // npm's launcher, a .cmd, anything not native: never run
	}
	if sawScript {
		return "", ScriptCLI
	}
	return "", NoCLI
}

func (f *ClaudeFinder) goos() string {
	if f.GOOS == "" {
		return runtime.GOOS
	}
	return f.GOOS
}

// candidates are the places to look, in the order of design D2.
//
// Ported from steipete/CodexBar (MIT) Sources/CodexBarCore/PathEnvironment.swift
// claudeWellKnownPaths @ a26ca57: the native installer's ~/.local/bin, the
// self-updating ~/.claude/local, the older per-user ~/.claude/bin and
// Homebrew's two bin folders (macOS). On Windows the same names carry
// ".exe".
func (f *ClaudeFinder) candidates() []string {
	goos := f.goos()
	x := ""
	if goos == "windows" {
		x = ".exe"
	}
	var out []string
	if filepath.IsAbs(f.ConfigPath) {
		out = append(out, f.ConfigPath) // as recorded: a link stays a link
	}
	if f.Home != "" {
		out = append(out,
			filepath.Join(f.Home, ".local", "bin", "claude"+x),
			filepath.Join(f.Home, ".claude", "local", "claude"+x),
			filepath.Join(f.Home, ".claude", "bin", "claude"+x))
	}
	if goos == "darwin" {
		for _, d := range brewDirs {
			out = append(out, filepath.Join(d, "claude"))
		}
	}
	return append(out, f.onPath(goos)...)
}

// onPath are the claude files the agent's PATH names: absolute entries
// only (a relative one depends on the working folder); on Windows every
// PATHEXT name.
func (f *ClaudeFinder) onPath(goos string) []string {
	getenv := f.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	path := getenv("PATH")
	names := []string{"claude"}
	if goos == "windows" {
		if path == "" {
			path = getenv("Path")
		}
		exts := strings.Split(strings.ToLower(getenv("PATHEXT")), ";")
		if len(exts) == 1 && exts[0] == "" {
			exts = []string{".com", ".exe", ".bat", ".cmd"}
		}
		names = names[:0]
		for _, e := range exts {
			if e != "" {
				names = append(names, "claude"+e)
			}
		}
	}
	var out []string
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		for _, n := range names {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

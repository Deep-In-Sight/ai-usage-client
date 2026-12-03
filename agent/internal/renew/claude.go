// Package renew has Claude Code renew its own expired sign-in (design D2):
// it starts the user's native claude in a pseudo-terminal of its own, in
// an empty folder of the agent's, types /usage, and watches the stored
// sign-in. Success is only a changed sign-in with a new expiry ahead.
//
// The agent itself never asks for a token and never writes a sign-in:
// Claude Code does the renewal with its own code. This package imports no
// HTTP client, opens the sign-in only through internal/sharedread (read
// only), and keeps nothing of what Claude Code shows but the last 8 KiB of
// text in memory while it runs; only the fixed reason codes below leave it.
package renew

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/clock"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/creds"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/pty"
)

// Timing (design D2).
const (
	SeeChange  = 16 * time.Second         // from the start until the sign-in must have changed
	Settle     = time.Second              // after a change, for Claude Code to finish writing
	EndGrace   = 2 * time.Second          // ending Claude Code and all it started
	Budget     = 20 * time.Second         // the whole renewal
	MinGap     = 5 * time.Minute          // between two attempts
	MaxGap     = time.Hour                // the longest rest after failures
	EnterEvery = 800 * time.Millisecond   // Enter while no dialog is shown, after /usage
	QuietStart = 3 * time.Second          // /usage without a prompt seen, when no dialog is shown
	statEvery  = 250 * time.Millisecond   // how often the sign-in's stamp is looked at
	tick       = 50 * time.Millisecond    // the loop's pace while nothing arrives
	minAhead   = time.Minute              // a renewed sign-in must be valid at least this long
	endWait    = EndGrace - pty.AfterKill // Session.End's grace: 1 s + AfterKill 1 s = EndGrace
)

// Reason codes (design D2 table); sent to the server as renew_problem.
const (
	NoCLI          = "no_cli"
	ScriptCLI      = "script_cli"
	NoRefreshToken = "no_refresh_token"
	CoolingOff     = "cooling_off"
	SignInNeeded   = "sign_in_needed"
	NoChange       = "no_change"
	StartFailed    = "start_failed"
	Keychain       = "keychain"
)

// DirName is the agent's own folder for Claude Code, under its data
// folder: the only folder whose trust dialog the renewer accepts.
const DirName = "claude-renew"

// usageCommand is what the renewer types. CodexBar's touchOAuthAuthPath
// sends /status; on a real PC /status did not make Claude Code renew its
// sign-in and /usage did (owner's check, 2026-12-03).
const usageCommand = "/usage"

// Outcome is one renewal's result: OK, or one reason code. It never holds
// anything Claude Code showed.
type Outcome struct {
	OK        bool
	Problem   string // a reason code; "" when OK
	Took      time.Duration
	NewExpiry time.Time // the renewed sign-in's expiry (OK only)
}

// Claude renews the Claude Code sign-in by starting Claude Code.
type Claude struct {
	Finder *ClaudeFinder
	// Dir is <data>/claude-renew; created when missing.
	Dir string
	// ConfigDir is CLAUDE_CONFIG_DIR from config.json, "" for none.
	ConfigDir string
	// Environ is the agent's environment, the base of Claude Code's.
	Environ []string
	// Stamp and Reload read the stored sign-in (creds.Reader's).
	Stamp  func(context.Context) (creds.Stamp, error)
	Reload func(context.Context) creds.Login
	// Start starts a program in a pseudo-terminal; nil: pty.Start.
	Start func(pty.Cmd) (pty.Session, error)
	Clock clock.Clock
}

// Args are Claude Code's arguments: no tool allowed, no MCP server but
// none given, Remote Control and the user's hooks off for this run, without
// changing the user's saved settings.
//
// Ported from steipete/CodexBar (MIT) Sources/CodexBarCore/Providers/Claude/ClaudeCLISession.swift
// launchArguments/probeSettingsArguments @ a26ca57, without --session-id
// (design D2: the agent deletes nothing under ~/.claude, so it does not
// pin a session to clean up).
func Args() []string {
	return []string{"--allowed-tools", "", "--strict-mcp-config",
		"--settings", `{"remoteControlAtStartup":false,"disableAllHooks":true}`}
}

// dropped are the variables Claude Code must not get: with an API key or
// a token in the environment it would not use (or renew) its OAuth
// sign-in; TERM, DISABLE_AUTOUPDATER and CLAUDE_CONFIG_DIR are set anew.
var dropped = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
	"TERM", "DISABLE_AUTOUPDATER", "CLAUDE_CONFIG_DIR"}

// env is Claude Code's environment (design D2).
func (c *Claude) env() []string {
	out := make([]string, 0, len(c.Environ)+3)
	for _, kv := range c.Environ {
		name, _, _ := strings.Cut(kv, "=")
		keep := true
		for _, d := range dropped {
			if strings.EqualFold(name, d) {
				keep = false
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	out = append(out, "TERM=xterm-256color", "DISABLE_AUTOUPDATER=1")
	if c.ConfigDir != "" {
		out = append(out, "CLAUDE_CONFIG_DIR="+c.ConfigDir)
	}
	return out
}

// ownFolder: Dir is the renewer's dedicated folder, the only one whose
// trust dialog may be accepted (CodexBar's isDedicatedProbeWorkingDirectory
// rule).
func (c *Claude) ownFolder() bool {
	return filepath.IsAbs(c.Dir) && filepath.Base(filepath.Clean(c.Dir)) == DirName
}

// Renew runs Claude Code once and says whether the sign-in was renewed.
// It takes at most Budget. It never logs and never returns anything
// Claude Code showed.
//
// Ported from steipete/CodexBar (MIT) Sources/CodexBarCore/Providers/Claude/ClaudeOAuth/ClaudeOAuthDelegatedRefreshCoordinator.swift
// performAttempt @ a26ca57: take the sign-in's stamp before, run the CLI,
// and count it a success only when the stored sign-in changed.
func (c *Claude) Renew(ctx context.Context) (o Outcome) {
	clk := c.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	began := clk.Now()
	defer func() { o.Took = clk.Now().Sub(began) }()
	// every read of the sign-in is over before the ending's share of the
	// budget begins
	ctx, cancel := context.WithTimeout(ctx, Budget-EndGrace)
	defer cancel()

	path, problem := c.Finder.Scan()
	if problem != "" {
		return Outcome{Problem: problem}
	}
	if !c.Reload(ctx).CanRefresh {
		return Outcome{Problem: NoRefreshToken}
	}
	before, err := c.Stamp(ctx)
	if err != nil {
		return Outcome{Problem: Keychain} // only the macOS keychain read can fail here
	}
	if !filepath.IsAbs(c.Dir) || mkdir(c.Dir) != nil {
		return Outcome{Problem: StartFailed}
	}
	start := c.Start
	if start == nil {
		start = pty.Start
	}
	s, err := start(pty.Cmd{Path: path, Args: Args(), Env: c.env(), Dir: c.Dir,
		Cols: pty.DefaultCols, Rows: pty.DefaultRows})
	if err != nil {
		return Outcome{Problem: StartFailed}
	}
	// End's error (a process left) is the pty's to report; nothing here
	// could do more
	defer s.End(endWait)
	return c.talk(ctx, clk, s, before)
}

// talk answers Claude Code's screens and watches the sign-in until it
// changes or SeeChange has passed.
//
// Ported from steipete/CodexBar (MIT) Sources/CodexBarCore/Providers/Claude/ClaudeStatusProbe.swift
// touchOAuthAuthPath @ a26ca57 (with ClaudeCLISession.swift's capture
// loop): send the command, then Enter every 0.8 s, without reading the
// answer; the folder-trust dialog answered by workspaceTrustKeys (at most
// four keys, none after Esc), and a cursor-position query answered as a
// terminal would. We send /usage where CodexBar sends /status (see
// usageCommand).
func (c *Claude) talk(ctx context.Context, clk clock.Clock, s pty.Session, before creds.Stamp) Outcome {
	out := make(chan []byte, 16)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		defer close(out)
		buf := make([]byte, 4096)
		for {
			n, err := s.Read(buf)
			if n > 0 {
				b := append([]byte(nil), buf[:n]...)
				select {
				case out <- b:
				case <-quit:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	started := clk.Now()
	deadline := started.Add(SeeChange)
	if dl, ok := ctx.Deadline(); ok {
		if lim := dl.Add(-Settle); lim.Before(deadline) {
			deadline = lim
		}
	}
	var (
		w          window
		accepts    = c.ownFolder()
		trustLeft  = 4
		sent       bool
		sawLogin   bool
		lastEnter  time.Time
		nextStat   = started.Add(statEvery)
		changedAt  time.Time // zero: no change seen (or the last one did not count)
		exited     = s.Exited()
		send       = func(k string) { _, _ = s.Write([]byte(k)) }
		failReason = func() Outcome {
			if sawLogin {
				return Outcome{Problem: SignInNeeded}
			}
			return Outcome{Problem: NoChange}
		}
	)
	for {
		now := clk.Now()
		if !changedAt.IsZero() && !now.Before(changedAt.Add(Settle)) {
			l := c.Reload(ctx)
			if l.ExpiresAt.After(clk.Now().Add(minAhead)) {
				return Outcome{OK: true, NewExpiry: l.ExpiresAt}
			}
			changedAt = time.Time{} // changed, but not renewed: keep watching
		}
		if changedAt.IsZero() && !now.Before(deadline) {
			return failReason()
		}
		if changedAt.IsZero() && !now.Before(nextStat) {
			nextStat = now.Add(statEvery)
			if st, err := c.Stamp(ctx); err == nil && st != before {
				before, changedAt = st, now
				continue
			}
		}

		select {
		case b, ok := <-out:
			if !ok {
				out = nil
				break
			}
			if w.add(b) {
				send("\x1b[1;1R")
			}
		case <-exited:
			exited = nil
			// the program ended: one more look at the sign-in a little later
			if lim := clk.Now().Add(Settle); lim.Before(deadline) {
				deadline = lim
			}
			nextStat = clk.Now()
		case <-clk.After(tick):
		case <-ctx.Done():
			return failReason()
		}
		if !changedAt.IsZero() || exited == nil {
			continue // settling, or nobody to type to
		}

		now = clk.Now()
		screen := w.text()
		if keys, pending := TrustKeys(screen, accepts); pending {
			if keys != "" && trustLeft > 0 {
				send(keys)
				if keys == "\x1b" {
					trustLeft = 0
				} else {
					trustLeft--
				}
				w.reset()
			}
			continue
		}
		if loginShown(screen, sent) {
			sawLogin = true
			continue // no key to a login screen
		}
		if otherDialog(screen) {
			continue
		}
		if !sent {
			if promptShown(screen) || !now.Before(started.Add(QuietStart)) {
				send(usageCommand + "\r")
				sent, lastEnter = true, now
				w.reset()
			}
			continue
		}
		if !now.Before(lastEnter.Add(EnterEvery)) {
			send("\r")
			lastEnter = now
		}
	}
}

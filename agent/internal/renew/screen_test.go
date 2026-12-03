package renew

import (
	"strings"
	"testing"
)

// The cases of CodexBar's workspaceTrustKeys (ClaudeCLISession.swift
// @ a26ca57), ported.
func TestTrustKeysPort(t *testing.T) {
	const (
		esc  = "\x1b"
		up   = "\x1b[A"
		down = "\x1b[B"
	)
	dialog := func(marker int) string {
		m := []string{"  ", "  "}
		if marker > 0 {
			m[marker-1] = "❯ "
		}
		return "Do you trust the files in this folder?\n\n" + m[0] + "1. Yes, I trust this folder\n" + m[1] + "2. No, exit\n"
	}
	for _, c := range []struct {
		name, screen string
		accepts      bool
		keys         string
		pending      bool
	}{
		{"no dialog", "Welcome to Claude Code\n> ", true, "", false},
		{"no dialog, refusing", "> /usage\n", false, "", false},
		{"question only, accepts", "Do you trust the files in this folder?", true, "y\r", true},
		{"question only, refuses", "Do you trust the files in this folder?", false, esc, true},
		{"marker on yes", dialog(1), true, "\r", true},
		{"marker below yes", dialog(2), true, up, true},
		{"marker above yes", "Do you trust the files in this folder?\n\n❯ 0. Show details\n  1. Yes, I trust this folder\n", true, down, true},
		{"no marker yet", dialog(0), true, "", true},
		{"marker in another block", "❯ Tips\n\n  1. Yes, I trust this folder\n  2. No, exit\n", true, "", true},
		{"option list, refuses", dialog(1), false, esc, true},
		{"quick safety check, accepts", "Quick safety check: is this a project you trust?", true, "", true},
		{"quick safety check, refuses", "Quick safety check: is this a project you trust?", false, esc, true},
		{"ready to code, accepts", "Ready to code here?", true, "\r", true},
		{"ready to code, refuses", "Ready to code here?", false, esc, true},
		{"ANSI stripped first", "\x1b[1mDo you trust\x1b[0m the files\x1b[2Cin this folder?\r\n\r\n\x1b[36m❯\x1b[39m 1. Yes,\x1b[1CI trust this folder\r\n  2. No, exit", true, "\r", true},
		{"spacing and case ignored", "DO YOU TRUST THE FILES   IN THIS FOLDER ?\n\n ❯   1.  yes, i trust   this folder", true, "\r", true},
	} {
		keys, pending := TrustKeys(c.screen, c.accepts)
		if keys != c.keys || pending != c.pending {
			t.Errorf("%s: (%q, %v), want (%q, %v)", c.name, keys, pending, c.keys, c.pending)
		}
	}
}

// The window keeps only the last 8 KiB of the text, control sequences
// removed, and tells when the program asks where the cursor is.
func TestWindow(t *testing.T) {
	var w window
	if w.add([]byte("\x1b]0;title\x07\x1b[?25lhello\x1b[0m\r\n> ")) {
		t.Fatal("no cursor query was sent")
	}
	if got := w.text(); got != "hello\n> " {
		t.Fatalf("text %q", got)
	}
	// a sequence split across reads is still removed
	w.reset()
	w.add([]byte("a\x1b[3"))
	w.add([]byte("8;5;12mb"))
	if got := w.text(); got != "ab" {
		t.Fatalf("text %q", got)
	}
	if !w.add([]byte("\x1b[6n")) {
		t.Fatal("cursor query not seen")
	}
	w.reset()
	w.add([]byte(strings.Repeat("x", 3*windowSize) + "END"))
	if got := w.text(); len(got) != windowSize || !strings.HasSuffix(got, "END") {
		t.Fatalf("kept %d bytes", len(got))
	}
}

func TestScreens(t *testing.T) {
	for _, c := range []struct {
		screen          string
		prompt, login   bool
		other           bool
		loginAfterUsage bool
	}{
		{"Welcome\n\n> ", true, false, false, false},
		{"│ > Try \"fix lint errors\"\n", true, false, false, false},
		{"Select login method:\n ❯ 1. Claude account", false, true, false, true},
		{"Invalid API key · Please run /login", false, true, false, true},
		{"/login  Sign in with your Anthropic account\n> /", true, true, false, false},
		{"Choose the text style that looks best with your terminal", false, false, true, false},
		{"Do you trust the files in this folder?\n❯ 1. Yes, I trust this folder", false, false, false, false},
	} {
		if got := promptShown(c.screen); got != c.prompt {
			t.Errorf("%q: prompt %v", c.screen, got)
		}
		if got := loginShown(c.screen, false); got != c.login {
			t.Errorf("%q: login %v", c.screen, got)
		}
		if got := loginShown(c.screen, true); got != c.loginAfterUsage {
			t.Errorf("%q: login after /usage %v", c.screen, got)
		}
		if got := otherDialog(c.screen); got != c.other {
			t.Errorf("%q: other dialog %v", c.screen, got)
		}
	}
}

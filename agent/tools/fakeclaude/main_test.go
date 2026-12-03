package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A fake sign-in: every value is made up.
const fakeCreds = `{"claudeAiOauth":{"accessToken":"fake-access","refreshToken":"fake-refresh","expiresAt":1000,"scopes":["user:inference"],"subscriptionType":"pro"}}`

// home makes a temporary home with a fake sign-in and returns the home and
// the credential file's path.
func home(t *testing.T) (string, string) {
	t.Helper()
	h := t.TempDir()
	p := filepath.Join(h, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(fakeCreds), 0o600); err != nil {
		t.Fatal(err)
	}
	return h, p
}

func play(t *testing.T, args []string, env []string, input string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	w := world{env: env, in: strings.NewReader(input), out: &out}
	code := run(args, w)
	return out.String(), code
}

func expiresAt(t *testing.T, path string) int64 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		O struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresAt    int64  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("credential file is not JSON: %v", err)
	}
	if v.O.AccessToken != "fake-access" || v.O.RefreshToken != "fake-refresh" {
		t.Fatal("the other fields of the sign-in changed")
	}
	return v.O.ExpiresAt
}

func renewedNow(t *testing.T, path string) {
	t.Helper()
	got := time.UnixMilli(expiresAt(t, path))
	want := time.Now().Add(8 * time.Hour)
	if d := got.Sub(want); d < -time.Minute || d > time.Minute {
		t.Fatalf("expiresAt %v, want about %v", got, want)
	}
}

func TestRenewsOnUsage(t *testing.T) {
	h, p := home(t)
	out, code := play(t, []string{"-mode", "renew"}, []string{"HOME=" + h}, "/usage\r")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "> ") || !strings.Contains(out, "/usage") || !strings.Contains(out, "FAKE-USAGE-ANSWER") {
		t.Fatalf("screen %q", out)
	}
	renewedNow(t, p)
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.tmp")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestDoesNotRenewOnStatus(t *testing.T) {
	h, p := home(t)
	if _, code := play(t, []string{"-mode", "renew"}, []string{"HOME=" + h}, "/status\r\r\r"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := expiresAt(t, p); got != 1000 {
		t.Fatalf("/status renewed the sign-in (expiresAt %d)", got)
	}
}

func TestNoRenewModeAnswersWithoutRenewing(t *testing.T) {
	h, p := home(t)
	out, _ := play(t, []string{"-mode", "norenew"}, []string{"HOME=" + h}, "/usage\r")
	if !strings.Contains(out, "FAKE-USAGE-ANSWER") {
		t.Fatalf("screen %q", out)
	}
	if got := expiresAt(t, p); got != 1000 {
		t.Fatalf("norenew renewed (expiresAt %d)", got)
	}
}

func TestModeFromEnvironment(t *testing.T) {
	h, p := home(t)
	play(t, nil, []string{"HOME=" + h, "FAKECLAUDE_MODE=renew"}, "/usage\r")
	renewedNow(t, p)
}

func TestHonoursClaudeConfigDir(t *testing.T) {
	h, inHome := home(t)
	cfg, p := home(t)
	p2 := filepath.Join(cfg, ".credentials.json")
	if err := os.Rename(p, p2); err != nil {
		t.Fatal(err)
	}
	play(t, []string{"-mode", "renew"}, []string{"HOME=" + h, "CLAUDE_CONFIG_DIR=" + cfg}, "/usage\r")
	renewedNow(t, p2)
	if got := expiresAt(t, inHome); got != 1000 {
		t.Fatal("renewed the sign-in under HOME although CLAUDE_CONFIG_DIR is set")
	}
}

func TestLoginModeShowsTheLoginScreen(t *testing.T) {
	h, p := home(t)
	out, _ := play(t, []string{"-mode", "login"}, []string{"HOME=" + h}, "/usage\r\r")
	if !strings.Contains(out, "Select login method:") {
		t.Fatalf("screen %q", out)
	}
	if got := expiresAt(t, p); got != 1000 {
		t.Fatal("login mode renewed")
	}
}

func TestTrustAcceptsOnlyEnterOnYes(t *testing.T) {
	h, p := home(t)
	out, code := play(t, []string{"-mode", "trust"}, []string{"HOME=" + h}, "\r/usage\r")
	if code != 0 || !strings.Contains(out, "❯ 1. Yes, I trust this folder") {
		t.Fatalf("exit %d, screen %q", code, out)
	}
	renewedNow(t, p)
}

func TestTrustRefusedByEscOrNo(t *testing.T) {
	for name, keys := range map[string]string{"esc": "\x1b", "no": "\x1b[B\r"} {
		t.Run(name, func(t *testing.T) {
			h, p := home(t)
			_, code := play(t, []string{"-mode", "trust"}, []string{"HOME=" + h}, keys+"/usage\r")
			if code == 0 {
				t.Fatal("trust dialog refused but fakeclaude went on")
			}
			if got := expiresAt(t, p); got != 1000 {
				t.Fatal("renewed after the trust dialog was refused")
			}
		})
	}
}

func TestRecordKeepsNoSecretValues(t *testing.T) {
	h, _ := home(t)
	rec := filepath.Join(t.TempDir(), "rec")
	env := []string{"HOME=" + h, "ANTHROPIC_API_KEY=fake-key-value", "CLAUDE_CODE_OAUTH_TOKEN=fake-token-value",
		"DISABLE_AUTOUPDATER=1", "TERM=xterm-256color"}
	play(t, []string{"--allowed-tools", "", "--strict-mcp-config", "-record", rec, "-mode", "norenew"}, env, "/usage\r")
	b, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"ARGS ", `"--allowed-tools" ""`, "ENV ANTHROPIC_API_KEY\n", "ENV CLAUDE_CODE_OAUTH_TOKEN\n",
		"ENV DISABLE_AUTOUPDATER=1\n", "ENV TERM=xterm-256color\n", "LINE /usage\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("record lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "fake-key-value") || strings.Contains(s, "fake-token-value") {
		t.Errorf("record holds a secret value:\n%s", s)
	}
}

func TestSlowDelaysThePrompt(t *testing.T) {
	h, _ := home(t)
	began := time.Now()
	out, _ := play(t, []string{"-slow", "300ms"}, []string{"HOME=" + h}, "")
	if time.Since(began) < 300*time.Millisecond || !strings.Contains(out, "> ") {
		t.Fatalf("prompt after %v: %q", time.Since(began), out)
	}
}

func TestIgnoresClaudesOwnFlags(t *testing.T) {
	h, p := home(t)
	args := []string{"--allowed-tools", "", "--strict-mcp-config", "--settings", `{"remoteControlAtStartup":false,"disableAllHooks":true}`, "-mode", "renew"}
	if _, code := play(t, args, []string{"HOME=" + h}, "/usage\r"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	renewedNow(t, p)
}

func TestSayShowsTextFirst(t *testing.T) {
	h, _ := home(t)
	out, _ := play(t, []string{"-say", "Signed in as bob@example.com"}, []string{"HOME=" + h}, "")
	if i, j := strings.Index(out, "Signed in as bob@example.com"), strings.Index(out, "> "); i < 0 || j < i {
		t.Fatalf("screen %q", out)
	}
}

// fakeclaude is a stand-in for Claude Code in tests and CI: a program that
// draws a prompt on its terminal and answers a few keys the agent's
// renewer sends. Test tooling only, never shipped (release builds build
// ./cmd/ai-usage only). Every value it writes is fake.
//
// Flags come from the environment (FAKECLAUDE_MODE), then from a file next
// to the executable ("<executable>.args", one flag per line, so a test can
// give a copy its behaviour when the agent starts it with Claude Code's
// own arguments), then from the command line. Arguments it does not know
// (Claude Code's own) are ignored.
//
//	-mode renew|norenew|login|trust|hang|child   (default norenew)
//	-slow D          wait D before drawing the prompt
//	-record FILE     append the arguments, the folder, the environment's
//	                 names (and values, except of secret-looking names) and
//	                 every line typed
//	-pidfile FILE    write its process id (and, -mode child, the child's)
//	-check-tty       print whether stdin and stdout are terminals
//	-check-window    print whether it has a visible console window (Windows)
//	-say TEXT        show TEXT before anything else (a marker a test looks
//	                 for where it must never appear)
//
// Modes: renew rewrites the sign-in's expiresAt to now + 8 h (atomically)
// when "/usage" and Enter are typed, and never on "/status"; norenew
// answers without renewing; login shows a login-method screen and waits;
// trust shows the folder-trust dialog first and accepts only Enter with
// the marker on "Yes" (Esc, or Enter on "No", ends it), then renews like
// renew; hang ignores SIGTERM and keeps running after its input ends;
// child starts a child in its own process group that sleeps, then behaves
// like hang. "/exit" ends every mode but login.
//
// The sign-in is $CLAUDE_CONFIG_DIR/.credentials.json when that is set,
// else $HOME/.claude/.credentials.json (USERPROFILE when HOME is unset).
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// world is what run works with, so that tests can give it plain readers.
type world struct {
	env []string
	in  io.Reader
	out io.Writer
	// tty says whether stdin and stdout are terminals (nil: neither).
	tty func() (in, out bool)
	// window says "none", "hidden" or "visible" (nil: "none").
	window func() string
	// child starts `<self> -sleep` in its own process group (nil: none).
	child func() (int, error)
}

func main() {
	restore := rawInput()
	w := world{env: os.Environ(), in: os.Stdin, out: os.Stdout, tty: ttys, window: consoleWindow, child: startChild}
	code := run(os.Args[1:], w)
	restore()
	os.Exit(code)
}

type opts struct {
	mode, record, pidfile, say string
	slow                       time.Duration
	checkTTY, checkWindow      bool
	sleep                      bool
}

// parse reads the flags it knows from args and skips everything else.
func parse(o *opts, args []string) {
	for i := 0; i < len(args); i++ {
		name, val, hasVal := strings.Cut(args[i], "=")
		if !strings.HasPrefix(name, "-") || strings.HasPrefix(name, "--") {
			continue // not one of ours (Claude Code's flags start with --)
		}
		next := func() string {
			if hasVal {
				return val
			}
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch name {
		case "-mode":
			o.mode = next()
		case "-record":
			o.record = next()
		case "-pidfile":
			o.pidfile = next()
		case "-say":
			o.say = next()
		case "-slow":
			if d, err := time.ParseDuration(next()); err == nil {
				o.slow = d
			}
		case "-check-tty":
			o.checkTTY = true
		case "-check-window":
			o.checkWindow = true
		case "-sleep":
			o.sleep = true
		}
	}
}

// fileArgs are the flags in "<executable>.args".
func fileArgs() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(exe + ".args")
	if err != nil {
		if b, err = os.ReadFile(strings.TrimSuffix(exe, filepath.Ext(exe)) + ".args"); err != nil {
			return nil
		}
	}
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, strings.SplitN(l, " ", 2)...)
		}
	}
	return out
}

func getenv(env []string, name string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

// secretName says whether an environment variable's value must not be
// recorded.
func secretName(name string) bool {
	n := strings.ToUpper(name)
	for _, s := range []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "COOKIE"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

func run(args []string, w world) int {
	o := opts{mode: getenv(w.env, "FAKECLAUDE_MODE")}
	if o.mode == "" {
		o.mode = "norenew"
	}
	parse(&o, fileArgs())
	parse(&o, args)
	if o.sleep { // the child of -mode child
		time.Sleep(10 * time.Minute)
		return 0
	}
	rec := func(s string) {
		if o.record == "" {
			return
		}
		f, err := os.OpenFile(o.record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(f, s)
			f.Close()
		}
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = strconv.Quote(a)
	}
	rec("ARGS " + strings.Join(quoted, " "))
	if wd, err := os.Getwd(); err == nil {
		rec("DIR " + wd)
	}
	if w.tty != nil {
		in, out := w.tty()
		rec("TTY stdin=" + yes(in) + " stdout=" + yes(out))
	}
	env := append([]string(nil), w.env...)
	sort.Strings(env)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if secretName(k) {
			rec("ENV " + k)
		} else {
			rec("ENV " + k + "=" + v)
		}
	}
	say := func(s string) { _, _ = io.WriteString(w.out, s) }
	if o.say != "" {
		say(o.say + "\r\n")
	}

	if o.checkTTY {
		in, out := false, false
		if w.tty != nil {
			in, out = w.tty()
		}
		say(fmt.Sprintf("tty:stdin=%s,stdout=%s\r\n", yes(in), yes(out)))
	}
	if o.checkWindow {
		state := "none"
		if w.window != nil {
			state = w.window()
		}
		say("window:" + state + ":end\r\n")
	}
	stay := false // keep running after the input ends
	pids := []string{strconv.Itoa(os.Getpid())}
	switch o.mode {
	case "hang":
		signal.Ignore(syscall.SIGTERM)
		stay = true
	case "child":
		if w.child != nil {
			pid, err := w.child()
			if err != nil {
				fmt.Fprintln(os.Stderr, "fakeclaude: child:", err)
				return 2
			}
			pids = append(pids, strconv.Itoa(pid))
		}
		signal.Ignore(syscall.SIGTERM)
		stay = true
	}
	if o.pidfile != "" {
		_ = os.WriteFile(o.pidfile, []byte(strings.Join(pids, " ")+"\n"), 0o600)
	}
	if o.slow > 0 {
		time.Sleep(o.slow)
	}
	in := bufio.NewReader(w.in)
	keys := newKeys(in)

	if o.mode == "login" {
		say("Welcome to Claude Code (fake)\r\n\r\nSelect login method:\r\n\r\n ❯ 1. Claude account with subscription\r\n   2. Anthropic Console account\r\n")
		for {
			k, err := keys.next()
			if err != nil {
				return 0
			}
			if k.enter {
				rec("LINE (login screen)")
			}
		}
	}
	if o.mode == "trust" {
		if !trust(keys, say, rec) {
			return 1
		}
	}
	renew := o.mode == "renew" || o.mode == "trust"
	code := prompt(keys, say, rec, renew, w.env)
	if code < 0 {
		if stay {
			for {
				time.Sleep(time.Hour)
			}
		}
		return 0
	}
	return code
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// trust shows the folder-trust dialog and says whether it was accepted.
func trust(keys *keys, say func(string), rec func(string)) bool {
	on := 1
	draw := func() {
		m1, m2 := "  ", "  "
		if on == 1 {
			m1 = "❯ "
		} else {
			m2 = "❯ "
		}
		say("\r\nDo you trust the files in this folder?\r\n\r\n" + m1 + "1. Yes, I trust this folder\r\n" + m2 + "2. No, exit\r\n")
	}
	draw()
	for {
		k, err := keys.next()
		if err != nil {
			return false
		}
		switch {
		case k.esc:
			rec("TRUST esc")
			return false
		case k.down && on == 1, k.up && on == 2:
			on = 3 - on
			draw()
		case k.enter && on == 1:
			rec("TRUST yes")
			return true
		case k.enter:
			rec("TRUST no")
			return false
		}
	}
}

// prompt draws "> " and handles typed lines until "/exit" (returns 0) or
// the input ends (returns -1).
func prompt(keys *keys, say func(string), rec func(string), renew bool, env []string) int {
	say("\r\n> ")
	var line []rune
	for {
		k, err := keys.next()
		if err != nil {
			return -1
		}
		switch {
		case k.enter:
			l := string(line)
			line = line[:0]
			say("\r\n")
			if l != "" {
				rec("LINE " + l)
			}
			switch l {
			case "/usage":
				say("FAKE-USAGE-ANSWER Current session 42% used\r\n")
				if renew {
					if err := renewSignIn(env); err != nil {
						say("fakeclaude: " + err.Error() + "\r\n")
						rec("RENEW failed")
					} else {
						rec("RENEWED")
					}
				}
			case "/status":
				say("FAKE-STATUS-ANSWER Version 9.9.9 (fake)\r\n")
			case "/exit":
				return 0
			}
			say("> ")
		case k.backspace:
			if len(line) > 0 {
				line = line[:len(line)-1]
				say("\b \b")
			}
		case k.r != 0:
			line = append(line, k.r)
			say(string(k.r))
		}
	}
}

// credPath is the sign-in file Claude Code would use.
func credPath(env []string) (string, error) {
	if d := getenv(env, "CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".credentials.json"), nil
	}
	h := getenv(env, "HOME")
	if h == "" {
		h = getenv(env, "USERPROFILE")
	}
	if h == "" {
		return "", errors.New("no home folder")
	}
	return filepath.Join(h, ".claude", ".credentials.json"), nil
}

// renewSignIn sets the fake sign-in's expiresAt to now + 8 h, keeping
// every other field, through a temporary file and a rename.
func renewSignIn(env []string) error {
	p, err := credPath(env)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return errors.New("no sign-in file")
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	var all map[string]any
	if err := dec.Decode(&all); err != nil {
		return errors.New("sign-in file is not JSON")
	}
	o, ok := all["claudeAiOauth"].(map[string]any)
	if !ok {
		return errors.New("sign-in file has no claudeAiOauth")
	}
	o["expiresAt"] = json.Number(strconv.FormatInt(time.Now().Add(8*time.Hour).UnixMilli(), 10))
	nb, err := json.Marshal(all)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".credentials.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(nb)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		_ = os.Chmod(tmp, 0o600)
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// key is one key typed.
type key struct {
	r                               rune
	enter, esc, up, down, backspace bool
}

type keys struct {
	in     *bufio.Reader
	lastCR bool
}

func newKeys(in *bufio.Reader) *keys { return &keys{in: in} }

// next reads one key: Enter is "\r" or "\n" (a "\n" right after "\r"
// is the same Enter); Esc alone is Esc; ESC [ A / B are up and down.
func (k *keys) next() (key, error) {
	for {
		r, _, err := k.in.ReadRune()
		if err != nil {
			return key{}, err
		}
		cr := k.lastCR
		k.lastCR = r == '\r'
		switch r {
		case '\r':
			return key{enter: true}, nil
		case '\n':
			if cr {
				continue
			}
			return key{enter: true}, nil
		case 0x7f, '\b':
			return key{backspace: true}, nil
		case 0x1b:
			if k.in.Buffered() == 0 {
				return key{esc: true}, nil
			}
			if b, _ := k.in.Peek(1); len(b) == 1 && b[0] != '[' && b[0] != 'O' {
				return key{esc: true}, nil
			}
			_, _ = k.in.ReadByte()
			c, err := k.in.ReadByte()
			if err != nil {
				return key{}, err
			}
			switch c {
			case 'A':
				return key{up: true}, nil
			case 'B':
				return key{down: true}, nil
			}
			// any other sequence (its parameters up to the final byte)
			for c < 0x40 || c > 0x7e {
				if c, err = k.in.ReadByte(); err != nil {
					return key{}, err
				}
			}
		default:
			if r >= 0x20 {
				return key{r: r}, nil
			}
		}
	}
}

package renew

import (
	"strings"
	"unicode"
)

// windowSize is how much of the terminal's text the renewer keeps: the
// last 8 KiB, in memory only (design D2; Global constraint 3).
const windowSize = 8 << 10

// window is the last windowSize bytes of what Claude Code showed, with the
// terminal's control sequences removed. It is never logged, written or
// sent; the renewer only looks for a few fixed phrases in it.
type window struct {
	buf   []byte
	state int  // where in a control sequence the last read ended
	query bool // a CSI "6n" (where is the cursor?) seen in the current sequence
	param []byte
}

const (
	stText = iota
	stEsc
	stCSI
	stString    // OSC, DCS, APC, PM, SOS: up to BEL or ESC \
	stStringEsc // ESC inside such a string
)

// add takes the next bytes the program wrote and reports whether they
// asked where the cursor is (ESC [ 6 n), which the renewer answers as a
// terminal would.
func (w *window) add(b []byte) (cursorQuery bool) {
	for _, c := range b {
		switch w.state {
		case stText:
			switch c {
			case 0x1b:
				w.state = stEsc
			case '\r':
				// a lone CR moves to the line's start; CR LF is one line end
			case '\n', '\t':
				w.put(c)
			default:
				if c >= 0x20 && c != 0x7f {
					w.put(c)
				}
			}
		case stEsc:
			switch c {
			case '[':
				w.state, w.param = stCSI, w.param[:0]
			case ']', 'P', '_', '^', 'X':
				w.state = stString
			default:
				w.state = stText // a two-byte sequence (ESC 7, ESC =, …)
			}
		case stCSI:
			if c >= 0x40 && c <= 0x7e { // the final byte
				w.state = stText
				switch c {
				case 'n':
					if string(w.param) == "6" {
						cursorQuery = true
					}
				case 'C': // cursor forward: the gap between words
					w.put(' ')
				case 'H', 'f', 'd', 'E', 'F': // to another line (a pseudo console draws so)
					if n := len(w.buf); n > 0 && w.buf[n-1] != '\n' {
						w.put('\n')
					}
				}
				continue
			}
			if len(w.param) < 16 {
				w.param = append(w.param, c)
			}
		case stString:
			switch c {
			case 0x07:
				w.state = stText
			case 0x1b:
				w.state = stStringEsc
			}
		case stStringEsc:
			if c == '\\' {
				w.state = stText
			} else {
				w.state = stString
			}
		}
	}
	if n := len(w.buf); n > windowSize {
		w.buf = append(w.buf[:0], w.buf[n-windowSize:]...)
	}
	return cursorQuery
}

func (w *window) put(c byte) { w.buf = append(w.buf, c) }

// text is the kept text.
func (w *window) text() string { return string(w.buf) }

// reset forgets the text (after a key was sent, what was on screen before
// is no longer the question).
func (w *window) reset() {
	clear(w.buf)
	w.buf = w.buf[:0]
}

// stripANSI removes control sequences from s.
func stripANSI(s string) string {
	var w window
	w.add([]byte(s))
	return w.text()
}

// normalized is s in lower case without any white space, as CodexBar
// compares screen text.
func normalized(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// TrustKeys gives the keys to send for the folder-trust dialog on screen,
// and whether such a dialog is shown at all (pending). accepts: Claude Code
// runs in the renewer's own empty folder, the only one it may trust; else
// Esc refuses the dialog whatever is selected. When accepting, an arrow
// moves the "❯" marker toward "Yes, I trust this folder" and Enter follows
// once the marker is on it; no key while no marker of the same option
// list is seen, so Enter can never confirm another option.
//
// Ported from steipete/CodexBar (MIT) Sources/CodexBarCore/Providers/Claude/ClaudeCLISession.swift
// workspaceTrustKeys @ a26ca57. Differences: control sequences are
// removed first (CodexBar renders the screen), and the last option row is
// used, since the kept text may hold earlier drawings of the dialog.
func TrustKeys(screen string, accepts bool) (keys string, pending bool) {
	screen = stripANSI(screen)
	norm := normalized(screen)
	const option = "yes,itrustthisfolder"
	lines := strings.Split(screen, "\n")
	optionRow := -1
	for i, l := range lines {
		if strings.Contains(normalized(l), option) {
			optionRow = i
		}
	}
	if optionRow < 0 {
		switch {
		case strings.Contains(norm, "quicksafetycheck:"):
			if accepts {
				return "", true
			}
			return "\x1b", true
		case strings.Contains(norm, "doyoutrustthefilesinthisfolder?"):
			if accepts {
				return "y\r", true
			}
			return "\x1b", true
		case strings.Contains(norm, "readytocodehere?"):
			if accepts {
				return "\r", true
			}
			return "\x1b", true
		}
		return "", false
	}
	if !accepts {
		return "\x1b", true
	}
	// only a marker of the same option list counts; blank lines separate
	// it from the dialog's other text
	blank := func(i int) bool { return strings.TrimSpace(lines[i]) == "" }
	first, last := optionRow, optionRow
	for first > 0 && !blank(first-1) {
		first--
	}
	for last < len(lines)-1 && !blank(last+1) {
		last++
	}
	for i := first; i <= last; i++ {
		if strings.Contains(lines[i], "❯") {
			switch {
			case i == optionRow:
				return "\r", true
			case i < optionRow:
				return "\x1b[B", true
			default:
				return "\x1b[A", true
			}
		}
	}
	return "", true
}

// promptShown: Claude Code's input line ("> ", possibly inside the input
// box's border) is on screen.
func promptShown(screen string) bool {
	for _, l := range strings.Split(screen, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " \t│|"), ">") {
			return true
		}
	}
	return false
}

// loginShown: Claude Code asks for a sign-in (design D2: "/login",
// "Select login method", "Please run"). After /usage was typed, a bare
// "/login" is not counted: the command list Claude Code shows under a
// typed "/" names it.
func loginShown(screen string, usageSent bool) bool {
	n := normalized(screen)
	if strings.Contains(n, "selectloginmethod") || strings.Contains(n, "pleaserun") {
		return true
	}
	return !usageSent && strings.Contains(n, "/login")
}

// otherDialog: a first-start screen the renewer must not answer (design
// D2: no key to the theme choice either).
func otherDialog(screen string) bool {
	return strings.Contains(normalized(screen), "choosethetextstyle")
}

package sharedread

import "sync"

// Opened is one open as SetOpenTrace sees it.
type Opened struct {
	Path string
	// Write: the file was opened with any write access. Never true: the
	// one open in this package asks for reading only; tests pin that
	// every sign-in open goes through here.
	Write bool
}

var (
	traceMu   sync.Mutex
	openTrace func(Opened)
)

// SetOpenTrace has fn told of every open this package makes until restore
// is called. For tests only (the agent never sets it): they show that a
// caller's sign-in opens are all read-only.
func SetOpenTrace(fn func(Opened)) (restore func()) {
	traceMu.Lock()
	prev := openTrace
	openTrace = fn
	traceMu.Unlock()
	return func() {
		traceMu.Lock()
		openTrace = prev
		traceMu.Unlock()
	}
}

func traceOpen(path string, write bool) {
	traceMu.Lock()
	fn := openTrace
	traceMu.Unlock()
	if fn != nil {
		fn(Opened{Path: path, Write: write})
	}
}

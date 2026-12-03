package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/config"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/paths"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/sync/engine"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/sync/protocol"
)

// events are the events of the schema 2 requests the server got, "" for none.
func (fs *fakeServer) events() []string {
	var out []string
	for _, r := range fs.v2requests() {
		e := ""
		if r.Event != nil {
			e = *r.Event
		}
		out = append(out, e)
	}
	return out
}

func countOf(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

// D4: Quit ends with one sync that says "stopping", the last one.
func TestStoppingSentOnQuit(t *testing.T) {
	fs := newFakeServer(t)
	te := trayEnv(t, fs)
	cancel, code := te.mainAsync("run")
	defer cancel()
	h := te.helpers.ready()
	fs.waitFor(t, 5*time.Second, func(r []protocol.Request) bool { return len(r) >= 1 })
	h.click("quit")
	eq(t, waitCode(t, code), 0)
	ev := fs.events()
	eq(t, countOf(ev, protocol.EventStopping), 1)
	eq(t, ev[len(ev)-1], protocol.EventStopping)
	last := fs.v2requests()[len(ev)-1]
	eq(t, len(last.Providers), 2) // the usual blocks
}

// D4: SIGTERM (logout, shutdown, service stop) does the same; a server that
// does not answer holds the end up by 2 s at most.
func TestStoppingSentOnSIGTERM(t *testing.T) {
	fs := newFakeServer(t)
	te := trayEnv(t, fs)
	te.GOOS = "linux" // no XDG_* variables: headless
	cancel, code := te.mainAsync("run")
	fs.waitFor(t, 5*time.Second, func(r []protocol.Request) bool { return len(r) >= 1 })
	start := time.Now()
	cancel()
	eq(t, waitCode(t, code), 0)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stopping took %v", d)
	}
	ev := fs.events()
	eq(t, countOf(ev, protocol.EventStopping), 1)
	eq(t, ev[len(ev)-1], protocol.EventStopping)

	hang := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-hang }))
	defer func() { close(hang); silent.Close() }()
	te = trayEnv(t, fs)
	te.GOOS = "linux" // no XDG_* variables: headless
	must(t, config.Save(te.Dirs.File(paths.ConfigFile), mustParse(t, `{"server_urls":["`+silent.URL+`"],"ingest_key":"test-ingest-key-0123456789"}`)))
	te.Syncer = func(cfg config.Config, ua string) engine.Syncer {
		return onlyTo{base: silent.URL, next: protocol.NewClient(cfg.IngestKey, ua, nil)}
	}
	cancel, code = te.mainAsync("run")
	time.Sleep(300 * time.Millisecond) // the first sync hangs
	start = time.Now()
	cancel()
	eq(t, waitCode(t, code), 0)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("run took %v to end with a silent server", d)
	}
}

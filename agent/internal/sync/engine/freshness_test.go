package engine

import (
	"bytes"
	"context"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/config"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/sync/backlog"
	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/sync/protocol"
)

const ms = "2006-01-02T15:04:05.000Z"

// syncLog is a goroutine-safe log buffer.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncLog) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncLog) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (r *rig) logTo() *syncLog {
	l := &syncLog{}
	r.e.d.Log = log.New(l, "", 0)
	return l
}

// claudeReply is a schema 2 answer with one Claude block, sent with the
// server's clock skew ahead of the fake clock.
func (r *rig) claudeReply(skew time.Duration, b protocol.ProviderReply) protocol.ResponseV2 {
	b.Provider = "claude"
	if b.Role == "" {
		b.Role = "standby"
	}
	b.Peers = protocol.PeersV2{Devices: 1, PCs: 1}
	return protocol.ResponseV2{Providers: []protocol.ProviderReply{b}, NextSyncSeconds: 60,
		ServerTime: r.clk.Now().Add(skew).UTC().Format(ms)}
}

// D8: the offset is measured from server_time; past 2 min it is logged
// once, sent as client.clock_offset_ms (server − PC) and shown in status.
func TestOffsetFromServerTime(t *testing.T) {
	r := newRig(t, nil)
	lg := r.logTo()
	r.syncer.fn2 = func(int, string, protocol.RequestV2) (protocol.ResponseV2, error) {
		return r.claudeReply(9*time.Hour, protocol.ProviderReply{}), nil
	}
	for i := 0; i < 5; i++ {
		r.step()
	}
	d, ok := r.e.Offset().Get()
	if !ok || d != 9*time.Hour {
		t.Fatalf("offset %v %v", d, ok)
	}
	eq(t, r.snap().ClockOffsetMS, int64(32_400_000))
	reqs := r.syncer.calls
	eq(t, reqs[0].v2.Client.ClockOffsetMS, (*int64)(nil)) // nothing known before the first answer
	eq(t, *reqs[1].v2.Client.ClockOffsetMS, int64(32_400_000))
	const line = "clock: this PC's clock is 9h 0m behind the server; times are shown by the server's clock"
	if n := strings.Count(lg.String(), line); n != 1 {
		t.Fatalf("%d times in log:\n%s", n, lg.String())
	}

	// a PC ahead of the server
	r = newRig(t, nil)
	lg = r.logTo()
	r.syncer.fn2 = func(int, string, protocol.RequestV2) (protocol.ResponseV2, error) {
		return r.claudeReply(-(2*time.Hour + 5*time.Minute), protocol.ProviderReply{}), nil
	}
	r.step()
	r.step()
	eq(t, *r.syncer.calls[1].v2.Client.ClockOffsetMS, int64(-7_500_000))
	if !strings.Contains(lg.String(), "clock: this PC's clock is 2h 5m ahead of the server; times are shown by the server's clock") {
		t.Fatal(lg.String())
	}

	// within 2 min: nothing sent, nothing logged; no server_time: no sample
	r = newRig(t, nil)
	lg = r.logTo()
	r.syncer.fn2 = func(n int, _ string, _ protocol.RequestV2) (protocol.ResponseV2, error) {
		x := r.claudeReply(90*time.Second, protocol.ProviderReply{})
		if n >= 2 {
			x.ServerTime = ""
		}
		return x, nil
	}
	for i := 0; i < 4; i++ {
		r.step()
	}
	for _, c := range r.syncer.calls {
		eq(t, c.v2.Client.ClockOffsetMS, (*int64)(nil))
	}
	eq(t, r.snap().ClockOffsetMS, int64(90_000))
	if strings.Contains(lg.String(), "clock:") {
		t.Fatal(lg.String())
	}
	if d, _ := r.e.Offset().Get(); d != 90*time.Second {
		t.Fatalf("offset %v", d)
	}
}

// PR-10: "is this PC's own fetch newer than the server's latest" is decided
// in server time: effective_at against the own fetch time moved by the
// offset at fetch time.
func TestNewerUsesServerClock(t *testing.T) {
	other := strings.NewReplacer(`"utilization":5,`, `"utilization":77,`, `"percent":5,`, `"percent":77,`).Replace(usageBody)
	for _, c := range []struct {
		name      string
		effective time.Duration // the server's latest, from the own fetch (server time)
		want      float64
	}{{"server's older", -time.Minute, 5}, {"server's newer", time.Minute, 77}} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, nil)
			r.clk.Set(time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC))
			var own time.Time
			r.syncer.fn2 = func(n int, _ string, _ protocol.RequestV2) (protocol.ResponseV2, error) {
				if n == 0 {
					return r.claudeReply(9*time.Hour, protocol.ProviderReply{Role: "poller", FetchNow: true}), nil
				}
				own = r.fetcher.at[0]
				at := own.Add(9 * time.Hour).Add(c.effective).UTC().Format(ms)
				// another PC's sample with a right clock: by fetched_at alone
				// (18:59 or 19:01 against this PC's 10:00) it would always win
				return r.claudeReply(9*time.Hour, protocol.ProviderReply{Role: "poller",
					Latest: &protocol.LatestV2{FetchedAt: at, EffectiveAt: &at, Usage: []byte(other)}}), nil
			}
			r.step()
			eq(t, r.fetcher.calls, 1)
			eq(t, *weekly(r.snap()), c.want)
			if c.want == 5 {
				eq(t, r.cl().LatestEffectiveAt, own.Add(9*time.Hour).UTC())
			} else {
				eq(t, r.cl().LatestEffectiveAt, own.Add(9*time.Hour+time.Minute).UTC())
			}
		})
	}
	// without effective_at the server's fetched_at is compared
	r := newRig(t, nil)
	r.syncer.fn2 = func(n int, _ string, _ protocol.RequestV2) (protocol.ResponseV2, error) {
		if n == 0 {
			return r.claudeReply(9*time.Hour, protocol.ProviderReply{Role: "poller", FetchNow: true}), nil
		}
		at := r.fetcher.at[0].Add(9*time.Hour - time.Minute).UTC().Format(ms)
		return r.claudeReply(9*time.Hour, protocol.ProviderReply{Role: "poller",
			Latest: &protocol.LatestV2{FetchedAt: at, Usage: []byte(other)}}), nil
	}
	r.step()
	eq(t, *weekly(r.snap()), 5.0)
}

// D1: fetch_excluded is kept in state.json; such a lane never fetches on
// its own, not after a restart, not in stand-alone mode.
func TestFetchExcludedPersistsAndBlocksStandalone(t *testing.T) {
	r := newRig(t, nil)
	r.syncer.fn2 = func(int, string, protocol.RequestV2) (protocol.ResponseV2, error) {
		return r.claudeReply(0, protocol.ProviderReply{FetchState: "stopped", FetchExcluded: true}), nil
	}
	r.step()
	eq(t, r.cl().FetchExcluded, true)
	eq(t, config.LoadState(r.dir+"/state.json").FetchExcluded, map[string]bool{"claude": true})

	r.e = r.build() // restart
	r.syncer.fn2 = func(int, string, protocol.RequestV2) (protocol.ResponseV2, error) {
		return protocol.ResponseV2{}, errDown
	}
	for i := 0; i < 3; i++ {
		r.step()
	}
	eq(t, r.snap().Mode, ModeStandalone)
	start := r.clk.Now()
	for r.clk.Now().Sub(start) < 2*time.Hour {
		r.step()
	}
	eq(t, r.fetcher.calls, 0)
	eq(t, r.cl().FetchExcluded, true)

	// a server that no longer excludes this PC clears it
	r.syncer.fn2 = func(int, string, protocol.RequestV2) (protocol.ResponseV2, error) {
		return r.claudeReply(0, protocol.ProviderReply{FetchState: "ok"}), nil
	}
	r.step()
	eq(t, r.cl().FetchExcluded, false)
	eq(t, len(config.LoadState(r.dir+"/state.json").FetchExcluded), 0)
}

func TestFetchStateCarriedToStatus(t *testing.T) {
	r := newRig(t, nil)
	state := "stopped"
	r.syncer.fn2 = func(int, string, protocol.RequestV2) (protocol.ResponseV2, error) {
		return r.claudeReply(0, protocol.ProviderReply{FetchState: state}), nil
	}
	r.step()
	eq(t, r.cl().FetchState, "stopped")
	state = "ok"
	r.step()
	eq(t, r.cl().FetchState, "ok")
	state = "" // an older server
	r.step()
	eq(t, r.cl().FetchState, "")
}

// D4: Stopping sends one sync with event "stopping" and the usual blocks;
// results it carried are delivered; a server that does not answer costs
// 2 s at most.
func TestStoppingRequest(t *testing.T) {
	r := newRig(t, always(resp("standby", false, 60), nil))
	r.step()
	must(t, r.backlog.Add(backlog.Item{Provider: "claude", AccountKey: "acc-1", FetchedAt: protocol.Time{Time: t0}, HTTPStatus: 200}))
	n := len(r.syncer.calls)
	r.e.Stopping(context.Background())
	eq(t, len(r.syncer.calls), n+1)
	req := r.syncer.calls[n].v2
	eq(t, *req.Event, protocol.EventStopping)
	eq(t, len(req.Providers), 1)
	eq(t, req.Providers[0].Provider, "claude")
	eq(t, len(req.Providers[0].Results), 1)
	eq(t, r.backlog.Len(), 0)

	hang := &hangSyncer{}
	r.e.d.Syncer = hang
	start := time.Now()
	r.e.Stopping(context.Background())
	if d := time.Since(start); d > 2500*time.Millisecond || d < 1900*time.Millisecond {
		t.Fatalf("Stopping took %v", d)
	}
	eq(t, hang.n > 0, true)
}

// hangSyncer never answers until its context ends.
type hangSyncer struct{ n int }

func (h *hangSyncer) Sync(ctx context.Context, _ string, _ protocol.Request) (protocol.Response, error) {
	<-ctx.Done()
	return protocol.Response{}, ctx.Err()
}

func (h *hangSyncer) SyncV2(ctx context.Context, _ string, _ protocol.RequestV2) (protocol.ResponseV2, error) {
	h.n++
	<-ctx.Done()
	return protocol.ResponseV2{}, ctx.Err()
}

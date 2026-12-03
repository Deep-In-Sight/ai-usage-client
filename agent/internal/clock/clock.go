// Package clock abstracts time so the agent's timing rules can be tested
// with a fake clock.
package clock

import (
	"slices"
	"sync"
	"time"
)

// Clock is the time source used by the agent.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Real is the wall clock.
type Real struct{}

func (Real) Now() time.Time                         { return time.Now() }
func (Real) After(d time.Duration) <-chan time.Time { return time.After(d) }

type waiter struct {
	at time.Time
	ch chan time.Time
}

// Fake is a manually advanced clock. Channels returned by After fire when
// the fake time reaches their deadline.
type Fake struct {
	mu      sync.Mutex
	now     time.Time
	waiters []waiter
}

// NewFake returns a fake clock set to t.
func NewFake(t time.Time) *Fake { return &Fake{now: t} }

func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *Fake) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan time.Time, 1)
	at := f.now.Add(d)
	if d <= 0 {
		ch <- f.now
		return ch
	}
	f.waiters = append(f.waiters, waiter{at: at, ch: ch})
	return ch
}

// Advance moves the fake time forward by d.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	t := f.now.Add(d)
	f.mu.Unlock()
	f.Set(t)
}

// Next is the earliest deadline still waited for (false: none), so a test
// can step the time from one timer to the next.
func (f *Fake) Next() (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var next time.Time
	for _, w := range f.waiters {
		if next.IsZero() || w.at.Before(next) {
			next = w.at
		}
	}
	return next, !next.IsZero()
}

// Waiting reports whether something waits until exactly at (a test can
// tell a new timer from older ones).
func (f *Fake) Waiting(at time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.waiters {
		if w.at.Equal(at) {
			return true
		}
	}
	return false
}

// Set moves the fake time to t and fires every waiter that is due.
func (f *Fake) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = t
	kept := f.waiters[:0]
	for _, w := range f.waiters {
		if !w.at.After(t) {
			w.ch <- t
			continue
		}
		kept = append(kept, w)
	}
	f.waiters = kept
}

// offsetSamples is how many recent samples Offset keeps (PR-10).
const offsetSamples = 5

// Offset is the server's clock minus this PC's, measured at each sync
// (design D8): the median of the last 5 samples, so one slow round trip or
// one odd answer does not move it. Safe from any goroutine.
type Offset struct {
	mu      sync.Mutex
	samples []time.Duration // oldest first
}

// Observe adds a sample: a request sent at sent and answered at received
// (both by this PC's clock), with the server's clock at server.
func (o *Offset) Observe(sent, received, server time.Time) {
	mid := sent.Add(received.Sub(sent) / 2)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.samples = append(o.samples, server.Sub(mid))
	if n := len(o.samples); n > offsetSamples {
		o.samples = append([]time.Duration(nil), o.samples[n-offsetSamples:]...)
	}
}

// Get is the median of the kept samples (with an even count, the middle
// of the two in the middle); false when there is none yet.
func (o *Offset) Get() (time.Duration, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(o.samples)
	if n == 0 {
		return 0, false
	}
	s := slices.Clone(o.samples)
	slices.Sort(s)
	if n%2 == 1 {
		return s[n/2], true
	}
	return s[n/2-1] + (s[n/2]-s[n/2-1])/2, true
}

// Now is local moved to the server's clock (local itself while no sample
// is known).
func (o *Offset) Now(local time.Time) time.Time {
	d, _ := o.Get()
	return local.Add(d)
}

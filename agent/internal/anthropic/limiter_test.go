package anthropic

import (
	"testing"
	"time"
)

var base = time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

func TestLimiter(t *testing.T) {
	var l Limiter
	eq(t, l.Allowed(base), true) // nothing recorded yet
	l.Record(Result{FetchedAt: base, HTTPStatus: 200})
	eq(t, l.Allowed(base.Add(59*time.Second)), false)
	eq(t, l.Allowed(base.Add(60*time.Second)), true)

	t1 := base.Add(2 * time.Minute)
	l.Record(Result{FetchedAt: t1, HTTPStatus: 429})
	t2 := t1.Add(300 * time.Second)
	eq(t, l.Allowed(t2.Add(-time.Second)), false)
	l.Record(Result{FetchedAt: t2, HTTPStatus: 429})
	eq(t, l.Allowed(t2.Add(599*time.Second)), false)
	eq(t, l.Allowed(t2.Add(600*time.Second)), true)
	eq(t, l.NextAllowed(), t2.Add(600*time.Second))

	t3 := t2.Add(700 * time.Second)
	l.Record(Result{FetchedAt: t3, HTTPStatus: 200}) // a success resets the level
	t4 := t3.Add(time.Minute)
	l.Record(Result{FetchedAt: t4, HTTPStatus: 429})
	eq(t, l.NextAllowed(), t4.Add(300*time.Second))

	t5 := t4.Add(3 * time.Minute)
	l.Record(Result{FetchedAt: t5, HTTPStatus: 0}) // any other result: 60 s
	eq(t, l.NextAllowed(), t5.Add(MinGap))
}

func TestLimiterHourlyCap(t *testing.T) {
	var l Limiter
	at := base
	for i := 0; i < HourlyCap; i++ {
		if !l.Allowed(at) {
			t.Fatalf("attempt %d refused", i)
		}
		l.Record(Result{FetchedAt: at, HTTPStatus: 200})
		at = at.Add(MinGap)
	}
	// 15 attempts in 14 minutes: the 16th waits until the first is an hour old
	eq(t, l.Allowed(at), false)
	eq(t, l.Allowed(base.Add(time.Hour-time.Second)), false)
	eq(t, l.NextAllowed(), base.Add(time.Hour))
	eq(t, l.Allowed(base.Add(time.Hour)), true)
	// any rolling hour holds at most 15
	l.Record(Result{FetchedAt: base.Add(time.Hour), HTTPStatus: 200})
	eq(t, l.Allowed(base.Add(time.Hour+MinGap)), true) // the second one aged out too
	eq(t, l.Allowed(base.Add(time.Hour+MinGap-time.Second)), false)
}

func TestLimiterSnapshotRestore(t *testing.T) {
	var l Limiter
	at := base
	for i := 0; i < HourlyCap; i++ {
		l.Record(Result{FetchedAt: at, HTTPStatus: 429})
		at = at.Add(time.Hour)
	}
	s := l.Snapshot()
	if len(s.Attempts) > HourlyCap {
		t.Fatalf("%d attempts kept", len(s.Attempts))
	}
	var r Limiter
	r.Restore(s)
	eq(t, r.NextAllowed(), l.NextAllowed())
	eq(t, r.Allowed(at), l.Allowed(at))
	// the 429 level survives too
	r.Record(Result{FetchedAt: at.Add(time.Hour), HTTPStatus: 429})
	eq(t, r.NextAllowed(), at.Add(time.Hour+ladderMax))
}

func TestLimiterClockSetBack(t *testing.T) {
	var l Limiter
	l.Record(Result{FetchedAt: base, HTTPStatus: 429})
	l.Record(Result{FetchedAt: base.Add(3 * time.Minute), HTTPStatus: 429})
	// the wall clock goes back a day: the wait is never longer than the
	// wait that was set (here the second step, 600 s) from now, and old
	// attempts do not block for a day
	back := base.Add(-24 * time.Hour)
	eq(t, l.Allowed(back), false)
	eq(t, l.Allowed(back.Add(599*time.Second)), false)
	eq(t, l.Allowed(back.Add(600*time.Second)), true)
}

func TestLimiterClockSetBackWithFullBudget(t *testing.T) {
	var l Limiter
	at := base
	for i := 0; i < HourlyCap; i++ {
		l.Record(Result{FetchedAt: at, HTTPStatus: 200})
		at = at.Add(MinGap)
	}
	// the wall clock goes back a day with the hourly budget used up: the
	// budget blocks for at most an hour from now, not for the day
	back := base.Add(-24 * time.Hour)
	eq(t, l.Allowed(back), false)
	eq(t, l.Allowed(back.Add(time.Hour)), true)
}

// Design D4: min(24 h, max(300 s × 2^(n−1) up to 3600 s, Retry-After)).
func TestBackoffLadder(t *testing.T) {
	for n, want := range []int{0, 300, 600, 1200, 2400, 3600, 3600} {
		eq(t, Backoff(n, 0), time.Duration(want)*time.Second)
	}
	eq(t, Backoff(60, 0), 3600*time.Second)
	eq(t, Backoff(1, 7200*time.Second), 7200*time.Second)
	eq(t, Backoff(4, 1000*time.Second), 2400*time.Second) // the step when Retry-After is shorter
	eq(t, Backoff(1, 200_000*time.Second), 86_400*time.Second)

	// the limiter walks the same ladder, and a restart goes on from where it was
	var l Limiter
	at := base
	for _, want := range []int{300, 600, 1200} {
		l.Record(Result{FetchedAt: at, HTTPStatus: 429})
		eq(t, l.NextAllowed(), at.Add(time.Duration(want)*time.Second))
		at = l.NextAllowed()
	}
	var r Limiter
	r.Restore(l.Snapshot())
	r.Record(Result{FetchedAt: at, HTTPStatus: 429})
	eq(t, r.NextAllowed(), at.Add(2400*time.Second))
	at = r.NextAllowed()
	r.Record(Result{FetchedAt: at, HTTPStatus: 429, RetryAfter: 7200 * time.Second})
	eq(t, r.NextAllowed(), at.Add(7200*time.Second))
	// a long Retry-After survives a restart and is not cut short
	var r2 Limiter
	r2.Restore(r.Snapshot())
	eq(t, r2.Allowed(at.Add(7199*time.Second)), false)
	eq(t, r2.Allowed(at.Add(7200*time.Second)), true)
	r2.Record(Result{FetchedAt: at.Add(7200 * time.Second), HTTPStatus: 200})
	eq(t, r2.NextAllowed(), at.Add(7200*time.Second+MinGap)) // a success starts the ladder again
}

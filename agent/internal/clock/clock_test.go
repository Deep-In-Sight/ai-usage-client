package clock

import (
	"testing"
	"time"
)

func TestFakeAfterFiresOnAdvance(t *testing.T) {
	f := NewFake(time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC))
	ch := f.After(60 * time.Second)
	f.Advance(59 * time.Second)
	select {
	case <-ch:
		t.Fatal("fired early")
	default:
	}
	f.Advance(time.Second)
	select {
	case <-ch:
	default:
		t.Fatal("did not fire")
	}
}

func TestFakeSetAndZeroAfter(t *testing.T) {
	t0 := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	f := NewFake(t0)
	select {
	case <-f.After(0):
	default:
		t.Fatal("After(0) should fire at once")
	}
	ch := f.After(time.Hour)
	f.Set(t0.Add(2 * time.Hour))
	select {
	case <-ch:
	default:
		t.Fatal("Set past the deadline did not fire")
	}
	if !f.Now().Equal(t0.Add(2 * time.Hour)) {
		t.Fatalf("Now = %v", f.Now())
	}
}

func TestFakeNextIsTheEarliestWaiter(t *testing.T) {
	t0 := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	f := NewFake(t0)
	if _, ok := f.Next(); ok {
		t.Fatal("a waiter without any After")
	}
	f.After(time.Hour)
	f.After(time.Minute)
	if n, ok := f.Next(); !ok || !n.Equal(t0.Add(time.Minute)) {
		t.Fatalf("Next = %v %v", n, ok)
	}
	f.Advance(time.Minute)
	if n, ok := f.Next(); !ok || !n.Equal(t0.Add(time.Hour)) {
		t.Fatalf("Next after the first fired = %v %v", n, ok)
	}
}

func TestFakeWaitingAtAnInstant(t *testing.T) {
	t0 := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	f := NewFake(t0)
	f.After(time.Minute)
	f.After(time.Hour)
	if !f.Waiting(t0.Add(time.Hour)) || !f.Waiting(t0.Add(time.Minute)) || f.Waiting(t0.Add(30*time.Second)) {
		t.Fatal("Waiting does not see the waits")
	}
	f.Advance(time.Minute)
	if f.Waiting(t0.Add(time.Minute)) {
		t.Fatal("a fired wait is still waiting")
	}
}

// PR-10: the offset is the median of the last 5 samples, each the server's
// time minus the middle of the request's round trip.
func TestOffsetMedian(t *testing.T) {
	var o Offset
	if _, ok := o.Get(); ok {
		t.Fatal("an offset without samples")
	}
	pc := time.Date(2026, 1, 5, 1, 0, 0, 0, time.UTC)
	nine := 9 * time.Hour
	// round trips of 0.2 to 3 s; the server answers 9 h ahead of the PC
	for i, rtt := range []time.Duration{200 * time.Millisecond, 3 * time.Second, 400 * time.Millisecond, time.Second, 600 * time.Millisecond} {
		sent := pc.Add(time.Duration(i) * time.Minute)
		o.Observe(sent, sent.Add(rtt), sent.Add(rtt/2).Add(nine))
	}
	d, ok := o.Get()
	if !ok || d != nine {
		t.Fatalf("offset %v %v", d, ok)
	}
	// one wild sample does not move the median
	o.Observe(pc, pc.Add(time.Second), pc.Add(-48*time.Hour))
	d, _ = o.Get()
	if d != nine {
		t.Fatalf("after one wild sample %v", d)
	}
	// only the last 5 count: five samples of +1 m replace the rest
	for i := 0; i < 5; i++ {
		o.Observe(pc, pc, pc.Add(time.Minute))
	}
	d, _ = o.Get()
	if d != time.Minute {
		t.Fatalf("after five new samples %v", d)
	}
	local := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	if got := o.Now(local); !got.Equal(local.Add(time.Minute)) {
		t.Fatalf("Now %v", got)
	}
}

func TestOffsetNowWithoutSamples(t *testing.T) {
	var o Offset
	local := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	if got := o.Now(local); !got.Equal(local) {
		t.Fatalf("Now %v", got)
	}
	// two samples: the middle of the two
	o.Observe(local, local, local.Add(2*time.Second))
	o.Observe(local, local, local.Add(4*time.Second))
	if d, _ := o.Get(); d != 3*time.Second {
		t.Fatalf("two samples %v", d)
	}
}

package renew

import (
	"testing"
	"time"
)

func TestScheduleGaps(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	var s Schedule
	if due, why := s.Due(t0, "a"); !due || why != "" {
		t.Fatalf("first attempt: %v %s", due, why)
	}
	now := t0
	for i, gap := range []time.Duration{5, 10, 20, 40, 60, 60} {
		s.Record(Outcome{Problem: NoChange}, now, "a")
		gap *= time.Minute
		if due, why := s.Due(now.Add(gap-time.Second), "a"); due || why != CoolingOff {
			t.Fatalf("failure %d: due %v (%s) before %v", i+1, due, why, gap)
		}
		if due, _ := s.Due(now.Add(gap), "a"); !due {
			t.Fatalf("failure %d: not due after %v", i+1, gap)
		}
		now = now.Add(gap)
	}
	s.Record(Outcome{Problem: StartFailed}, now, "a")
	if due, _ := s.Due(now.Add(time.Hour-time.Second), "a"); due {
		t.Fatal("start_failed does not rest like a failure")
	}
	now = now.Add(time.Hour)
	s.Record(Outcome{OK: true}, now, "b")
	if s.Failures != 0 || !s.LastOK.Equal(now) {
		t.Fatalf("success did not reset: %+v", s)
	}
	if due, why := s.Due(now.Add(MinGap-time.Second), "b"); due || why != CoolingOff {
		t.Fatal("5 minutes after a success")
	}
	if due, _ := s.Due(now.Add(MinGap), "b"); !due {
		t.Fatal("not due 5 minutes after a success")
	}
	// sign-in needed: held while the stamp is the same, whatever the time
	s.Record(Outcome{Problem: SignInNeeded}, now, "c")
	if s.HoldStamp != "c" {
		t.Fatalf("hold %q", s.HoldStamp)
	}
	if due, why := s.Due(now.Add(24*time.Hour), "c"); due || why != SignInNeeded {
		t.Fatalf("held sign-in: %v %s", due, why)
	}
	if due, _ := s.Due(now.Add(MinGap), "d"); !due {
		t.Fatal("a new stamp does not clear the hold")
	}
	s.Record(Outcome{OK: true}, now.Add(MinGap), "d")
	if s.HoldStamp != "" {
		t.Fatal("hold kept after a success")
	}
	// what never started Claude Code is no attempt
	before := s
	for _, p := range []string{NoCLI, ScriptCLI, NoRefreshToken, Keychain, CoolingOff} {
		s.Record(Outcome{Problem: p}, now.Add(time.Hour), "d")
	}
	if s != before {
		t.Fatalf("no attempt changed the schedule: %+v", s)
	}
}

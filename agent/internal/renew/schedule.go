package renew

import "time"

// Schedule is when the next renewal may run (design D2, failures and rests),
// kept per lane in the agent's state so that a restart does not shorten a
// rest. Only runs of Claude Code count as attempts; a finding that stops
// before one (no_cli, script_cli, no_refresh_token, keychain) changes
// nothing here.
type Schedule struct {
	LastAttempt time.Time
	Failures    int    // failed runs in a row (no_change, start_failed)
	HoldStamp   string // creds.Stamp.Key of the sign-in that showed a login screen
	LastOK      time.Time
}

// Due says whether a renewal may run now for the sign-in whose stamp key
// is stamp; when not, why: SignInNeeded while the sign-in that asked for
// a login has not changed, CoolingOff while the rest after the last
// attempt lasts.
func (s Schedule) Due(now time.Time, stamp string) (bool, string) {
	if s.HoldStamp != "" && s.HoldStamp == stamp {
		return false, SignInNeeded
	}
	if !s.LastAttempt.IsZero() && now.Before(s.LastAttempt.Add(s.gap())) {
		return false, CoolingOff
	}
	return true, ""
}

// gap is the rest after the last attempt: MinGap after a success (or a
// login screen), and after failures MinGap doubled per failure in a row
// beyond the first, at most MaxGap (5, 10, 20, 40, 60, 60 … minutes).
func (s Schedule) gap() time.Duration {
	g := MinGap
	for i := 1; i < s.Failures && g < MaxGap; i++ {
		g *= 2
	}
	return min(g, MaxGap)
}

// Record notes the outcome of a renewal at now, for the sign-in whose
// stamp key (before the run) is stamp.
func (s *Schedule) Record(o Outcome, now time.Time, stamp string) {
	switch {
	case o.OK:
		*s = Schedule{LastAttempt: now, LastOK: now}
	case o.Problem == SignInNeeded:
		s.LastAttempt, s.HoldStamp = now, stamp
	case o.Problem == NoChange || o.Problem == StartFailed:
		s.LastAttempt = now
		s.Failures++
		s.HoldStamp = ""
	}
}

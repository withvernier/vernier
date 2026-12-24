package observability

import "time"

func (g waveGate) decisionGateWait(cutoff time.Time) waveInterval {
	end := cutoff
	for _, boundary := range []time.Time{g.Resolved, g.Superseded, g.ClosedAt} {
		if !boundary.IsZero() && boundary.Before(end) {
			end = boundary
		}
	}
	start := g.Opened
	if g.Actionable.After(start) {
		start = g.Actionable
	}
	return waveInterval{start, end}
}

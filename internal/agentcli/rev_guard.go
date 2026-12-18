package agentcli

// checkTaskRev validates a caller-supplied revision against the target task's
// per-task updated_rev, matching the server-side CAS contract. When updated_rev
// is absent (0), it falls back to strict global revision equality.
func checkTaskRev(s state, t task, passedRev int64) error {
	if passedRev < 1 || passedRev > s.Data.Rev {
		return stale
	}
	if t.UpdatedRev > 0 {
		if passedRev < t.UpdatedRev {
			return stale
		}
		return nil
	}
	if passedRev != s.Data.Rev {
		return stale
	}
	return nil
}

// effectiveWriteRev returns the snapshot revision baseline used to compute the
// next rev reported by write commands after a per-task mutation succeeds.
func effectiveWriteRev(s state, passedRev int64) int64 {
	if s.Data.Rev > passedRev {
		return s.Data.Rev
	}
	return passedRev
}

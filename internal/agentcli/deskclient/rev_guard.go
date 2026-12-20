package deskclient

// CheckTaskRev validates a caller-supplied revision against the target task's
// per-task updated_rev, matching the server-side CAS contract. When updated_rev
// is absent (0), it falls back to strict global revision equality.
func CheckTaskRev(s State, t Task, passedRev int64) error {
	if passedRev < 1 || passedRev > s.Data.Rev {
		return ErrStale
	}
	if t.UpdatedRev > 0 {
		if passedRev < t.UpdatedRev {
			return ErrStale
		}
		return nil
	}
	if passedRev != s.Data.Rev {
		return ErrStale
	}
	return nil
}

// EffectiveWriteRev returns the snapshot revision baseline used to compute the
// next rev reported by write commands after a per-task mutation succeeds.
func EffectiveWriteRev(s State, passedRev int64) int64 {
	if s.Data.Rev > passedRev {
		return s.Data.Rev
	}
	return passedRev
}

// Desk knows whether only sibling parts have changed. Forward a bounded
// revision together with the plan pin, keeping strict CAS on legacy snapshots.
func CheckPartRev(s State, t Task, rev int64) error {
	if t.UpdatedRev > 0 && t.Plan > 0 && len(t.Parts) > 1 && rev >= 1 && rev <= s.Data.Rev {
		return nil
	}
	return CheckTaskRev(s, t, rev)
}

// Older Desk versions omitted the revision from successful writes.
func CommittedRev(returned, snapshot int64) int64 {
	if returned > 0 {
		return returned
	}
	return snapshot + 1
}

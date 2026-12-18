package desk

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

func inputSetDigest(snaps []inputSnapshot) string {
	canon := make([]canonicalInput, len(snaps))
	for i, s := range snaps {
		canon[i] = canonicalInput{
			TaskID:       s.TaskID,
			Part:         s.Part,
			RequestID:    s.RequestID,
			CriterionRev: s.CriterionRev,
			ArtifactRef:  s.ArtifactRef,
			ContractSHA:  s.ContractSHA,
		}
	}
	slices.SortFunc(canon, func(a, b canonicalInput) int {
		if a.TaskID != b.TaskID {
			return strings.Compare(a.TaskID, b.TaskID)
		}
		return strings.Compare(a.Part, b.Part)
	})
	raw, _ := json.Marshal(canon)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// ShouldCutoffRecheck implements Build Systems à la Carte Early Cutoff for upstream
// dependencies: when prev and curr cover the exact same (TaskID, Part) set, at least one
// upstream received a new RequestID or ArtifactRef, CriterionRev is unchanged, and every
// changed upstream has identical non-empty ContractSHA in prev and curr, downstream recheck
// can be skipped and the labels of unchanged-contract upstreams (e.g. "VRN-42:R1") are returned.
func ShouldCutoffRecheck(prev, curr []inputSnapshot) (bool, []string) {
	if len(prev) == 0 || len(curr) == 0 || len(prev) != len(curr) {
		return false, nil
	}
	type inputKey struct {
		TaskID string
		Part   string
	}
	prevMap := make(map[inputKey]inputSnapshot, len(prev))
	for _, p := range prev {
		k := inputKey{TaskID: p.TaskID, Part: p.Part}
		if _, dup := prevMap[k]; dup {
			return false, nil
		}
		prevMap[k] = p
	}
	currMap := make(map[inputKey]inputSnapshot, len(curr))
	for _, c := range curr {
		k := inputKey{TaskID: c.TaskID, Part: c.Part}
		if _, dup := currMap[k]; dup {
			return false, nil
		}
		currMap[k] = c
	}
	if len(prevMap) != len(currMap) {
		return false, nil
	}

	var unchanged []string
	anyChanged := false
	for k, c := range currMap {
		p, ok := prevMap[k]
		if !ok {
			return false, nil
		}
		if c.CriterionRev != p.CriterionRev {
			return false, nil
		}
		prevSHA := strings.TrimSpace(p.ContractSHA)
		currSHA := strings.TrimSpace(c.ContractSHA)
		if c.RequestID == p.RequestID && c.ArtifactRef == p.ArtifactRef {
			if prevSHA != currSHA {
				return false, nil
			}
			continue
		}
		anyChanged = true
		if prevSHA == "" || currSHA == "" || prevSHA != currSHA {
			return false, nil
		}
		taskLabel := strings.TrimSpace(c.Task)
		if taskLabel == "" {
			taskLabel = strings.TrimSpace(p.Task)
		}
		if taskLabel == "" {
			taskLabel = c.TaskID
		}
		unchanged = append(unchanged, fmt.Sprintf("%s:%s", taskLabel, c.Part))
	}
	if !anyChanged {
		return false, nil
	}
	slices.Sort(unchanged)
	return true, unchanged
}

func (w work) currentPartInputSnapshots(task string, planRev int, part string) ([]inputSnapshot, bool, error) {
	rows, err := dbgen.New(w.Tx).RecheckListPartInputSnapshots(w.Context, dbgen.RecheckListPartInputSnapshotsParams{
		TaskID:  task,
		PlanRev: int32(planRev),
		Part:    part,
	})
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, nil
	}
	snaps := make([]inputSnapshot, len(rows))
	ready := true
	for i, r := range rows {
		snaps[i] = inputSnapshot{
			TaskID:       r.TaskID,
			Task:         r.TaskKey,
			Title:        r.Title,
			Part:         r.Part,
			RequestID:    r.RequestID,
			Version:      int(r.Version),
			CriterionRev: int(r.CriterionRev),
			ArtifactRef:  r.ArtifactRef,
			ContractSHA:  r.ContractSha,
		}
		if r.RequestID == 0 {
			ready = false
		}
	}
	return snaps, ready, nil
}

func (w work) syncPartInputCheck(task string, planRev int, part string) (int64, error) {
	snaps, ready, err := w.currentPartInputSnapshots(task, planRev, part)
	if err != nil || !ready {
		return 0, err
	}
	digest := inputSetDigest(snaps)
	rawInputs, err := json.Marshal(snaps)
	if err != nil {
		return 0, err
	}

	q := dbgen.New(w.Tx)
	var checkID int64
	created := true
	cutoffApplied := false

	latest, err := q.RecheckGetLatestInputCheck(w.Context, dbgen.RecheckGetLatestInputCheckParams{
		TaskID:  task,
		PlanRev: int32(planRev),
		Part:    part,
	})
	if err == nil && latest.InputSetDigest != digest {
		var prevSnaps []inputSnapshot
		if json.Unmarshal(latest.Inputs, &prevSnaps) == nil {
			if cutoff, _ := ShouldCutoffRecheck(prevSnaps, snaps); cutoff {
				checkID = latest.ID
				created = false
				cutoffApplied = true
			}
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}

	if !cutoffApplied {
		checkID, err = q.RecheckInsertInputCheck(w.Context, dbgen.RecheckInsertInputCheckParams{
			TaskID:         task,
			PlanRev:        int32(planRev),
			Part:           part,
			InputSetDigest: digest,
			Column5:        rawInputs,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			created = false
			checkID, err = q.RecheckGetInputCheckIDByDigest(w.Context, dbgen.RecheckGetInputCheckIDByDigestParams{
				TaskID:         task,
				PlanRev:        int32(planRev),
				Part:           part,
				InputSetDigest: digest,
			})
			if err != nil {
				return 0, err
			}
		} else if err != nil {
			return 0, err
		}
	}

	reqID, err := q.RecheckGetCurrentPartRequestID(w.Context, dbgen.RecheckGetCurrentPartRequestIDParams{
		TaskID:  task,
		PlanRev: int32(planRev),
		Part:    part,
	})
	if errors.Is(err, pgx.ErrNoRows) || reqID == 0 {
		return checkID, nil
	}
	if err != nil {
		return 0, err
	}

	if created {
		// Opening a new versioned check reopens checks_due on the combined task.
		if err := q.RecheckInsertCheckAttempt(w.Context, dbgen.RecheckInsertCheckAttemptParams{
			RequestID: reqID,
			CheckKey:  inputCheckKey,
		}); err != nil {
			return 0, err
		}
		return checkID, nil
	}

	// If this exact input-version set was already verified before the combined part
	// was submitted/approved, synchronize check_outcome onto the current request.
	res, err := q.RecheckGetInputCheckResult(w.Context, checkID)
	if err != nil {
		return 0, err
	}
	if res.Passed && res.EvidenceRef != "" {
		alreadyPassed, err := q.RecheckIsLatestCheckAttemptPassed(w.Context, dbgen.RecheckIsLatestCheckAttemptPassedParams{
			RequestID: reqID,
			CheckKey:  inputCheckKey,
		})
		if err != nil {
			return 0, err
		}
		if !alreadyPassed {
			if err := w.recordPartCheckOutcome(reqID, true, res.EvidenceRef); err != nil {
				return 0, err
			}
		}
	}
	return checkID, nil
}

func (w work) syncTaskInputChecks(task string) (int64, error) {
	targets, err := dbgen.New(w.Tx).RecheckListTaskInputTargets(w.Context, task)
	if err != nil {
		return 0, err
	}
	var lastID int64
	for _, t := range targets {
		id, err := w.syncPartInputCheck(task, int(t.PlanRev), t.Part)
		if err != nil {
			return 0, err
		}
		if id > 0 {
			lastID = id
		}
	}
	return lastID, nil
}

func (w work) syncDependentInputChecks(inputTask, inputPart string) (int64, error) {
	deps, err := dbgen.New(w.Tx).RecheckListDependentInputTargets(w.Context, dbgen.RecheckListDependentInputTargetsParams{
		InputTaskID: inputTask,
		InputPart:   inputPart,
	})
	if err != nil {
		return 0, err
	}
	var lastID int64
	for _, d := range deps {
		id, err := w.syncPartInputCheck(d.TaskID, int(d.PlanRev), d.Part)
		if err != nil {
			return 0, err
		}
		if id > 0 {
			lastID = id
		}
	}
	return lastID, nil
}

func (w work) recordPartCheckOutcome(reqID int64, passed bool, evidence string) error {
	q := dbgen.New(w.Tx)
	latest, err := q.RecheckGetLatestCheckAttempt(w.Context, dbgen.RecheckGetLatestCheckAttemptParams{
		RequestID: reqID,
		CheckKey:  inputCheckKey,
	})
	attemptID := latest.ID
	if errors.Is(err, pgx.ErrNoRows) || latest.HasOutcome {
		attemptID, err = q.EvalInsertCheckAttempt(w.Context, dbgen.EvalInsertCheckAttemptParams{
			RequestID: reqID,
			CheckKey:  inputCheckKey,
		})
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return q.EvalInsertCheckOutcome(w.Context, dbgen.EvalInsertCheckOutcomeParams{
		AttemptID:   attemptID,
		Passed:      passed,
		EvidenceRef: evidence,
	})
}

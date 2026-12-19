package merge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const InputCheckKey = "input_versions"

type Recheck struct {
	Context context.Context
	Queries *dbgen.Queries
}

type InputSnapshot struct {
	TaskID       string `json:"task_id"`
	Task         string `json:"task"`
	Title        string `json:"title"`
	Part         string `json:"part"`
	RequestID    int64  `json:"request_id"`
	Version      int    `json:"version"`
	CriterionRev int    `json:"criterion_rev"`
	ArtifactRef  string `json:"artifact_ref"`
	ContractSHA  string `json:"contract_sha,omitempty"`
}

type canonicalInput struct {
	TaskID       string `json:"task_id"`
	Part         string `json:"part"`
	RequestID    int64  `json:"request_id"`
	CriterionRev int    `json:"criterion_rev"`
	ArtifactRef  string `json:"artifact_ref"`
	ContractSHA  string `json:"contract_sha,omitempty"`
}

func InputSetDigest(snaps []InputSnapshot) string {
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
func ShouldCutoffRecheck(prev, curr []InputSnapshot) (bool, []string) {
	if len(prev) == 0 || len(curr) == 0 || len(prev) != len(curr) {
		return false, nil
	}
	type inputKey struct {
		TaskID string
		Part   string
	}
	prevMap := make(map[inputKey]InputSnapshot, len(prev))
	for _, p := range prev {
		k := inputKey{TaskID: p.TaskID, Part: p.Part}
		if _, dup := prevMap[k]; dup {
			return false, nil
		}
		prevMap[k] = p
	}
	currMap := make(map[inputKey]InputSnapshot, len(curr))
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

func (w Recheck) CurrentPartInputSnapshots(task string, planRev int, part string) ([]InputSnapshot, bool, error) {
	rows, err := w.Queries.RecheckListPartInputSnapshots(w.Context, dbgen.RecheckListPartInputSnapshotsParams{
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
	snaps := make([]InputSnapshot, len(rows))
	ready := true
	for i, r := range rows {
		snaps[i] = InputSnapshot{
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

func (w Recheck) syncPartInputCheck(task string, planRev int, part string) (int64, error) {
	snaps, ready, err := w.CurrentPartInputSnapshots(task, planRev, part)
	if err != nil || !ready {
		return 0, err
	}
	digest := InputSetDigest(snaps)
	rawInputs, err := json.Marshal(snaps)
	if err != nil {
		return 0, err
	}

	q := w.Queries
	var checkID int64
	created := true
	cutoffApplied := false

	latest, err := q.RecheckGetLatestInputCheck(w.Context, dbgen.RecheckGetLatestInputCheckParams{
		TaskID:  task,
		PlanRev: int32(planRev),
		Part:    part,
	})
	if err == nil && latest.InputSetDigest != digest {
		var prevSnaps []InputSnapshot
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
			CheckKey:  InputCheckKey,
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
			CheckKey:  InputCheckKey,
		})
		if err != nil {
			return 0, err
		}
		if !alreadyPassed {
			if err := w.RecordPartCheckOutcome(reqID, true, res.EvidenceRef); err != nil {
				return 0, err
			}
		}
	}
	return checkID, nil
}

func (w Recheck) SyncTaskInputChecks(task string) (int64, error) {
	targets, err := w.Queries.RecheckListTaskInputTargets(w.Context, task)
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

func (w Recheck) SyncDependentInputChecks(inputTask, inputPart string) (int64, error) {
	deps, err := w.Queries.RecheckListDependentInputTargets(w.Context, dbgen.RecheckListDependentInputTargetsParams{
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

func (w Recheck) RecordPartCheckOutcome(reqID int64, passed bool, evidence string) error {
	q := w.Queries
	latest, err := q.RecheckGetLatestCheckAttempt(w.Context, dbgen.RecheckGetLatestCheckAttemptParams{
		RequestID: reqID,
		CheckKey:  InputCheckKey,
	})
	attemptID := latest.ID
	if errors.Is(err, pgx.ErrNoRows) || latest.HasOutcome {
		attemptID, err = q.EvalInsertCheckAttempt(w.Context, dbgen.EvalInsertCheckAttemptParams{
			RequestID: reqID,
			CheckKey:  InputCheckKey,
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

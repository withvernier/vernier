package coord

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func BuildChiefActiveRuns(dispatches []dbgen.CoordinatorDispatch, reportActive []schedule.Active) (map[string]int64, []coordinator.ChiefActiveRun) {
	dispatchIDByKey := make(map[string]int64, len(dispatches))
	activeRuns := make([]coordinator.ChiefActiveRun, 0, len(dispatches)+len(reportActive))
	seenKey := make(map[string]bool, len(dispatches))
	seenRunID := make(map[int64]bool, len(dispatches))
	for _, d := range dispatches {
		key := d.TaskKey + ":" + d.PartKey
		dispatchIDByKey[key] = d.ID
		if d.Status != coordinator.DispatchPendingConfirm {
			activeRuns = append(activeRuns, coordinator.ChiefActiveRun{
				DispatchID: d.ID, WorkRunID: d.WorkRunID, TaskKey: d.TaskKey,
				PartKey: d.PartKey, Holder: d.Holder, Status: d.Status, Branch: d.Branch,
			})
			seenKey[key] = true
			if d.WorkRunID > 0 {
				seenRunID[d.WorkRunID] = true
			}
		}
	}
	for _, r := range reportActive {
		key := r.Task + ":" + r.Part
		if seenKey[key] || (r.Run > 0 && seenRunID[r.Run]) {
			continue
		}
		activeRuns = append(activeRuns, coordinator.ChiefActiveRun{
			WorkRunID: r.Run, TaskKey: r.Task, PartKey: r.Part,
			Holder: r.Holder, Status: "active", Branch: r.Branch,
		})
		seenKey[key] = true
		if r.Run > 0 {
			seenRunID[r.Run] = true
		}
	}
	return dispatchIDByKey, activeRuns
}

type waitingDigestRow struct {
	Task        string   `json:"task"`
	Part        string   `json:"part"`
	Plan        int64    `json:"plan"`
	ReasonCodes []string `json:"reason_codes"`
}

func normalizeWaitingForDigest(waiting []schedule.Waiting) []waitingDigestRow {
	rows := make([]waitingDigestRow, 0, len(waiting))
	for _, w := range waiting {
		codes := make([]string, 0, len(w.Reasons))
		for _, r := range w.Reasons {
			if code := strings.TrimSpace(r.Code); code != "" {
				codes = append(codes, code)
			}
		}
		slices.Sort(codes)
		codes = slices.Compact(codes)
		rows = append(rows, waitingDigestRow{Task: w.Task, Part: w.Part, Plan: w.Plan, ReasonCodes: codes})
	}
	slices.SortFunc(rows, func(a, b waitingDigestRow) int {
		return cmp.Or(cmp.Compare(a.Task, b.Task), cmp.Compare(a.Part, b.Part), cmp.Compare(a.Plan, b.Plan))
	})
	return rows
}

func CanonicalStateDigest(settings dbgen.CoordinatorSetting, dispatches []dbgen.CoordinatorDispatch, report schedule.Report, taints []string) string {
	type dRow struct {
		ID      int64  `json:"id"`
		TaskKey string `json:"task_key"`
		PartKey string `json:"part_key"`
		Plan    int64  `json:"plan"`
		Status  string `json:"status"`
	}
	type pRow struct {
		Task  string   `json:"task"`
		Part  string   `json:"part"`
		Plan  int64    `json:"plan"`
		Paths []string `json:"paths"`
	}
	ds, parts := make([]dRow, 0, len(dispatches)), make([]pRow, 0, len(report.Compatible))
	for _, d := range dispatches {
		ds = append(ds, dRow{ID: d.ID, TaskKey: d.TaskKey, PartKey: d.PartKey, Plan: d.PlanVersion, Status: d.Status})
	}
	slices.SortFunc(ds, func(a, b dRow) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.TaskKey, b.TaskKey), cmp.Compare(a.PartKey, b.PartKey))
	})
	for _, p := range report.Compatible {
		paths := slices.Clone(p.Paths)
		slices.Sort(paths)
		parts = append(parts, pRow{Task: p.Task, Part: p.Part, Plan: p.Plan, Paths: paths})
	}
	slices.SortFunc(parts, func(a, b pRow) int {
		return cmp.Or(cmp.Compare(a.Task, b.Task), cmp.Compare(a.Part, b.Part), cmp.Compare(a.Plan, b.Plan))
	})
	normTaints := slices.Clone(taints)
	slices.Sort(normTaints)
	normTaints = slices.Compact(normTaints)
	payload, _ := json.Marshal(struct {
		Mode       string             `json:"mode"`
		Breaker    bool               `json:"breaker"`
		WaveUsed   int32              `json:"wave_used"`
		Dispatches []dRow             `json:"dispatches"`
		Compatible []pRow             `json:"compatible"`
		Waiting    []waitingDigestRow `json:"waiting"`
		Taints     []string           `json:"taints"`
	}{settings.Mode, settings.PausedByBreaker, settings.WaveUsed, ds, parts, normalizeWaitingForDigest(report.Waiting), normTaints})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// StateDigestSignals holds additional Chief wakeup signals folded into the canonical state digest
// so pending decisions, open cards, ready public intake jobs, and open friction reports never
// suffer false digest-dedup suppression in EventCoalescer.
type StateDigestSignals struct {
	PendingDecisions []coordinator.ChiefPendingDecision
	OpenCards        []coordinator.ChiefOpenCard
	IntakeReadyIDs   []int64
	Friction         []coordinator.ChiefFrictionGroup
}

// EnrichCanonicalStateDigest folds normalized Chief wakeup signals into baseDigest.
// Private cards are excluded fail-closed.
func EnrichCanonicalStateDigest(baseDigest string, sig StateDigestSignals) string {
	type pdRow struct {
		Kind, Gate, TaskKey, PartKey string
		RequestID, LetterID          int64
	}
	type cardRow struct {
		ID                             int64
		Kind, DedupeKey, TaskKey, Part string
		Priority                       int
	}
	type frRow struct {
		Category, SkillSHA                 string
		TotalCount, HighCount, CorrobCount int
	}
	pds := make([]pdRow, 0, len(sig.PendingDecisions))
	for _, p := range sig.PendingDecisions {
		pds = append(pds, pdRow{
			Kind: strings.TrimSpace(p.Kind), Gate: strings.TrimSpace(p.Gate),
			TaskKey: strings.TrimSpace(p.TaskKey), PartKey: strings.TrimSpace(p.PartKey),
			RequestID: p.RequestID, LetterID: p.LetterID,
		})
	}
	slices.SortFunc(pds, func(a, b pdRow) int {
		return cmp.Or(cmp.Compare(a.TaskKey, b.TaskKey), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Gate, b.Gate), cmp.Compare(a.PartKey, b.PartKey), cmp.Compare(a.RequestID, b.RequestID), cmp.Compare(a.LetterID, b.LetterID))
	})
	cards := make([]cardRow, 0, len(sig.OpenCards))
	for _, c := range sig.OpenCards {
		if strings.EqualFold(strings.TrimSpace(c.Confidentiality), coordinator.IntakeConfidentialityPrivate) {
			continue
		}
		cards = append(cards, cardRow{
			ID: c.ID, Kind: strings.TrimSpace(c.Kind), DedupeKey: strings.TrimSpace(c.DedupeKey),
			TaskKey: strings.TrimSpace(c.TaskKey), Part: strings.TrimSpace(c.PartKey), Priority: c.Priority,
		})
	}
	slices.SortFunc(cards, func(a, b cardRow) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.DedupeKey, b.DedupeKey), cmp.Compare(a.TaskKey, b.TaskKey))
	})
	intakeIDs := slices.Clone(sig.IntakeReadyIDs)
	slices.Sort(intakeIDs)
	intakeIDs = slices.Compact(intakeIDs)
	frictions := make([]frRow, 0, len(sig.Friction))
	for _, f := range sig.Friction {
		frictions = append(frictions, frRow{
			Category: strings.TrimSpace(f.Category), SkillSHA: strings.TrimSpace(f.SkillSHA),
			TotalCount: f.TotalCount, HighCount: f.HighCount, CorrobCount: f.CorroboratedCount,
		})
	}
	slices.SortFunc(frictions, func(a, b frRow) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.SkillSHA, b.SkillSHA), cmp.Compare(a.TotalCount, b.TotalCount), cmp.Compare(a.HighCount, b.HighCount), cmp.Compare(a.CorrobCount, b.CorrobCount))
	})
	payload, _ := json.Marshal(struct {
		Base             string    `json:"base"`
		PendingDecisions []pdRow   `json:"pending_decisions"`
		OpenCards        []cardRow `json:"open_cards"`
		IntakeReadyIDs   []int64   `json:"intake_ready_ids"`
		Friction         []frRow   `json:"friction"`
	}{baseDigest, pds, cards, intakeIDs, frictions})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// CanonicalStateDigestWithSignals computes the canonical state digest including pending decisions,
// open cards, ready public intake IDs, and open friction groups.
func CanonicalStateDigestWithSignals(
	settings dbgen.CoordinatorSetting, dispatches []dbgen.CoordinatorDispatch,
	report schedule.Report, taints []string, sig StateDigestSignals,
) string {
	return EnrichCanonicalStateDigest(CanonicalStateDigest(settings, dispatches, report, taints), sig)
}

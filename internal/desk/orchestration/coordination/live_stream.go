package coordination

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/routes"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

const (
	LiveStreamSchemaVersion                                               = 1
	WorkspaceModePairLiveThread, WorkspaceModePlanWaves                   = "pair_live_thread", "plan_waves"
	LiveStreamTopologyLocal, LiveStreamTopologyRemote                     = "local", "c1_remote"
	LiveEventKindModePhase, LiveEventKindToolCall, LiveEventKindWriteBlob = "mode_phase", "tool_call", "write_blob"
	LiveEventKindCheckpoint, LiveEventKindLeaseState                      = "checkpoint", "lease_state"
	LiveEventKindTurningPoint                                             = "turning_point"
	defaultLiveStreamLimit, maxLiveStreamLimit, maxLiveStreamSnapshotRows = 200, 1000, 500
	maxLiveStreamSummaryBytes, maxLiveStreamPathBytes                     = 240, 256
	liveStreamRedactedSecret, liveStreamSanitizedInjection                = "[REDACTED:SECRET]", "[SANITIZED:PROMPT_INJECTION]"
	liveStreamSanitizedGeneric, liveStreamSanitizedAuditError             = "[SANITIZED]", "[SANITIZED:AUDIT_ERROR]"
)

type WorkerLiveStreamFilter struct {
	AfterSeq     int64
	Limit        int
	IncludeBlobs *bool
}

type WorkerLiveStreamLease struct {
	Active           bool   `json:"active"`
	HoldActive       bool   `json:"hold_active"`
	CriticalStatus   string `json:"critical_status,omitempty"`
	TaintBlocked     bool   `json:"taint_blocked"`
	LeaseFingerprint string `json:"lease_fingerprint,omitempty"`
	Phase            string `json:"phase,omitempty"`
	PartState        string `json:"part_state,omitempty"`
	Verdict          string `json:"verdict,omitempty"`
}

type WorkerLiveStreamEpisodeSummary struct {
	Coverage           string                  `json:"coverage"`
	CurrentPhase       string                  `json:"current_phase,omitempty"`
	TotalSteps         int                     `json:"total_steps"`
	TestRuns           int                     `json:"test_runs"`
	TestRunsPassed     int                     `json:"test_runs_passed"`
	TestRunsFailed     int                     `json:"test_runs_failed"`
	EditsAfterLastTest int                     `json:"edits_after_last_test"`
	Phases             []coordinator.PhaseSpan `json:"phases,omitempty"`
	BlindEditFiles     []string                `json:"blind_edit_files,omitempty"`
}

type WorkerLiveStreamCheckpoint struct {
	ID            int64     `json:"id"`
	Seq           int64     `json:"seq"`
	BaseSHA       string    `json:"base_sha,omitempty"`
	ParentTreeSHA string    `json:"parent_tree_sha,omitempty"`
	TreeSHA       string    `json:"tree_sha"`
	TriggerKind   string    `json:"trigger_kind"`
	OriginKind    string    `json:"origin_kind"`
	ActorKind     string    `json:"actor_kind"`
	LiveRef       string    `json:"live_ref"`
	ChangedFiles  []string  `json:"changed_files,omitempty"`
	FileCount     int       `json:"file_count"`
	A0Invalidated bool      `json:"a0_invalidated,omitempty"`
	DiffURL       string    `json:"diff_url,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type WorkerLiveStreamEvent struct {
	Seq           int64     `json:"seq"`
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	Subtype       string    `json:"subtype,omitempty"`
	Phase         string    `json:"phase,omitempty"`
	Summary       string    `json:"summary"`
	ToolName      string    `json:"tool_name,omitempty"`
	ToolCallID    string    `json:"tool_call_id,omitempty"`
	Action        string    `json:"action,omitempty"`
	Paths         []string  `json:"paths,omitempty"`
	FilePath      string    `json:"file_path,omitempty"`
	PrevBlobOID   string    `json:"prev_blob_oid,omitempty"`
	NewBlobOID    string    `json:"new_blob_oid,omitempty"`
	SnapshotID    int64     `json:"snapshot_id,omitempty"`
	SnapshotSeq   int64     `json:"snapshot_seq,omitempty"`
	FromTreeSHA   string    `json:"from_tree_sha,omitempty"`
	TreeSHA       string    `json:"tree_sha,omitempty"`
	TriggerKind   string    `json:"trigger_kind,omitempty"`
	OriginKind    string    `json:"origin_kind,omitempty"`
	ActorKind     string    `json:"actor_kind,omitempty"`
	DiffURL       string    `json:"diff_url,omitempty"`
	Code          string    `json:"code,omitempty"`
	Repeat        int       `json:"repeat,omitempty"`
	HoldActive    *bool     `json:"hold_active,omitempty"`
	CriticalState string    `json:"critical_status,omitempty"`
	LeaseFP       string    `json:"lease_fingerprint,omitempty"`
	Sanitized     bool      `json:"sanitized,omitempty"`
	Redacted      bool      `json:"redacted,omitempty"`
	Timestamp     time.Time `json:"timestamp,omitempty"`
}

type WorkerLiveStreamSnapshot struct {
	SchemaVersion  int                            `json:"schema_version"`
	Rev            int64                          `json:"rev"`
	RunID          int64                          `json:"run_id"`
	DispatchID     int64                          `json:"dispatch_id,omitempty"`
	TaskID         string                         `json:"task_id"`
	TaskKey        string                         `json:"task_key,omitempty"`
	Part           string                         `json:"part"`
	Repo           string                         `json:"repo"`
	Mode           string                         `json:"mode"`
	Topology       string                         `json:"topology"`
	Active         bool                           `json:"active"`
	Status         string                         `json:"status"`
	LiveRef        string                         `json:"live_ref"`
	DiffBaseURL    string                         `json:"diff_base_url,omitempty"`
	CursorSeq      int64                          `json:"cursor_seq"`
	TotalEvents    int                            `json:"total_events"`
	Truncated      bool                           `json:"truncated,omitempty"`
	SanitizedCount int                            `json:"sanitized_count"`
	RedactedCount  int                            `json:"redacted_count"`
	Lease          WorkerLiveStreamLease          `json:"lease"`
	Episode        WorkerLiveStreamEpisodeSummary `json:"episode"`
	Checkpoints    []WorkerLiveStreamCheckpoint   `json:"checkpoints"`
	Events         []WorkerLiveStreamEvent        `json:"events"`
	UpdatedAt      time.Time                      `json:"updated_at"`
}

type liveStreamTarget struct {
	runID, dispatchID, rev                             int64
	taskID, taskKey, part, repo, root, modeRaw, status string
	active                                             bool
	exitLedger                                         json.RawMessage
	activeDisp                                         *ActiveDispatch
	lease                                              WorkerLiveStreamLease
}

type liveStreamEventItem struct {
	group int
	ts    time.Time
	seq   int64
	ev    WorkerLiveStreamEvent
}

// ReadRunLiveStream projects normalized, sanitized live events for work_run id over PG17 and EpisodeRecorder.
func (a *Services) ReadRunLiveStream(ctx context.Context, runID int64, filter WorkerLiveStreamFilter) (WorkerLiveStreamSnapshot, error) {
	q, err := a.prepareLiveStreamQuery(runID, filter)
	if err != nil {
		return WorkerLiveStreamSnapshot{}, err
	}
	meta, err := q.RunSnapshotGetRunMeta(ctx, runID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return WorkerLiveStreamSnapshot{}, deskkit.NotFound("Запуск не найден.")
		}
		return WorkerLiveStreamSnapshot{}, err
	}
	return a.buildLiveStreamSnapshot(ctx, q, a.hydrateTargetFromRun(ctx, q, meta, nil), filter)
}

// ReadDispatchLiveStream projects normalized, sanitized live events for coordinator dispatch id.
func (a *Services) ReadDispatchLiveStream(ctx context.Context, dispatchID int64, filter WorkerLiveStreamFilter) (WorkerLiveStreamSnapshot, error) {
	q, err := a.prepareLiveStreamQuery(dispatchID, filter)
	if err != nil {
		return WorkerLiveStreamSnapshot{}, err
	}
	row, err := q.CoordinatorGetDispatchByID(ctx, dispatchID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return WorkerLiveStreamSnapshot{}, errDispatchNotFound
		}
		return WorkerLiveStreamSnapshot{}, err
	}
	if row.WorkRunID > 0 {
		if meta, mErr := q.RunSnapshotGetRunMeta(ctx, row.WorkRunID); mErr == nil {
			return a.buildLiveStreamSnapshot(ctx, q, a.hydrateTargetFromRun(ctx, q, meta, &row), filter)
		} else if !errors.Is(mErr, pgx.ErrNoRows) {
			return WorkerLiveStreamSnapshot{}, mErr
		}
	}
	taskID := ""
	if row.TaskID != nil {
		taskID = strings.TrimSpace(*row.TaskID)
	}
	active := row.EndedAt == nil && (row.Status == coordinator.DispatchRunning || row.Status == coordinator.DispatchStalled)
	rev, _ := q.GetDeskRev(ctx)
	return a.buildLiveStreamSnapshot(ctx, q, liveStreamTarget{
		runID: row.WorkRunID, dispatchID: row.ID, rev: rev, taskID: taskID, taskKey: strings.TrimSpace(row.TaskKey),
		part: strings.TrimSpace(row.PartKey), repo: strings.TrimSpace(row.Repo), root: strings.TrimSpace(row.WorktreePath),
		active: active, status: strings.TrimSpace(row.Status), activeDisp: a.lookupActiveDispatch(row.ID, row.WorkRunID),
		lease: WorkerLiveStreamLease{Active: active},
	}, filter)
}

func (a *Services) prepareLiveStreamQuery(id int64, filter WorkerLiveStreamFilter) (*dbgen.Queries, error) {
	if id <= 0 || filter.AfterSeq < 0 || filter.Limit < 0 {
		return nil, deskkit.BadRequest("Некорректные параметры live-стрима.")
	}
	if a == nil || a.DB == nil {
		return nil, deskkit.ServiceUnavailable("База данных недоступна.")
	}
	return dbgen.New(a.DB), nil
}

func (a *Services) hydrateTargetFromRun(ctx context.Context, q *dbgen.Queries, meta dbgen.RunSnapshotGetRunMetaRow, disp *dbgen.CoordinatorDispatch) liveStreamTarget {
	rev, _ := q.GetDeskRev(ctx)
	t := liveStreamTarget{runID: meta.ID, rev: rev, taskID: strings.TrimSpace(meta.TaskID), part: strings.TrimSpace(meta.Part), repo: strings.TrimSpace(meta.Repo), root: strings.TrimSpace(meta.Root), modeRaw: strings.TrimSpace(meta.SessionMode), active: meta.EndedAt == nil}
	if meta.TaskNumber != nil && *meta.TaskNumber > 0 {
		t.taskKey = fmt.Sprintf("VRN-%d", *meta.TaskNumber)
	}
	if em, err := q.CoordinatorJournalGetWorkRunExitMeta(ctx, meta.ID); err == nil {
		t.exitLedger, t.dispatchID, t.taskKey = em.LedgerJson, em.DispatchID, cmp.Or(t.taskKey, strings.TrimSpace(em.TaskKey))
	}
	dispStatus := ""
	if disp != nil {
		t.dispatchID, t.taskKey, t.repo, dispStatus = disp.ID, cmp.Or(t.taskKey, strings.TrimSpace(disp.TaskKey)), cmp.Or(t.repo, strings.TrimSpace(disp.Repo)), strings.TrimSpace(disp.Status)
	}
	t.activeDisp, t.lease = a.lookupActiveDispatch(t.dispatchID, t.runID), WorkerLiveStreamLease{Active: t.active}
	if rows, err := q.HookListActiveBindings(ctx, dbgen.HookListActiveBindingsParams{RunID: t.runID}); t.active && t.runID > 0 && err == nil && len(rows) > 0 {
		r := rows[0]
		var allowed []string
		_ = json.Unmarshal(r.AllowedPaths, &allowed)
		item := deskruntime.HookBindingItem{RunID: r.ID, TaskID: r.TaskID, TaskKey: t.taskKey, Part: r.Part, Plan: int64(r.PlanRev), Verdict: r.Verdict, PartState: r.PartState, CriticalStatus: r.CriticalStatus, HoldActive: r.HoldActive, AllowedPaths: allowed, Tainted: r.Tainted, TaintSource: r.TaintSource, TaintedAt: r.TaintedAt, TaintEndorsedAt: r.TaintEndorsedAt, TaintEndorsedBy: r.TaintEndorsedBy, SessionMode: r.SessionMode}
		t.modeRaw = cmp.Or(strings.TrimSpace(r.SessionMode), t.modeRaw)
		tuple := deskruntime.StructuralLeaseTupleFromBinding(item, true)
		t.lease = WorkerLiveStreamLease{Active: true, HoldActive: r.HoldActive, CriticalStatus: strings.TrimSpace(r.CriticalStatus), TaintBlocked: tuple.TaintBlocked, LeaseFingerprint: deskruntime.ComputeBindingLeaseFingerprint(item), Phase: tuple.Phase, PartState: strings.TrimSpace(r.PartState), Verdict: strings.TrimSpace(r.Verdict)}
	}
	t.status = cmp.Or(map[bool]string{true: "hold"}[t.lease.HoldActive], dispStatus, map[bool]string{true: coordinator.DispatchRunning}[t.active], strings.TrimSpace(meta.Outcome), coordinator.DispatchCompleted)
	return t
}

func (a *Services) lookupActiveDispatch(dispatchID, runID int64) *ActiveDispatch {
	sup, ok := a.CoordinatorEngine().ResolveSupervisor().(*DeskCoordinatorSupervisor)
	if !ok || sup == nil {
		return nil
	}
	sup.mu.Lock()
	defer sup.mu.Unlock()
	if ad := sup.active[dispatchID]; dispatchID > 0 && ad != nil {
		return ad
	}
	for _, ad := range sup.active {
		if runID > 0 && ad != nil && ad.workRunID == runID {
			return ad
		}
	}
	return nil
}

func (a *Services) buildLiveStreamSnapshot(ctx context.Context, q *dbgen.Queries, target liveStreamTarget, filter WorkerLiveStreamFilter) (WorkerLiveStreamSnapshot, error) {
	mode := map[bool]string{true: WorkspaceModePairLiveThread, false: WorkspaceModePlanWaves}[strings.ToLower(target.modeRaw) == "pair" || strings.ToLower(target.modeRaw) == WorkspaceModePairLiveThread]
	topology := map[bool]string{true: LiveStreamTopologyRemote, false: LiveStreamTopologyLocal}[routes.ServerPolicyFromContext(ctx).IsRemote() || (target.activeDisp == nil && target.root == "")]
	var liveRef string
	var lives []dbgen.RunLiveSnapshot
	var blobs []dbgen.RunWriteBlobSnapshot
	if target.runID > 0 {
		liveRef, _ = gitcheck.LiveSnapshotRef(target.runID)
		var err error
		if lives, err = q.RunLiveSnapshotListByRun(ctx, dbgen.RunLiveSnapshotListByRunParams{RunID: target.runID, LimitRows: maxLiveStreamSnapshotRows}); err != nil {
			return WorkerLiveStreamSnapshot{}, err
		}
		if blobs, err = q.RunWriteBlobSnapshotListByRun(ctx, dbgen.RunWriteBlobSnapshotListByRunParams{RunID: target.runID, LimitRows: maxLiveStreamSnapshotRows}); err != nil {
			return WorkerLiveStreamSnapshot{}, err
		}
	}
	trace, toolCalls := loadLiveEpisodeAndTools(ctx, q, target, blobs, lives)
	phase := cmp.Or(strings.TrimSpace(target.lease.Phase), "idle")
	if n := len(trace.Phases); n > 0 {
		phase = trace.Phases[n-1].Phase
	}
	epSummary := WorkerLiveStreamEpisodeSummary{Coverage: cmp.Or(strings.TrimSpace(trace.Coverage), coordinator.LedgerCoverageNone), CurrentPhase: phase, TotalSteps: trace.TotalSteps, TestRuns: trace.TestRuns, TestRunsPassed: trace.TestRunsPassed, TestRunsFailed: trace.TestRunsFailed, EditsAfterLastTest: trace.EditsAfterLastTest, Phases: slices.Clone(trace.Phases), BlindEditFiles: slices.Clone(trace.BlindEditFiles)}
	checkpoints, cpEvents := projectLiveCheckpoints(ctx, liveRef, lives)
	items := []liveStreamEventItem{{group: 0, ev: WorkerLiveStreamEvent{ID: fmt.Sprintf("mode-phase:%s:%s:%s", mode, target.status, phase), Kind: LiveEventKindModePhase, Subtype: mode, Phase: phase, Summary: fmt.Sprintf("mode=%s status=%s phase=%s", mode, target.status, phase)}}}
	if leaseEv, ok := buildLeaseStateEvent(target); ok {
		items = append(items, leaseEv)
	}
	items = append(items, projectSanitizedToolCalls(ctx, toolCalls)...)
	if filter.IncludeBlobs == nil || *filter.IncludeBlobs {
		items = append(items, projectSanitizedWriteBlobs(ctx, blobs)...)
	}
	items = append(items, cpEvents...)
	items = append(items, projectSanitizedTurningPoints(ctx, trace.TurningPoints, target.active)...)
	paged, total, cursorSeq, sanCnt, redCnt, truncated := finalizeAndPaginateLiveEvents(items, filter.AfterSeq, filter.Limit)
	return WorkerLiveStreamSnapshot{SchemaVersion: LiveStreamSchemaVersion, Rev: target.rev, RunID: target.runID, DispatchID: target.dispatchID, TaskID: target.taskID, TaskKey: target.taskKey, Part: target.part, Repo: target.repo, Mode: mode, Topology: topology, Active: target.active, Status: target.status, LiveRef: liveRef, CursorSeq: cursorSeq, TotalEvents: total, Truncated: truncated, SanitizedCount: sanCnt, RedactedCount: redCnt, Lease: target.lease, Episode: epSummary, Checkpoints: checkpoints, Events: paged, UpdatedAt: time.Now().UTC()}, nil
}

func loadLiveEpisodeAndTools(ctx context.Context, q *dbgen.Queries, target liveStreamTarget, blobs []dbgen.RunWriteBlobSnapshot, lives []dbgen.RunLiveSnapshot) (coordinator.EpisodeTrace, []snapshotCallState) {
	empty := coordinator.EpisodeTrace{SchemaVersion: coordinator.EpisodeSchemaVersion, Coverage: coordinator.LedgerCoverageNone}
	if ad := target.activeDisp; ad != nil {
		var tools []snapshotCallState
		seen := make(map[string]bool)
		if ad.telemetry != nil && ad.telemetry.snapshots != nil {
			tr := ad.telemetry.snapshots
			tr.mu.Lock()
			maps.Copy(seen, tr.writtenSet)
			for _, k := range slices.Sorted(maps.Keys(tr.calls)) {
				if c := tr.calls[k]; c != nil {
					tools = append(tools, snapshotCallState{callID: c.callID, toolName: c.toolName, action: c.action, command: c.command, paths: slices.Clone(c.paths)})
				}
			}
			tr.mu.Unlock()
		}
		if ep, ok := ad.FinalizedEpisode(); ok {
			return ep, tools
		}
		if rec := ad.EpisodeRecorder(); rec != nil {
			for _, b := range blobs {
				seen[strings.TrimSpace(b.FilePath)] = true
			}
			for _, l := range lives {
				for _, p := range decodeLiveSnapshotChangedFiles(l) {
					seen[p] = true
				}
			}
			delete(seen, "")
			return rec.Finalize(slices.Sorted(maps.Keys(seen)), nil), tools
		}
		return empty, tools
	}
	var ledgers []json.RawMessage
	if len(target.exitLedger) > 2 {
		ledgers = append(ledgers, target.exitLedger)
	}
	if rows, err := q.ZoneListTelemetry(ctx, dbgen.ZoneListTelemetryParams{RunID: target.runID}); target.runID > 0 && err == nil {
		for _, r := range rows {
			if len(r.Ledger) > 2 {
				ledgers = append(ledgers, r.Ledger)
			}
		}
	}
	for _, raw := range ledgers {
		var doc struct {
			EpisodeTrace         *coordinator.EpisodeTrace `json:"episode_trace"`
			EpisodeRetrospective *episodeRetrospective     `json:"episode_retrospective"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		if doc.EpisodeTrace != nil && (doc.EpisodeTrace.TotalSteps > 0 || len(doc.EpisodeTrace.TurningPoints) > 0 || doc.EpisodeTrace.Coverage != "") {
			return *doc.EpisodeTrace, nil
		}
		if doc.EpisodeRetrospective != nil {
			return traceFromRetrospective(*doc.EpisodeRetrospective), nil
		}
	}
	return empty, nil
}

func traceFromRetrospective(r episodeRetrospective) coordinator.EpisodeTrace {
	t := coordinator.EpisodeTrace{SchemaVersion: coordinator.EpisodeSchemaVersion, Coverage: cmp.Or(strings.TrimSpace(r.Coverage), coordinator.LedgerCoverageNone), TotalSteps: r.TotalSteps, TestRunsFailed: r.TestRunsFailed, FinalDiffFiles: slices.Clone(r.FinalDiffFiles), Truncated: r.Truncated}
	for _, tp := range r.TurningPoints {
		summary := tp.Kind
		if detail := cmp.Or(tp.Code, strings.Join(tp.Paths, ", ")); detail != "" {
			summary += ": " + detail
		}
		t.TurningPoints = append(t.TurningPoints, coordinator.TurningPoint{ID: cmp.Or(tp.ID, fmt.Sprintf("tp-%d", tp.Step)), Step: tp.Step, Kind: tp.Kind, Code: tp.Code, Repeat: tp.Repeat, Paths: slices.Clone(tp.Paths), Summary: summary})
		if tp.Kind == coordinator.TPBlindEdit {
			t.BlindEditFiles = append(t.BlindEditFiles, tp.Paths...)
		}
	}
	return t
}

func buildLeaseStateEvent(t liveStreamTarget) (liveStreamEventItem, bool) {
	l := t.lease
	if !l.Active && !l.HoldActive && l.CriticalStatus == "" && !l.TaintBlocked && l.LeaseFingerprint == "" {
		return liveStreamEventItem{}, false
	}
	hold, fp := l.HoldActive, l.LeaseFingerprint[:min(len(l.LeaseFingerprint), 12)]
	sum := fmt.Sprintf("hold=%t", l.HoldActive)
	for _, kv := range [][2]string{{" critical=", l.CriticalStatus}, {" lease=", fp}, {" taint_blocked=", map[bool]string{true: "true"}[l.TaintBlocked]}} {
		if kv[1] != "" {
			sum += kv[0] + kv[1]
		}
	}
	return liveStreamEventItem{group: 1, ev: WorkerLiveStreamEvent{ID: fmt.Sprintf("lease:%d:%t:%s:%t:%s", t.runID, l.HoldActive, l.CriticalStatus, l.TaintBlocked, fp), Kind: LiveEventKindLeaseState, Phase: l.Phase, Summary: sum, HoldActive: &hold, CriticalState: l.CriticalStatus, LeaseFP: l.LeaseFingerprint}}, true
}

func projectLiveCheckpoints(ctx context.Context, liveRef string, rows []dbgen.RunLiveSnapshot) ([]WorkerLiveStreamCheckpoint, []liveStreamEventItem) {
	cps, evs := make([]WorkerLiveStreamCheckpoint, 0, len(rows)), make([]liveStreamEventItem, 0, len(rows))
	for _, r := range rows {
		changed, sanP, redP := sanitizeLiveStreamPaths(ctx, "checkpoint_path", decodeLiveSnapshotChangedFiles(r))
		fromTree, toTree := cmp.Or(strings.TrimSpace(r.ParentTreeSha), strings.TrimSpace(r.BaseSha)), strings.TrimSpace(r.TreeSha)
		fileCount := len(changed)
		if fileCount == 0 {
			var blobs map[string]string
			if json.Unmarshal(r.FileBlobs, &blobs) == nil {
				fileCount = len(blobs)
			}
		}
		cp := WorkerLiveStreamCheckpoint{ID: r.ID, Seq: r.Seq, BaseSHA: strings.TrimSpace(r.BaseSha), ParentTreeSHA: strings.TrimSpace(r.ParentTreeSha), TreeSHA: toTree, TriggerKind: strings.TrimSpace(r.TriggerKind), OriginKind: strings.TrimSpace(r.OriginKind), ActorKind: strings.TrimSpace(r.ActorKind), LiveRef: liveRef, ChangedFiles: changed, FileCount: fileCount, A0Invalidated: r.A0Invalidated, CreatedAt: r.CreatedAt}
		cps = append(cps, cp)
		rawSum := fmt.Sprintf("checkpoint #%d (%s, %s/%s)", r.Seq, cp.TriggerKind, cp.OriginKind, cp.ActorKind)
		if reason := strings.TrimSpace(r.Reason); reason != "" {
			rawSum += ": " + reason
		}
		sum, sanS, redS := SanitizeLiveStreamText(ctx, "checkpoint_summary", rawSum)
		evs = append(evs, liveStreamEventItem{group: 2, ts: r.CreatedAt, seq: r.Seq, ev: WorkerLiveStreamEvent{ID: fmt.Sprintf("cp:%d", r.Seq), Kind: LiveEventKindCheckpoint, Subtype: cp.TriggerKind, Summary: sum, Paths: changed, SnapshotID: r.ID, SnapshotSeq: r.Seq, FromTreeSHA: fromTree, TreeSHA: toTree, TriggerKind: cp.TriggerKind, OriginKind: cp.OriginKind, ActorKind: cp.ActorKind, Sanitized: sanP || sanS, Redacted: redP || redS, Timestamp: r.CreatedAt}})
	}
	return cps, evs
}

func projectSanitizedWriteBlobs(ctx context.Context, rows []dbgen.RunWriteBlobSnapshot) []liveStreamEventItem {
	out := make([]liveStreamEventItem, 0, len(rows))
	for _, r := range rows {
		fp, sanP, redP := SanitizeLiveStreamText(ctx, "write_blob_path", r.FilePath)
		cid, sanC, redC := SanitizeLiveStreamText(ctx, "write_blob_call_id", r.ToolCallID)
		verb := map[bool]string{true: "delete", false: "write"}[strings.TrimSpace(r.NewBlobOid) == ""]
		out = append(out, liveStreamEventItem{group: 2, ts: r.CreatedAt, seq: r.Seq, ev: WorkerLiveStreamEvent{ID: fmt.Sprintf("blob:%d", r.Seq), Kind: LiveEventKindWriteBlob, Subtype: verb, ToolCallID: cid, Summary: truncateLiveUTF8Bytes(fmt.Sprintf("%s %s (%s)", verb, fp, strings.TrimSpace(r.OriginKind)), maxLiveStreamSummaryBytes), FilePath: truncateLiveUTF8Bytes(fp, maxLiveStreamPathBytes), PrevBlobOID: strings.TrimSpace(r.PrevBlobOid), NewBlobOID: strings.TrimSpace(r.NewBlobOid), OriginKind: strings.TrimSpace(r.OriginKind), Sanitized: sanP || sanC, Redacted: redP || redC, Timestamp: r.CreatedAt}})
	}
	return out
}

func projectSanitizedToolCalls(ctx context.Context, calls []snapshotCallState) []liveStreamEventItem {
	out := make([]liveStreamEventItem, 0, len(calls))
	for i, c := range calls {
		name, sanT, redT := SanitizeLiveStreamText(ctx, "tool_name", cmp.Or(c.toolName, c.action, "tool"))
		cid, sanID, redID := SanitizeLiveStreamText(ctx, "tool_call_id", c.callID)
		paths, sanP, redP := sanitizeLiveStreamPaths(ctx, "tool_path", c.paths)
		rawSum := fmt.Sprintf("%s (%s)", name, cmp.Or(c.action, "other"))
		if detail := cmp.Or(c.command, strings.Join(paths, ", ")); detail != "" {
			rawSum = name + ": " + detail
		}
		sum, sanS, redS := SanitizeLiveStreamText(ctx, "tool_summary", rawSum)
		out = append(out, liveStreamEventItem{group: 2, seq: int64(i + 1), ev: WorkerLiveStreamEvent{ID: "tool:" + cmp.Or(cid, fmt.Sprintf("idx-%d", i+1)), Kind: LiveEventKindToolCall, Subtype: cmp.Or(c.action, "other"), Summary: sum, ToolName: name, ToolCallID: cid, Action: cmp.Or(c.action, "other"), Paths: paths, Sanitized: sanT || sanID || sanP || sanS, Redacted: redT || redID || redP || redS}})
	}
	return out
}

func projectSanitizedTurningPoints(ctx context.Context, tps []coordinator.TurningPoint, runActive bool) []liveStreamEventItem {
	out := make([]liveStreamEventItem, 0, len(tps))
	for i, tp := range tps {
		if runActive && tp.Kind == coordinator.TPAbandonedEdit {
			continue
		}
		sum, sanS, redS := SanitizeLiveStreamText(ctx, "turning_point_summary", cmp.Or(tp.Summary, tp.Kind))
		code, sanC, redC := SanitizeLiveStreamText(ctx, "turning_point_code", tp.Code)
		paths, sanP, redP := sanitizeLiveStreamPaths(ctx, "turning_point_path", tp.Paths)
		out = append(out, liveStreamEventItem{group: 2, ts: tp.Timestamp, seq: int64(tp.Step), ev: WorkerLiveStreamEvent{ID: "tp:" + cmp.Or(strings.TrimSpace(tp.ID), fmt.Sprintf("tp-%d", i+1)), Kind: LiveEventKindTurningPoint, Subtype: strings.TrimSpace(tp.Kind), Summary: sum, Paths: paths, Code: code, Repeat: tp.Repeat, Sanitized: sanS || sanC || sanP, Redacted: redS || redC || redP, Timestamp: tp.Timestamp}})
	}
	return out
}

func finalizeAndPaginateLiveEvents(items []liveStreamEventItem, afterSeq int64, limit int) (paged []WorkerLiveStreamEvent, total int, cursorSeq int64, sanCnt, redCnt int, truncated bool) {
	slices.SortStableFunc(items, func(a, b liveStreamEventItem) int {
		if c := cmp.Compare(a.group, b.group); c != 0 {
			return c
		}
		if !a.ts.IsZero() && !b.ts.IsZero() && !a.ts.Equal(b.ts) {
			return map[bool]int{true: -1, false: 1}[a.ts.Before(b.ts)]
		}
		return cmp.Or(cmp.Compare(a.seq, b.seq), cmp.Compare(a.ev.ID, b.ev.ID))
	})
	limit = min(cmp.Or(limit, defaultLiveStreamLimit), maxLiveStreamLimit)
	paged = make([]WorkerLiveStreamEvent, 0, min(len(items), limit))
	for i := range items {
		ev := items[i].ev
		ev.Seq, sanCnt, redCnt = int64(i+1), sanCnt+map[bool]int{true: 1}[ev.Sanitized], redCnt+map[bool]int{true: 1}[ev.Redacted]
		if ev.Seq > afterSeq {
			if len(paged) < limit {
				paged = append(paged, ev)
			} else {
				truncated = true
			}
		}
	}
	return paged, len(items), int64(len(items)), sanCnt, redCnt, truncated
}

// SanitizeLiveStreamText scrubs secrets (CheckNoSecrets + Redact) and audits text via AuditText (fail-closed).
func SanitizeLiveStreamText(ctx context.Context, label, raw string) (string, bool, bool) {
	ctx, text := cmp.Or(ctx, context.Background()), normalizeSingleLine(raw)
	if text == "" {
		return "", false, false
	}
	sanitized, redacted := false, false
	if transaction.CheckNoSecrets(ctx, text) != nil {
		red, _, err := security.Redact(ctx, text)
		if err != nil || strings.TrimSpace(red) == "" || transaction.CheckNoSecrets(ctx, red) != nil {
			return liveStreamRedactedSecret, true, true
		}
		text, sanitized, redacted = normalizeSingleLine(red), true, true
	}
	rep, err := security.AuditText(ctx, label, text)
	if err != nil {
		return liveStreamSanitizedAuditError, true, true
	}
	if rep.OK && len(rep.Findings) == 0 {
		return truncateLiveUTF8Bytes(text, maxLiveStreamSummaryBytes), sanitized, redacted
	}
	for _, f := range rep.Findings {
		if f.RuleID == security.RulePromptInjection {
			return liveStreamSanitizedInjection, true, redacted
		}
		if f.RuleID != security.RuleUnicodeBidi && f.RuleID != security.RuleUnicodeTag && f.RuleID != security.RuleUnicodeZeroWidth {
			return liveStreamRedactedSecret, true, true
		}
	}
	strippedRaw, _ := security.StripIngressUnicode(text)
	stripped := normalizeSingleLine(strippedRaw)
	if stripped == "" {
		return liveStreamSanitizedGeneric, true, redacted
	}
	if transaction.CheckNoSecrets(ctx, stripped) != nil {
		return liveStreamRedactedSecret, true, true
	}
	recheck, rErr := security.AuditText(ctx, label, stripped)
	if rErr != nil {
		return liveStreamSanitizedAuditError, true, true
	}
	if !recheck.OK || len(recheck.Findings) > 0 {
		if slices.ContainsFunc(recheck.Findings, func(f security.AuditFinding) bool { return f.RuleID == security.RulePromptInjection }) {
			return liveStreamSanitizedInjection, true, redacted
		}
		return liveStreamSanitizedGeneric, true, redacted
	}
	return truncateLiveUTF8Bytes(stripped, maxLiveStreamSummaryBytes), true, redacted
}

func sanitizeLiveStreamPaths(ctx context.Context, label string, rawPaths []string) (out []string, anySan, anyRed bool) {
	for _, p := range rawPaths {
		clean, san, red := SanitizeLiveStreamText(ctx, label, p)
		anySan, anyRed = anySan || san, anyRed || red
		if clean != "" {
			out = append(out, truncateLiveUTF8Bytes(clean, maxLiveStreamPathBytes))
		}
	}
	return out, anySan, anyRed
}

func normalizeSingleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateLiveUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

func decodeLiveSnapshotChangedFiles(r dbgen.RunLiveSnapshot) []string {
	var rawList []string
	if len(r.ChangedFiles) <= 2 || json.Unmarshal(r.ChangedFiles, &rawList) != nil || len(rawList) == 0 {
		var blobs map[string]string
		if len(r.FileBlobs) > 2 && json.Unmarshal(r.FileBlobs, &blobs) == nil {
			rawList = slices.Collect(maps.Keys(blobs))
		}
	}
	out := make([]string, 0, len(rawList))
	for _, raw := range rawList {
		p := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")), "./")
		if c := path.Clean(p); p != "" && p != "." && c != "." && c != ".." && !strings.HasPrefix(c, "../") {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

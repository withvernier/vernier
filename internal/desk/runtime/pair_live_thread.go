package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

// PairSessionConfig configures a live Pair / Live Thread session.
type PairSessionConfig struct {
	RunID        int64
	TaskID       string
	TaskKey      string
	Title        string
	Part         string
	Repo         gitcheck.Repository
	Root         string
	Branch       string
	BaseSHA      string
	BaseTreeSHA  string
	AllowedPaths []string
	Holder       string
	Mode         WorkspaceMode
	Backend      SnapshotBackend
	Now          func() time.Time
}

// PairLiveThreadSession manages an active Pair / Live Thread session with unified
// two-tier sub-commit snapshots, A0 evidence tracking, 2D IFC enforcement, and
// lossless escalation into Plan / Waves.
type PairLiveThreadSession struct {
	mu           sync.Mutex
	runID        int64
	taskID       string
	taskKey      string
	title        string
	part         string
	repo         gitcheck.Repository
	root         string
	branch       string
	baseSHA      string
	baseTreeSHA  string
	allowedPaths []string
	holder       string
	mode         WorkspaceMode
	tainted      bool
	taintSource  string
	holdActive   bool
	backend      SnapshotBackend
	now          func() time.Time

	lastBlobByPath map[string]string
	writes         []WriteBlobSnapshot
	trees          []LiveTreeSnapshot
	evidence       []PairEvidenceRecord
}

// NewPairLiveThreadSession validates configuration and initializes a Pair / Live Thread session.
func NewPairLiveThreadSession(cfg PairSessionConfig) (*PairLiveThreadSession, error) {
	if cfg.RunID <= 0 {
		return nil, deskkit.Problem("Укажите положительный run_id для сессии Pair / Live Thread")
	}
	mode, err := ParsePairStartMode(cfg.Mode)
	if err != nil {
		return nil, err
	}
	if len(cfg.AllowedPaths) == 0 {
		return nil, deskkit.Problem("Укажите хотя бы один разрешённый путь (allowed_paths)")
	}
	normPaths, err := gitcheck.NormalizeScope(cfg.AllowedPaths)
	if err != nil {
		return nil, deskkit.Problem(err.Error())
	}
	baseSHA := strings.ToLower(strings.TrimSpace(cfg.BaseSHA))
	if !pairSnapshotSHARegex.MatchString(baseSHA) {
		return nil, deskkit.Problem("Укажите полный базовый SHA коммита (base_sha)")
	}
	backend := cfg.Backend
	if backend == nil {
		backend = GitSnapshotBackend{}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	part := strings.TrimSpace(cfg.Part)
	if part == "" {
		part = "R1"
	}
	return &PairLiveThreadSession{
		runID:          cfg.RunID,
		taskID:         strings.TrimSpace(cfg.TaskID),
		taskKey:        strings.TrimSpace(cfg.TaskKey),
		title:          strings.TrimSpace(cfg.Title),
		part:           part,
		repo:           cfg.Repo,
		root:           strings.TrimSpace(cfg.Root),
		branch:         strings.TrimSpace(cfg.Branch),
		baseSHA:        baseSHA,
		baseTreeSHA:    strings.ToLower(strings.TrimSpace(cfg.BaseTreeSHA)),
		allowedPaths:   normPaths,
		holder:         strings.TrimSpace(cfg.Holder),
		mode:           mode,
		backend:        backend,
		now:            nowFn,
		lastBlobByPath: make(map[string]string),
	}, nil
}

// SetTainted updates the 2D IFC taint state for the active session.
func (s *PairLiveThreadSession) SetTainted(tainted bool, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tainted = tainted
	if tainted {
		s.taintSource = strings.TrimSpace(source)
	} else {
		s.taintSource = ""
	}
}

// SetHoldActive toggles the structural hold lock protecting POSIX files during human edits.
func (s *PairLiveThreadSession) SetHoldActive(active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holdActive = active
}

// RecordWriteBlob captures a Tier-1 O(1) blob snapshot after validating scope, hold, and 2D IFC taint.
func (s *PairLiveThreadSession) RecordWriteBlob(ctx context.Context, toolCallID, relPath string, origin SnapshotOriginKind) (WriteBlobSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if origin == "" {
		origin = SnapshotOriginAgentTool
	}
	if origin == SnapshotOriginAgentTool {
		if s.holdActive {
			return WriteBlobSnapshot{}, deskkit.Problem("Запись агента заблокирована активным удержанием (hold_active=true)")
		}
		if s.tainted {
			return WriteBlobSnapshot{}, deskkit.Problem("Запись агента заблокирована политикой 2D IFC из-за активного taint")
		}
	}
	normPath, err := normalizeSingleRelFile(relPath)
	if err != nil {
		return WriteBlobSnapshot{}, err
	}
	if err := gitcheck.CheckWritePaths(s.root, s.allowedPaths, []string{normPath}); err != nil {
		return WriteBlobSnapshot{}, deskkit.Problem(err.Error())
	}
	newOID, err := s.backend.HashFileBlob(ctx, s.root, normPath)
	if err != nil {
		return WriteBlobSnapshot{}, err
	}
	prevOID := s.lastBlobByPath[normPath]
	if prevOID == "" && len(s.trees) > 0 {
		prevOID = s.trees[len(s.trees)-1].FileBlobs[normPath]
	}
	snap := WriteBlobSnapshot{
		Seq:         int64(len(s.writes) + 1),
		RunID:       s.runID,
		TaskID:      s.taskID,
		Part:        s.part,
		Repo:        s.repo.Key,
		ToolCallID:  strings.TrimSpace(toolCallID),
		FilePath:    normPath,
		PrevBlobOID: prevOID,
		NewBlobOID:  newOID,
		OriginKind:  origin,
		CreatedAt:   s.now().UTC(),
	}
	s.lastBlobByPath[normPath] = newOID
	s.writes = append(s.writes, snap)
	return snap, nil
}

// CaptureCheckpoint creates a Tier-2 WorktreeTreeSHA checkpoint pinned to refs/vernier/live/<run_id>.
func (s *PairLiveThreadSession) CaptureCheckpoint(ctx context.Context, trigger SnapshotTriggerKind, origin SnapshotOriginKind, actor SnapshotActorKind) (LiveTreeSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captureCheckpointLocked(ctx, trigger, origin, actor)
}

func (s *PairLiveThreadSession) captureCheckpointLocked(ctx context.Context, trigger SnapshotTriggerKind, origin SnapshotOriginKind, actor SnapshotActorKind) (LiveTreeSnapshot, error) {
	if !isValidSnapshotTrigger(trigger) {
		return LiveTreeSnapshot{}, deskkit.Problem(fmt.Sprintf("Недопустимый триггер чекпоинта %q", trigger))
	}
	if origin == "" {
		origin = SnapshotOriginSystemCheckpoint
	}
	if actor == "" {
		actor = SnapshotActorSystem
	}
	treeSHA, blobs, liveRef, err := s.backend.CaptureTreeCheckpoint(ctx, s.repo, s.root, s.baseSHA, s.runID)
	if err != nil {
		return LiveTreeSnapshot{}, err
	}
	parentTree := s.baseTreeSHA
	if len(s.trees) > 0 {
		parentTree = s.trees[len(s.trees)-1].TreeSHA
	}
	clonedBlobs := make(map[string]string, len(blobs))
	maps.Copy(clonedBlobs, blobs)
	snap := LiveTreeSnapshot{
		Seq:           int64(len(s.trees) + 1),
		RunID:         s.runID,
		TaskID:        s.taskID,
		Part:          s.part,
		Repo:          s.repo.Key,
		BaseSHA:       s.baseSHA,
		ParentTreeSHA: parentTree,
		TreeSHA:       treeSHA,
		LiveRef:       liveRef,
		FileBlobs:     clonedBlobs,
		TriggerKind:   trigger,
		OriginKind:    origin,
		ActorKind:     actor,
		CreatedAt:     s.now().UTC(),
	}
	s.trees = append(s.trees, snap)
	return cloneLiveTreeSnapshot(snap), nil
}

// RecordEvidence records an A0 check outcome bound to a specific tree_sha (or the latest checkpoint).
func (s *PairLiveThreadSession) RecordEvidence(ctx context.Context, rec PairEvidenceRecord) (PairEvidenceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	checkKey := strings.TrimSpace(rec.CheckKey)
	if checkKey == "" {
		return PairEvidenceRecord{}, deskkit.Problem("Укажите check_key для доказательства A0")
	}
	if err := auditPairText(ctx, "pair_evidence", rec.Summary, rec.EvidenceRef); err != nil {
		return PairEvidenceRecord{}, err
	}
	treeSHA := strings.ToLower(strings.TrimSpace(rec.TreeSHA))
	if treeSHA == "" {
		treeSHA = s.currentTreeSHALocked()
	}
	if !pairSnapshotSHARegex.MatchString(treeSHA) {
		return PairEvidenceRecord{}, deskkit.Problem("Доказательство A0 должно быть привязано к конкретному tree_sha")
	}
	out := PairEvidenceRecord{
		Seq:         int64(len(s.evidence) + 1),
		CheckKey:    checkKey,
		TreeSHA:     treeSHA,
		Passed:      rec.Passed,
		ExitCode:    rec.ExitCode,
		EvidenceRef: strings.TrimSpace(rec.EvidenceRef),
		Summary:     strings.TrimSpace(rec.Summary),
		RecordedAt:  s.now().UTC(),
	}
	s.evidence = append(s.evidence, out)
	return out, nil
}

// CheckpointDiff computes an incremental tree..tree DiffPatch between two recorded checkpoints.
// Pass fromSeq=0 to diff from base_sha (or base_tree_sha) to toSeq.
func (s *PairLiveThreadSession) CheckpointDiff(ctx context.Context, fromSeq, toSeq int64) (gitcheck.DiffPatch, error) {
	s.mu.Lock()
	toSnap, ok := s.findTreeBySeqLocked(toSeq)
	if !ok {
		s.mu.Unlock()
		return gitcheck.DiffPatch{}, deskkit.Problem(fmt.Sprintf("Чекпоинт #%d не найден", toSeq))
	}
	fromObj := s.baseSHA
	if s.baseTreeSHA != "" {
		fromObj = s.baseTreeSHA
	}
	if fromSeq > 0 {
		fromSnap, ok := s.findTreeBySeqLocked(fromSeq)
		if !ok {
			s.mu.Unlock()
			return gitcheck.DiffPatch{}, deskkit.Problem(fmt.Sprintf("Базовый чекпоинт #%d не найден", fromSeq))
		}
		fromObj = fromSnap.TreeSHA
	}
	repo := s.repo
	backend := s.backend
	s.mu.Unlock()
	return backend.TreeDiffPatch(ctx, repo, fromObj, toSnap.TreeSHA)
}

// EscalateToPlanWaves seamlessly transitions an active Pair / Live Thread session into Plan / Waves
// while preserving the full Tier-1/Tier-2 snapshot history, A0 evidence validity per tree_sha,
// and an optional WavePlan preview (Shared Convention Block + DAG layers).
func (s *PairLiveThreadSession) EscalateToPlanWaves(ctx context.Context, req PairEscalateRequest) (PairEscalationHandoff, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode != WorkspaceModePairLiveThread {
		return PairEscalationHandoff{}, deskkit.Problem("Сессия уже переведена в режим plan_waves")
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Эскалация сессии Pair / Live Thread в формальный план Plan / Waves"
	}
	if err := auditPairText(ctx, "pair_escalation_reason", reason); err != nil {
		return PairEscalationHandoff{}, err
	}
	parts, err := s.resolveEscalatedPartsLocked(ctx, req.Parts)
	if err != nil {
		return PairEscalationHandoff{}, err
	}
	wavePlan, err := s.planEscalatedWaveLocked(req.Workers, req.SharedBoundaries, parts)
	if err != nil {
		return PairEscalationHandoff{}, err
	}
	if req.CaptureCheckpoint || len(s.trees) == 0 {
		if _, err := s.captureCheckpointLocked(ctx, SnapshotTriggerModeEscalate, SnapshotOriginSystemCheckpoint, SnapshotActorOperator); err != nil {
			return PairEscalationHandoff{}, err
		}
	}

	currentTree := s.currentTreeSHALocked()
	preservedEvidence, validCount, staleCount := classifyPreservedEvidence(s.evidence, currentTree)
	writes := slices.Clone(s.writes)
	trees := make([]LiveTreeSnapshot, len(s.trees))
	for i, t := range s.trees {
		trees[i] = cloneLiveTreeSnapshot(t)
	}
	digest, err := computeEscalationSnapshotDigest(s.runID, currentTree, writes, trees, preservedEvidence)
	if err != nil {
		return PairEscalationHandoff{}, err
	}

	s.mode = WorkspaceModePlanWaves
	return PairEscalationHandoff{
		FromMode:           WorkspaceModePairLiveThread,
		ToMode:             WorkspaceModePlanWaves,
		FromSessionMode:    SessionModeForWorkspaceMode(WorkspaceModePairLiveThread),
		ToSessionMode:      SessionModeForWorkspaceMode(WorkspaceModePlanWaves),
		SourceRunID:        s.runID,
		TaskID:             s.taskID,
		TaskKey:            s.taskKey,
		Repo:               s.repo.Key,
		Root:               s.root,
		Branch:             s.branch,
		BaseSHA:            s.baseSHA,
		CurrentTreeSHA:     currentTree,
		LiveRef:            LiveSnapshotRef(s.runID),
		EscalatedAt:        s.now().UTC(),
		Reason:             reason,
		Tainted:            s.tainted,
		TaintSource:        s.taintSource,
		Invariants:         DefaultModeInvariants(WorkspaceModePlanWaves),
		AllowedPaths:       slices.Clone(s.allowedPaths),
		Parts:              parts,
		WavePlan:           wavePlan,
		WriteSnapshots:     writes,
		TreeSnapshots:      trees,
		Evidence:           preservedEvidence,
		ValidEvidenceCount: validCount,
		StaleEvidenceCount: staleCount,
		SnapshotDigest:     digest,
	}, nil
}

// CleanupLiveRef removes the ephemeral refs/vernier/live/<run_id> ref after session completion or abort.
func (s *PairLiveThreadSession) CleanupLiveRef(ctx context.Context) error {
	s.mu.Lock()
	root, runID, backend := s.root, s.runID, s.backend
	s.mu.Unlock()
	return backend.GarbageCollectLiveRef(ctx, root, runID)
}

// Snapshot returns a thread-safe deep copy of the session state.
func (s *PairLiveThreadSession) Snapshot() PairLiveThreadState {
	s.mu.Lock()
	defer s.mu.Unlock()
	trees := make([]LiveTreeSnapshot, len(s.trees))
	for i, t := range s.trees {
		trees[i] = cloneLiveTreeSnapshot(t)
	}
	return PairLiveThreadState{
		RunID:          s.runID,
		TaskID:         s.taskID,
		TaskKey:        s.taskKey,
		Part:           s.part,
		Mode:           s.mode,
		SessionMode:    SessionModeForWorkspaceMode(s.mode),
		Invariants:     DefaultModeInvariants(s.mode),
		BaseSHA:        s.baseSHA,
		CurrentTreeSHA: s.currentTreeSHALocked(),
		LiveRef:        LiveSnapshotRef(s.runID),
		AllowedPaths:   slices.Clone(s.allowedPaths),
		Tainted:        s.tainted,
		TaintSource:    s.taintSource,
		HoldActive:     s.holdActive,
		WriteSnapshots: slices.Clone(s.writes),
		TreeSnapshots:  trees,
		Evidence:       slices.Clone(s.evidence),
	}
}

func (s *PairLiveThreadSession) currentTreeSHALocked() string {
	if len(s.trees) > 0 {
		return s.trees[len(s.trees)-1].TreeSHA
	}
	return s.baseTreeSHA
}

func (s *PairLiveThreadSession) findTreeBySeqLocked(seq int64) (LiveTreeSnapshot, bool) {
	for _, snap := range s.trees {
		if snap.Seq == seq {
			return snap, true
		}
	}
	return LiveTreeSnapshot{}, false
}

func (s *PairLiveThreadSession) resolveEscalatedPartsLocked(ctx context.Context, raw []PairEscalatedPartSpec) ([]PairEscalatedPartSpec, error) {
	if len(raw) == 0 {
		text := s.title
		if text == "" {
			text = "Продолжение сессии Pair / Live Thread"
		}
		return []PairEscalatedPartSpec{{
			Key:   "R1",
			Text:  text,
			Paths: slices.Clone(s.allowedPaths),
		}}, nil
	}
	return normalizeEscalationParts(ctx, raw)
}

func (s *PairLiveThreadSession) planEscalatedWaveLocked(workers []WaveWorkerSpec, sharedBoundaries []string, parts []PairEscalatedPartSpec) (*WavePlanResponse, error) {
	if len(workers) == 0 {
		return nil, nil
	}
	parentCeiling := collectEscalationScopeCeiling(s.allowedPaths, parts)
	for idx, w := range workers {
		role := strings.TrimSpace(w.Role)
		if role == "" {
			role = "wave_worker"
		}
		if role == "quarantine_spoke" {
			continue
		}
		norm, err := gitcheck.NormalizeScope(w.AllowedPaths)
		if err != nil {
			return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
		}
		if err := checkWorkerPaths(idx, norm, parentCeiling); err != nil {
			return nil, err
		}
	}
	planned, err := PlanWave(WavePlanRequest{
		TaskKey:          s.taskKey,
		Part:             s.part,
		ParentScope:      parentCeiling,
		SharedBoundaries: sharedBoundaries,
		Workers:          workers,
	})
	if err != nil {
		return nil, err
	}
	return &planned, nil
}

func collectEscalationScopeCeiling(base []string, parts []PairEscalatedPartSpec) []string {
	merged := make([]string, 0, len(base))
	merged = append(merged, base...)
	for _, p := range parts {
		merged = append(merged, p.Paths...)
	}
	norm, err := gitcheck.NormalizeScope(merged)
	if err != nil {
		return slices.Clone(base)
	}
	return norm
}

func normalizeEscalationParts(ctx context.Context, parts []PairEscalatedPartSpec) ([]PairEscalatedPartSpec, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]PairEscalatedPartSpec, 0, len(parts))
	seenKeys := make(map[string]bool, len(parts))
	for i, part := range parts {
		key := strings.TrimSpace(part.Key)
		if key == "" {
			key = fmt.Sprintf("R%d", i+1)
		}
		if seenKeys[key] {
			return nil, deskkit.Problem(fmt.Sprintf("Дублируется ключ части плана %q", key))
		}
		seenKeys[key] = true
		text := strings.TrimSpace(part.Text)
		if text == "" {
			return nil, deskkit.Problem(fmt.Sprintf("Часть %s: укажите критерий выполнения", key))
		}
		if err := auditPairText(ctx, "pair_escalation_part", text); err != nil {
			return nil, err
		}
		if len(part.Paths) == 0 {
			return nil, deskkit.Problem(fmt.Sprintf("Часть %s: укажите непустой список paths", key))
		}
		normPaths, err := gitcheck.NormalizeScope(part.Paths)
		if err != nil {
			return nil, deskkit.Problem(fmt.Sprintf("Часть %s: %s", key, err.Error()))
		}
		out = append(out, PairEscalatedPartSpec{
			Key:            key,
			Text:           text,
			Paths:          normPaths,
			Depends:        slices.Clone(part.Depends),
			RequiredChecks: slices.Clone(part.RequiredChecks),
		})
	}
	return out, nil
}

func classifyPreservedEvidence(records []PairEvidenceRecord, currentTree string) ([]PairPreservedEvidence, int, int) {
	out := make([]PairPreservedEvidence, len(records))
	validCount, staleCount := 0, 0
	for i, rec := range records {
		valid := currentTree != "" && rec.TreeSHA == currentTree && rec.Passed
		reason := ""
		switch {
		case !rec.Passed:
			reason = "проверка A0 завершилась неуспешно"
			staleCount++
		case currentTree == "" || rec.TreeSHA != currentTree:
			reason = fmt.Sprintf("устарело: привязано к tree %s, текущее дерево %s (требуется перепроверка A0)", shortPairSHA(rec.TreeSHA), shortPairSHA(currentTree))
			staleCount++
		default:
			validCount++
		}
		out[i] = PairPreservedEvidence{
			Record:              rec,
			ValidForCurrentTree: valid,
			StaleReason:         reason,
		}
	}
	return out, validCount, staleCount
}

func computeEscalationSnapshotDigest(runID int64, currentTree string, writes []WriteBlobSnapshot, trees []LiveTreeSnapshot, evidence []PairPreservedEvidence) (string, error) {
	payload := struct {
		RunID       int64                   `json:"run_id"`
		CurrentTree string                  `json:"current_tree"`
		Writes      []WriteBlobSnapshot     `json:"writes"`
		Trees       []LiveTreeSnapshot      `json:"trees"`
		Evidence    []PairPreservedEvidence `json:"evidence"`
	}{
		RunID:       runID,
		CurrentTree: currentTree,
		Writes:      writes,
		Trees:       trees,
		Evidence:    evidence,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

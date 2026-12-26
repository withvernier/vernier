package hooks

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/coordinator"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
	"vernier/internal/security"
)

const (
	SnapshotTriggerTestRun                                  = "test_run"
	SnapshotTriggerEvalCheck                                = "eval_check"
	SnapshotTriggerPreSubmit                                = "pre_submit"
	SnapshotOriginAgentObserved                             = "agent_observed"
	SnapshotOriginBlindEdit                                 = "blind_edit"
	SnapshotOriginNotObserved                               = "not_observed"
	SnapshotActorAgent                                      = "agent"
	SnapshotActorWorker                                     = "worker"
	SnapshotCoverageFull                                    = hook.LedgerCoverageFull
	SnapshotCoveragePartial                                 = "partial"
	SnapshotCoveragePartialNoReads                          = hook.LedgerCoveragePartialNoReads
	SnapshotCoverageNotObserved                             = "not_observed"
	localWriteBlobTimeout, remoteWriteBlobTimeout           = 1500 * time.Millisecond, 4 * time.Second
	localLiveCheckpointTimeout, remoteLiveCheckpointTimeout = 5 * time.Second, 10 * time.Second
)

// WriteBlobSnapshotRequest matches POST /api/runs/{id}/snapshots/blobs.
type WriteBlobSnapshotRequest struct {
	Seq         int64  `json:"seq,omitempty"`
	ToolCallID  string `json:"tool_call_id,omitempty"`
	FilePath    string `json:"file_path"`
	PrevBlobOID string `json:"prev_blob_oid,omitempty"`
	NewBlobOID  string `json:"new_blob_oid,omitempty"`
	OriginKind  string `json:"origin_kind,omitempty"`
	Deleted     bool   `json:"deleted,omitempty"`
}

// WriteBlobSnapshotRecord matches the JSON response of POST /api/runs/{id}/snapshots/blobs.
type WriteBlobSnapshotRecord struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	TaskID      string    `json:"task_id"`
	Part        string    `json:"part"`
	Repo        string    `json:"repo"`
	Seq         int64     `json:"seq"`
	ToolCallID  string    `json:"tool_call_id,omitempty"`
	FilePath    string    `json:"file_path"`
	PrevBlobOID string    `json:"prev_blob_oid,omitempty"`
	NewBlobOID  string    `json:"new_blob_oid,omitempty"`
	OriginKind  string    `json:"origin_kind"`
	CreatedAt   time.Time `json:"created_at"`
}

// LiveSnapshotRequest matches POST /api/runs/{id}/snapshots.
type LiveSnapshotRequest struct {
	Seq           int64             `json:"seq,omitempty"`
	BaseSHA       string            `json:"base_sha,omitempty"`
	ParentTreeSHA string            `json:"parent_tree_sha,omitempty"`
	TreeSHA       string            `json:"tree_sha,omitempty"`
	FileBlobs     map[string]string `json:"file_blobs,omitempty"`
	TriggerKind   string            `json:"trigger_kind,omitempty"`
	OriginKind    string            `json:"origin_kind,omitempty"`
	ActorKind     string            `json:"actor_kind,omitempty"`
}

// LiveSnapshotRecord matches the JSON response of POST /api/runs/{id}/snapshots.
type LiveSnapshotRecord struct {
	ID            int64             `json:"id"`
	RunID         int64             `json:"run_id"`
	TaskID        string            `json:"task_id"`
	Part          string            `json:"part"`
	Repo          string            `json:"repo"`
	Seq           int64             `json:"seq"`
	BaseSHA       string            `json:"base_sha,omitempty"`
	ParentTreeSHA string            `json:"parent_tree_sha,omitempty"`
	TreeSHA       string            `json:"tree_sha"`
	FileBlobs     map[string]string `json:"file_blobs"`
	TriggerKind   string            `json:"trigger_kind"`
	OriginKind    string            `json:"origin_kind"`
	ActorKind     string            `json:"actor_kind"`
	Ref           string            `json:"ref,omitempty"`
	RefOID        string            `json:"ref_oid,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
}

// PostToolSnapshotOptions supplies optional provenance hints for Level-1 PostToolUse snapshots.
type PostToolSnapshotOptions struct {
	ToolCallID string
	OriginKind string
	BlindPaths map[string]bool
}

// PostToolSnapshotReport summarizes a best-effort Level-1 PostToolUse write-blob capture.
type PostToolSnapshotReport struct {
	RunID             int64                     `json:"run_id,omitempty"`
	Coverage          string                    `json:"coverage"`
	Recorded          []WriteBlobSnapshotRecord `json:"recorded,omitempty"`
	Skipped           []string                  `json:"skipped,omitempty"`
	Errors            []string                  `json:"errors,omitempty"`
	CheckpointTrigger string                    `json:"checkpoint_trigger,omitempty"`
}

// LiveCheckpointReport summarizes a Level-2 WorktreeTreeSHA checkpoint capture (Stop-gate / trigger).
type LiveCheckpointReport struct {
	RunID       int64               `json:"run_id,omitempty"`
	TriggerKind string              `json:"trigger_kind,omitempty"`
	Coverage    string              `json:"coverage"`
	Captured    bool                `json:"captured"`
	Snapshot    *LiveSnapshotRecord `json:"snapshot,omitempty"`
	LocalRef    string              `json:"local_ref,omitempty"`
	LocalRefOID string              `json:"local_ref_oid,omitempty"`
	Err         error               `json:"-"`
}

// SnapshotClient implements Level-1 O(1) PostToolUse blob hashing and Level-2 WorktreeTreeSHA
// checkpoints for agent hooks (ADR-0063 §3), supporting both local Desk and remote C1 servers.
type SnapshotClient struct {
	Desk              deskclient.Client
	Backend           gitcheck.SnapshotBackend
	WriteTimeout      time.Duration
	CheckpointTimeout time.Duration
	ActorKind         string
}

// NewSnapshotClient creates a SnapshotClient backed by c and backend (defaulting to GitSnapshotBackend).
func NewSnapshotClient(c deskclient.Client, backend gitcheck.SnapshotBackend) *SnapshotClient {
	return &SnapshotClient{Desk: c, Backend: backend}
}
func (s *SnapshotClient) backend() gitcheck.SnapshotBackend {
	if s != nil && s.Backend != nil {
		return s.Backend
	}
	return gitcheck.DefaultSnapshotBackend
}
func (s *SnapshotClient) deskReady() bool {
	return s != nil && s.Desk.ConfigErr == nil && strings.TrimSpace(s.Desk.EffectiveBaseURL()) != ""
}
func (s *SnapshotClient) actorKind() string {
	if s != nil && strings.TrimSpace(s.ActorKind) == SnapshotActorWorker {
		return SnapshotActorWorker
	}
	return SnapshotActorAgent
}
func (s *SnapshotClient) effectiveTimeout(checkpoint bool) time.Duration {
	if s != nil {
		if d := map[bool]time.Duration{true: s.CheckpointTimeout, false: s.WriteTimeout}[checkpoint]; d > 0 {
			return d
		}
		if s.Desk.IsRemote() {
			return map[bool]time.Duration{true: remoteLiveCheckpointTimeout, false: remoteWriteBlobTimeout}[checkpoint]
		}
	}
	return map[bool]time.Duration{true: localLiveCheckpointTimeout, false: localWriteBlobTimeout}[checkpoint]
}

func postSnapshotJSON[Out any](ctx context.Context, s *SnapshotClient, runID int64, suffix string, checkpoint bool, payload any) (Out, error) {
	var out Out
	if !s.deskReady() {
		return out, errors.New("клиент vrn-desk недоступен для записи снимка")
	}
	if runID <= 0 {
		return out, gitcheck.ErrSnapshotInvalidRunID
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}
	opCtx, cancel := context.WithTimeout(ctx, s.effectiveTimeout(checkpoint))
	defer cancel()
	return out, s.Desk.RequestWithProblem(opCtx, http.MethodPost, fmt.Sprintf("/api/runs/%d/%s", runID, suffix), raw, &out)
}

// RecordWriteBlob sends one Level-1 write-blob snapshot request to POST /api/runs/{id}/snapshots/blobs.
func (s *SnapshotClient) RecordWriteBlob(ctx context.Context, runID int64, req WriteBlobSnapshotRequest) (WriteBlobSnapshotRecord, error) {
	if err := validateWriteBlobRequest(ctx, &req); err != nil {
		return WriteBlobSnapshotRecord{}, err
	}
	return postSnapshotJSON[WriteBlobSnapshotRecord](ctx, s, runID, "snapshots/blobs", false, req)
}

// CaptureLiveSnapshot sends one Level-2 live checkpoint request to POST /api/runs/{id}/snapshots.
func (s *SnapshotClient) CaptureLiveSnapshot(ctx context.Context, runID int64, req LiveSnapshotRequest) (LiveSnapshotRecord, error) {
	if err := validateLiveSnapshotRequest(ctx, &req, s.actorKind()); err != nil {
		return LiveSnapshotRecord{}, err
	}
	return postSnapshotJSON[LiveSnapshotRecord](ctx, s, runID, "snapshots", true, req)
}

// RecordPostToolWriteBlobs performs Level-1 O(1) blob hashing for files written in a PostToolUse
// event and posts them best-effort to vrn-desk with honest coverage and secret/path filtering.
func (s *SnapshotClient) RecordPostToolWriteBlobs(ctx context.Context, binding *RunBinding, workDir string, ev hook.HookEvent, tracker *hook.TrajectoryTracker, opts PostToolSnapshotOptions) PostToolSnapshotReport {
	baseCov := inferHookSnapshotCoverage(tracker)
	rep := PostToolSnapshotReport{Coverage: baseCov, CheckpointTrigger: ClassifyHookCheckpointTrigger(ev.Command)}
	if binding != nil && binding.RunID > 0 {
		rep.RunID = binding.RunID
	}
	if binding == nil || binding.RunID <= 0 || binding.HoldActive || !s.deskReady() {
		rep.Coverage = SnapshotCoverageNotObserved
		return rep
	}
	rawTargets := extractPostToolWriteTargets(ev)
	if !ev.ToolSucceeded || len(rawTargets) == 0 {
		return rep
	}
	root, rawRoot := resolveSnapshotWorktreeRoot(workDir, binding)
	if root == "" {
		rep.Coverage = SnapshotCoverageNotObserved
		rep.Errors = append(rep.Errors, "не определён каталог рабочего дерева для blob-снимка")
		return rep
	}
	toolCallID := strings.TrimSpace(opts.ToolCallID)
	if hasSnapshotSecret(ctx, toolCallID) {
		rep.Errors, toolCallID = append(rep.Errors, "tool_call_id отклонён проверкой секретов"), ""
	}
	seen, attempted, failed := make(map[string]bool, len(rawTargets)), 0, 0
	for _, raw := range rawTargets {
		relPath, valid := normalizeHookSnapshotRelPath(workDir, root, rawRoot, raw)
		if !valid {
			rep.Skipped = append(rep.Skipped, strings.TrimSpace(raw))
			continue
		}
		if seen[relPath] {
			continue
		}
		seen[relPath] = true
		if isUnsafeSnapshotPath(ctx, relPath) {
			rep.Skipped = append(rep.Skipped, relPath)
			continue
		}
		attempted++
		rec, skipped, err := s.recordOneWriteBlob(ctx, binding, root, relPath, toolCallID, baseCov, opts)
		switch {
		case skipped:
			attempted--
			rep.Skipped = append(rep.Skipped, relPath)
		case err != nil:
			failed++
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", relPath, err))
		default:
			rep.Recorded = append(rep.Recorded, rec)
		}
	}
	if attempted > 0 && failed > 0 {
		rep.Coverage = map[bool]string{true: SnapshotCoveragePartial, false: SnapshotCoverageNotObserved}[len(rep.Recorded) > 0]
	}
	return rep
}

func (s *SnapshotClient) recordOneWriteBlob(ctx context.Context, binding *RunBinding, root, relPath, toolCallID, baseCov string, opts PostToolSnapshotOptions) (WriteBlobSnapshotRecord, bool, error) {
	opCtx, cancel := context.WithTimeout(ctx, s.effectiveTimeout(false))
	defer cancel()
	origin := strings.TrimSpace(opts.OriginKind)
	if !isAllowedAgentSnapshotOrigin(origin) {
		origin = map[bool]string{true: SnapshotOriginBlindEdit, false: SnapshotOriginAgentObserved}[baseCov == SnapshotCoverageFull && opts.BlindPaths[relPath]]
	}
	req := WriteBlobSnapshotRequest{ToolCallID: toolCallID, FilePath: relPath, OriginKind: origin}
	oid, err := s.backend().HashFileBlob(opCtx, root, relPath)
	switch {
	case err == nil:
		req.NewBlobOID = oid
	case errors.Is(err, os.ErrNotExist):
		req.Deleted, req.PrevBlobOID = true, resolveSnapshotPrevBlobOID(opCtx, root, binding.HeadSHA, relPath)
	case errors.Is(err, gitcheck.ErrSnapshotSymlink), errors.Is(err, gitcheck.ErrSnapshotInvalidPath):
		return WriteBlobSnapshotRecord{}, true, nil
	default:
		return WriteBlobSnapshotRecord{}, false, err
	}
	rec, err := s.RecordWriteBlob(opCtx, binding.RunID, req)
	return rec, false, err
}

// CaptureLiveCheckpoint computes a Level-2 WorktreeTreeSHA checkpoint, pins refs/vernier/live/<run_id>,
// filters sensitive file_blobs keys, and persists the run_live_snapshot row in vrn-desk.
func (s *SnapshotClient) CaptureLiveCheckpoint(ctx context.Context, binding *RunBinding, workDir, triggerKind string, tracker *hook.TrajectoryTracker) LiveCheckpointReport {
	trigger := strings.TrimSpace(triggerKind)
	rep := LiveCheckpointReport{TriggerKind: trigger, Coverage: inferHookSnapshotCoverage(tracker)}
	fail := func(err error) LiveCheckpointReport {
		rep.Coverage, rep.Err = SnapshotCoverageNotObserved, err
		return rep
	}
	if binding == nil || binding.RunID <= 0 {
		return fail(gitcheck.ErrSnapshotInvalidRunID)
	}
	if binding.HoldActive {
		return fail(errors.New("активен hold запуска: агентский чекпоинт пропущен"))
	}
	rep.RunID = binding.RunID
	if !isAllowedAgentSnapshotTrigger(trigger) {
		return fail(fmt.Errorf("недопустимый trigger_kind для агентского чекпоинта: %q", trigger))
	}
	if !s.deskReady() {
		return fail(errors.New("клиент vrn-desk недоступен для записи чекпоинта"))
	}
	root, _ := resolveSnapshotWorktreeRoot(workDir, binding)
	if root == "" {
		return fail(errors.New("не определён каталог рабочего дерева для чекпоинта"))
	}
	opCtx, cancel := context.WithTimeout(ctx, s.effectiveTimeout(true))
	defer cancel()
	cp, err := s.backend().CaptureLiveCheckpoint(opCtx, root, binding.RunID)
	if err != nil {
		return fail(err)
	}
	rep.LocalRef, rep.LocalRefOID = cp.Ref, cp.RefOID
	rec, err := s.CaptureLiveSnapshot(opCtx, binding.RunID, LiveSnapshotRequest{
		BaseSHA: cmp.Or(cp.BaseSHA, strings.TrimSpace(binding.HeadSHA)), ParentTreeSHA: cp.ParentTreeSHA, TreeSHA: cp.TreeSHA,
		FileBlobs: filterSafeSnapshotFileBlobs(opCtx, cp.FileBlobs), TriggerKind: trigger, OriginKind: SnapshotOriginAgentObserved, ActorKind: s.actorKind(),
	})
	if err != nil {
		return fail(err)
	}
	rep.Captured, rep.Snapshot = true, &rec
	return rep
}

// CaptureStopGateCheckpoint captures a Level-2 WorktreeTreeSHA checkpoint for a Stop-gate run.
func (s *SnapshotClient) CaptureStopGateCheckpoint(ctx context.Context, binding *RunBinding, workDir string, _ hook.StopGateReport, tracker *hook.TrajectoryTracker) LiveCheckpointReport {
	return s.CaptureLiveCheckpoint(ctx, binding, workDir, SnapshotTriggerEvalCheck, tracker)
}

// RecordPostToolWriteSnapshot is the convenience hook entry point for Level-1 O(1) blob snapshots.
func RecordPostToolWriteSnapshot(ctx context.Context, c deskclient.Client, binding *RunBinding, workDir string, ev hook.HookEvent, tracker *hook.TrajectoryTracker) PostToolSnapshotReport {
	return NewSnapshotClient(c, nil).RecordPostToolWriteBlobs(ctx, binding, workDir, ev, tracker, PostToolSnapshotOptions{})
}

// ReportStopGateSnapshot is the convenience hook entry point for Level-2 Stop-gate checkpoints.
func ReportStopGateSnapshot(ctx context.Context, c deskclient.Client, binding *RunBinding, workDir string, report hook.StopGateReport, tracker *hook.TrajectoryTracker) LiveCheckpointReport {
	return NewSnapshotClient(c, nil).CaptureStopGateCheckpoint(ctx, binding, workDir, report, tracker)
}

// ClassifyHookCheckpointTrigger deterministically classifies whether a shell command corresponds
// to a Level-2 checkpoint trigger: pre_submit, eval_check, or test_run.
func ClassifyHookCheckpointTrigger(cmd string) string {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return ""
	}
	var hasPre, hasEval bool
	if parsed, err := hook.TokenizeShell(trimmed); err == nil {
		for _, sc := range parsed {
			subs, uErr := hook.UnwrapCommand(sc)
			if uErr != nil {
				subs = []hook.ShellCommand{sc}
			}
			for _, sub := range subs {
				pre, eval := classifyVRNCommandArgs(sub.Args)
				hasPre, hasEval = hasPre || pre, hasEval || eval
			}
		}
	}
	switch {
	case hasPre:
		return SnapshotTriggerPreSubmit
	case hasEval:
		return SnapshotTriggerEvalCheck
	case coordinator.IsTestCommand(trimmed):
		return SnapshotTriggerTestRun
	default:
		return ""
	}
}

func classifyVRNCommandArgs(args []string) (isPreSubmit, isEvalCheck bool) {
	vrnArgs := unwrapVRNCommandArgs(args)
	if len(vrnArgs) == 0 || slices.Contains(vrnArgs, "-h") || slices.Contains(vrnArgs, "--help") {
		return false, false
	}
	var pos []string
	for i := 0; i < len(vrnArgs) && len(pos) < 3; i++ {
		if slices.Contains([]string{"-port", "--port", "-dir", "--dir", "-host", "--host", "-token", "--token"}, vrnArgs[i]) {
			i++
		} else if !strings.HasPrefix(vrnArgs[i], "-") {
			pos = append(pos, strings.ToLower(vrnArgs[i]))
		}
	}
	if len(pos) < 2 || pos[0] != "agent" {
		return false, false
	}
	return pos[1] == "submit", pos[1] == "evaluate" || pos[1] == "eval" || pos[1] == "test-guard" || pos[1] == "check" ||
		(len(pos) >= 3 && ((pos[1] == "arch" && pos[2] == "check") || (pos[1] == "spec" && pos[2] == "validate")))
}

func unwrapVRNCommandArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	switch strings.ToLower(filepath.Base(args[0])) {
	case "vrn":
		return args[1:]
	case "vrn-agent":
		return append([]string{"agent"}, args[1:]...)
	case "go":
		for i := 2; len(args) >= 3 && args[1] == "run" && i < len(args); i++ {
			if strings.HasPrefix(args[i], "-") {
				continue
			}
			pkg := strings.TrimPrefix(filepath.ToSlash(args[i]), "./")
			if pkg == "cmd/vrn" || strings.HasSuffix(pkg, "/cmd/vrn") {
				return args[i+1:]
			}
			if pkg == "cmd/vrn-agent" || strings.HasSuffix(pkg, "/cmd/vrn-agent") {
				return append([]string{"agent"}, args[i+1:]...)
			}
			break
		}
	}
	return nil
}

func extractPostToolWriteTargets(ev hook.HookEvent) (out []string) {
	if len(ev.FilePaths) > 0 && !workflow.IsReadOnlyToolName(ev.ToolName) {
		out = append(out, ev.FilePaths...)
	}
	if cmd := strings.TrimSpace(ev.Command); cmd != "" {
		_, writes := coordinator.ClassifyShellCommand(cmd)
		out = append(out, writes...)
	}
	return out
}

func resolveSnapshotWorktreeRoot(workDir string, binding *RunBinding) (canonical, raw string) {
	var root string
	if binding != nil {
		root = strings.TrimSpace(binding.Root)
	}
	for _, dir := range []string{root, strings.TrimSpace(workDir)} {
		if dir == "" {
			continue
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		dir = filepath.Clean(dir)
		if norm := workflow.NormalizeHookHintPath(dir); norm != "" {
			if info, err := os.Stat(norm); err == nil && info.IsDir() {
				return norm, dir
			}
		}
	}
	return "", ""
}

// normalizeHookSnapshotRelPath computes a worktree-relative POSIX path without following symlinks.
func normalizeHookSnapshotRelPath(workDir, root, rawRoot, raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" || strings.ContainsAny(p, "\\\x00\r\n") {
		return "", false
	}
	if !filepath.IsAbs(p) {
		base := root
		if normWD := workflow.NormalizeHookHintPath(workDir); normWD != "" && workflow.SameOrChildPath(root, normWD) {
			base = normWD
		}
		p = filepath.Join(base, filepath.FromSlash(p))
	}
	cleanAbs := filepath.Clean(p)
	rel, err := filepath.Rel(root, cleanAbs)
	if (err != nil || strings.HasPrefix(rel, "..")) && rawRoot != "" && rawRoot != root {
		if alt, altErr := filepath.Rel(rawRoot, cleanAbs); altErr == nil && !strings.HasPrefix(alt, "..") {
			rel, err = alt, nil
		}
	}
	if err != nil {
		return "", false
	}
	return cleanSnapshotRelPath(rel)
}

func cleanSnapshotRelPath(raw string) (string, bool) {
	slashed := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.TrimSpace(raw))), "./")
	if slashed == "" || slashed == "." || strings.HasPrefix(slashed, "/") {
		return "", false
	}
	for seg := range strings.SplitSeq(slashed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") {
			return "", false
		}
	}
	return slashed, true
}

func inferHookSnapshotCoverage(tracker *hook.TrajectoryTracker) string {
	if tracker != nil {
		if cov := strings.TrimSpace(tracker.Snapshot().Coverage); cov == hook.LedgerCoverageFull || cov == hook.LedgerCoveragePartialNoReads {
			return cov
		}
	}
	return SnapshotCoverageNotObserved
}
func resolveSnapshotPrevBlobOID(ctx context.Context, root, baseSHA, relPath string) string {
	for _, rev := range []string{"HEAD", strings.TrimSpace(baseSHA)} {
		if rev == "" {
			continue
		}
		if out, err := workflow.RunGitCommandOutput(ctx, root, "rev-parse", "--verify", "--quiet", rev+":"+relPath); err == nil {
			if oid := strings.ToLower(strings.TrimSpace(string(out))); isValidSnapshotOID(oid) {
				return oid
			}
		}
	}
	return ""
}
func hasSnapshotSecret(ctx context.Context, s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	has, _, err := security.HasSecrets(ctx, s)
	return err != nil || has
}
func isUnsafeSnapshotPath(ctx context.Context, relPath string) bool {
	_, blocked := hook.CheckSensitivePath(relPath)
	return blocked || hasSnapshotSecret(ctx, relPath)
}
func filterSafeSnapshotFileBlobs(ctx context.Context, in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for rel, oid := range in {
		clean, ok := cleanSnapshotRelPath(rel)
		if normOID := strings.ToLower(strings.TrimSpace(oid)); ok && isValidSnapshotOID(normOID) && !isUnsafeSnapshotPath(ctx, clean) {
			out[clean] = normOID
		}
	}
	return out
}

func validateWriteBlobRequest(ctx context.Context, req *WriteBlobSnapshotRequest) error {
	if req == nil || req.Seq < 0 {
		return errors.New("некорректный запрос blob-снимка")
	}
	clean, ok := cleanSnapshotRelPath(req.FilePath)
	if !ok || strings.ContainsAny(req.FilePath, "\\\x00\r\n") {
		return gitcheck.ErrSnapshotInvalidPath
	}
	req.FilePath, req.ToolCallID = clean, strings.TrimSpace(req.ToolCallID)
	if isUnsafeSnapshotPath(ctx, clean) || hasSnapshotSecret(ctx, req.ToolCallID) {
		return errors.New("чувствительный путь или секрет запрещён в blob-снимке")
	}
	req.PrevBlobOID, req.NewBlobOID = strings.ToLower(strings.TrimSpace(req.PrevBlobOID)), strings.ToLower(strings.TrimSpace(req.NewBlobOID))
	if (req.PrevBlobOID != "" && !isValidSnapshotOID(req.PrevBlobOID)) || (req.NewBlobOID != "" && !isValidSnapshotOID(req.NewBlobOID)) {
		return errors.New("некорректный Git blob OID")
	}
	if req.Deleted && req.NewBlobOID != "" {
		return errors.New("при deleted=true поле new_blob_oid должно быть пустым")
	}
	if req.OriginKind = cmp.Or(strings.TrimSpace(req.OriginKind), SnapshotOriginAgentObserved); !isAllowedAgentSnapshotOrigin(req.OriginKind) {
		return fmt.Errorf("недопустимый origin_kind для агентского снимка: %q", req.OriginKind)
	}
	return nil
}

func validateLiveSnapshotRequest(ctx context.Context, req *LiveSnapshotRequest, defaultActor string) error {
	if req == nil || req.Seq < 0 {
		return errors.New("некорректный запрос чекпоинта")
	}
	req.TriggerKind = strings.TrimSpace(req.TriggerKind)
	req.OriginKind = cmp.Or(strings.TrimSpace(req.OriginKind), SnapshotOriginAgentObserved)
	req.ActorKind = cmp.Or(strings.TrimSpace(req.ActorKind), defaultActor)
	if !isAllowedAgentSnapshotTrigger(req.TriggerKind) || !isAllowedAgentSnapshotOrigin(req.OriginKind) || (req.ActorKind != SnapshotActorAgent && req.ActorKind != SnapshotActorWorker) {
		return errors.New("недопустимые метаданные агентского чекпоинта")
	}
	for _, ptr := range []*string{&req.TreeSHA, &req.BaseSHA, &req.ParentTreeSHA} {
		if *ptr = strings.ToLower(strings.TrimSpace(*ptr)); *ptr != "" && !isValidSnapshotOID(*ptr) {
			return errors.New("некорректный Git OID в запросе чекпоинта")
		}
	}
	req.FileBlobs = filterSafeSnapshotFileBlobs(ctx, req.FileBlobs)
	return nil
}

func isAllowedAgentSnapshotTrigger(t string) bool {
	return t == SnapshotTriggerTestRun || t == SnapshotTriggerEvalCheck || t == SnapshotTriggerPreSubmit
}
func isAllowedAgentSnapshotOrigin(o string) bool {
	return o == SnapshotOriginAgentObserved || o == SnapshotOriginBlindEdit || o == SnapshotOriginNotObserved
}
func isValidSnapshotOID(oid string) bool {
	_, err := hex.DecodeString(oid)
	return (len(oid) == 40 || len(oid) == 64) && err == nil
}

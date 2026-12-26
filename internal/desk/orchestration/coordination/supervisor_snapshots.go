package coordination

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

const (
	supervisorSnapshotBlobTimeout       = 5 * time.Second
	supervisorSnapshotCheckpointTimeout = 15 * time.Second
	snapshotTriggerTestRun              = "test_run"
	snapshotTriggerEvalCheck            = "eval_check"
	snapshotTriggerPreSubmit            = "pre_submit"
	snapshotOriginAgentObserved         = "agent_observed"
	snapshotOriginBlindEdit             = "blind_edit"
	snapshotActorWorker                 = "worker"
)

// SnapshotStats reports PII-free operational snapshot coverage and capture counts for a dispatch.
type SnapshotStats struct {
	Coverage                                           string
	BlobRecorded, BlobErrors, LiveRecorded, LiveErrors int
}

// WithSupervisorSnapshotBackend overrides the SnapshotBackend used by DeskCoordinatorSupervisor
// for Level-1 O(1) blob snapshots and Level-2 live checkpoints.
func WithSupervisorSnapshotBackend(backend gitcheck.SnapshotBackend) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if s == nil {
			return
		}
		reg := s.telemetryReg()
		reg.mu.Lock()
		reg.snapshotBackend = backend
		reg.mu.Unlock()
	}
}

func (s *DeskCoordinatorSupervisor) snapshotBackend() gitcheck.SnapshotBackend {
	if s == nil {
		return gitcheck.DefaultSnapshotBackend
	}
	reg := s.telemetryReg()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return cmp.Or(reg.snapshotBackend, gitcheck.DefaultSnapshotBackend)
}

func (s *DeskCoordinatorSupervisor) snapshotService() *deskruntime.SnapshotService {
	if s == nil || s.app == nil || s.app.DB == nil {
		return nil
	}
	var lookup func(string, string) (gitcheck.Repository, bool)
	if s.app.BranchResolver != nil {
		lookup = s.app.RepoForBranch
	}
	return &deskruntime.SnapshotService{DB: s.app.DB, Backend: s.snapshotBackend(), RepoLookup: lookup}
}

// SnapshotStats returns the current snapshot coverage and recorded counters for ad.
func (ad *ActiveDispatch) SnapshotStats() SnapshotStats {
	if ad == nil || ad.telemetry == nil || ad.telemetry.snapshots == nil {
		return SnapshotStats{Coverage: coordinator.LedgerCoverageNone}
	}
	tr := ad.telemetry.snapshots
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return SnapshotStats{tr.coverage, tr.blobRecorded, tr.blobErrors, tr.liveRecorded, tr.liveErrors}
}

type snapshotCallState struct {
	callID, toolName, action, command string
	paths                             []string
	preSubmitFired, postHandled       bool
}

type dispatchSnapshotTracker struct {
	mu, ioMu                                           sync.Mutex
	coverage                                           string
	calls                                              map[string]*snapshotCallState
	readSet, writtenSet                                map[string]bool
	lastBlobByFile                                     map[string]string
	blobRecorded, blobErrors, liveRecorded, liveErrors int
}

func newDispatchSnapshotTracker(profile coordinator.RunnerProfile) *dispatchSnapshotTracker {
	cov := coordinator.LedgerCoverageNone
	switch strings.ToLower(strings.TrimSpace(profile.Parser)) {
	case "", coordinator.ParserClaudeJSONL, "claude", "agy", coordinator.ParserACP:
		cov = coordinator.LedgerCoverageFull
	case coordinator.ParserCodexJSONL, "codex":
		cov = coordinator.LedgerCoveragePartialNoReads
	}
	return &dispatchSnapshotTracker{
		coverage: cov, calls: make(map[string]*snapshotCallState),
		readSet: make(map[string]bool), writtenSet: make(map[string]bool), lastBlobByFile: make(map[string]string),
	}
}

func (s *DeskCoordinatorSupervisor) observeDispatchSnapshotEvent(ad *ActiveDispatch, ev coordinator.ParsedEvent) {
	if s == nil || ad == nil || ad.telemetry == nil || ad.workRunID <= 0 || coordinator.IsPlanDispatch(ad.partKey) {
		return
	}
	tracker := ad.telemetry.snapshots
	if tracker == nil || (ev.Tool == nil && ev.Kind != coordinator.EventToolStart && ev.Kind != coordinator.EventToolEnd) {
		return
	}
	wtDir, te := ad.episodeGitDir(), ev.Tool
	if te == nil {
		te = &coordinator.ToolEvent{Action: snapshotToolAction(ev.ToolName), ToolName: ev.ToolName}
	}

	var triggerPreSubmit bool
	var postTrigger, callID string
	var writePaths []string

	tracker.mu.Lock()
	call := tracker.mergeCallLocked(te, ev.ToolName)
	callID = call.callID
	if !te.Denied {
		for _, rel := range collectSnapshotPaths(wtDir, call, false) {
			tracker.readSet[rel] = true
		}
		pre, post := classifySnapshotCallTriggers(call)
		if pre && !call.preSubmitFired && (ev.Kind == coordinator.EventToolStart || ev.Kind == coordinator.EventToolEnd) {
			call.preSubmitFired, triggerPreSubmit = true, true
		}
		if ev.Kind == coordinator.EventToolEnd && !call.postHandled {
			call.postHandled, postTrigger = true, post
			if !ev.IsError && (te.ExitCode == nil || *te.ExitCode == 0) {
				writePaths = collectSnapshotPaths(wtDir, call, true)
			}
		}
	} else if ev.Kind == coordinator.EventToolEnd {
		call.postHandled = true
	}
	tracker.mu.Unlock()

	if len(writePaths) > 0 {
		s.recordWriteBlobSnapshots(ad, tracker, callID, writePaths)
	}
	if triggerPreSubmit {
		_, _ = s.recordLiveCheckpoint(context.Background(), ad, tracker, snapshotTriggerPreSubmit)
	}
	if postTrigger != "" {
		_, _ = s.recordLiveCheckpoint(context.Background(), ad, tracker, postTrigger)
	}
}

// CaptureDispatchCheckpoint explicitly captures a Level-2 WorktreeTreeSHA checkpoint for an active
// supervised dispatch and persists it to run_live_snapshot / refs/vernier/live/<run_id>.
func (s *DeskCoordinatorSupervisor) CaptureDispatchCheckpoint(ctx context.Context, ad *ActiveDispatch, triggerKind string) (deskruntime.LiveSnapshotRecord, error) {
	if s == nil || ad == nil || ad.workRunID <= 0 || coordinator.IsPlanDispatch(ad.partKey) {
		return deskruntime.LiveSnapshotRecord{}, errors.New("активный рабочий запуск для чекпоинта не найден")
	}
	var tracker *dispatchSnapshotTracker
	if ad.telemetry != nil {
		tracker = ad.telemetry.snapshots
	}
	return s.recordLiveCheckpoint(ctx, ad, tracker, triggerKind)
}

func (s *DeskCoordinatorSupervisor) recordWriteBlobSnapshots(ad *ActiveDispatch, tracker *dispatchSnapshotTracker, callID string, relPaths []string) {
	svc, wtDir := s.snapshotService(), ad.episodeGitDir()
	if svc == nil || wtDir == "" {
		return
	}
	backend, principal := s.snapshotBackend(), snapshotWorkerPrincipal(ad)
	tracker.ioMu.Lock()
	defer tracker.ioMu.Unlock()
	for _, relPath := range relPaths {
		s.recordSingleWriteBlob(svc, backend, principal, ad, tracker, wtDir, callID, relPath)
	}
}

func (s *DeskCoordinatorSupervisor) recordSingleWriteBlob(
	svc *deskruntime.SnapshotService, backend gitcheck.SnapshotBackend, principal deskkit.Principal,
	ad *ActiveDispatch, tracker *dispatchSnapshotTracker, wtDir, callID, relPath string,
) {
	opCtx, cancel := context.WithTimeout(context.Background(), supervisorSnapshotBlobTimeout)
	defer cancel()

	newOID, hashErr := backend.HashFileBlob(opCtx, wtDir, relPath)
	tracker.mu.Lock()
	prevOID, wasWritten, wasRead, coverage := tracker.lastBlobByFile[relPath], tracker.writtenSet[relPath], tracker.readSet[relPath], tracker.coverage
	tracker.mu.Unlock()

	var baseOID string
	if prevOID == "" {
		baseOID = resolveBaseBlobOID(opCtx, wtDir, ad.baseSHA, relPath)
		prevOID = baseOID
	}
	originKind := snapshotOriginAgentObserved
	if coverage == coordinator.LedgerCoverageFull && !wasRead && !wasWritten && baseOID != "" {
		originKind = snapshotOriginBlindEdit
	}
	req := deskruntime.RecordWriteBlobSnapshotRequest{
		ToolCallID: callID, FilePath: relPath, PrevBlobOID: prevOID, NewBlobOID: newOID, OriginKind: originKind,
	}
	if hashErr != nil {
		if !errors.Is(hashErr, os.ErrNotExist) {
			tracker.addCount(0, 1, 0, 0)
			pgops.LogNonFatalErrf(hashErr, "supervisor.snapshots.hash_blob(run=%d path=%s)", ad.workRunID, relPath)
			return
		}
		if prevOID == "" && !wasWritten {
			return
		}
		req.NewBlobOID, req.Deleted = "", true
	}

	rec, err := svc.RecordWriteBlob(opCtx, ad.workRunID, req, principal)
	if err != nil {
		tracker.addCount(0, 1, 0, 0)
		pgops.LogNonFatalErrf(err, "supervisor.snapshots.record_blob(run=%d path=%s)", ad.workRunID, relPath)
		return
	}
	tracker.mu.Lock()
	tracker.blobRecorded++
	tracker.writtenSet[relPath] = true
	if req.Deleted || rec.NewBlobOid == "" {
		delete(tracker.lastBlobByFile, relPath)
	} else {
		tracker.lastBlobByFile[relPath] = rec.NewBlobOid
	}
	tracker.mu.Unlock()
}

func (s *DeskCoordinatorSupervisor) recordLiveCheckpoint(ctx context.Context, ad *ActiveDispatch, tracker *dispatchSnapshotTracker, triggerKind string) (deskruntime.LiveSnapshotRecord, error) {
	svc := s.snapshotService()
	if svc == nil {
		return deskruntime.LiveSnapshotRecord{}, errors.New("сервис снимков недоступен")
	}
	if tracker != nil {
		tracker.ioMu.Lock()
		defer tracker.ioMu.Unlock()
	}
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	opCtx, cancel := context.WithTimeout(ctx, supervisorSnapshotCheckpointTimeout)
	defer cancel()

	rec, err := svc.CaptureLiveSnapshot(opCtx, ad.workRunID, deskruntime.CaptureLiveSnapshotRequest{
		BaseSHA: strings.TrimSpace(ad.baseSHA), TriggerKind: strings.TrimSpace(triggerKind),
		OriginKind: snapshotOriginAgentObserved, ActorKind: snapshotActorWorker,
	}, snapshotWorkerPrincipal(ad))
	if err != nil {
		tracker.addCount(0, 0, 0, 1)
		pgops.LogNonFatalErrf(err, "supervisor.snapshots.capture_live(run=%d trigger=%s)", ad.workRunID, triggerKind)
		return deskruntime.LiveSnapshotRecord{}, err
	}
	tracker.addCount(0, 0, 1, 0)
	return rec, nil
}

func (t *dispatchSnapshotTracker) addCount(blobOK, blobErr, liveOK, liveErr int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.blobRecorded, t.blobErrors, t.liveRecorded, t.liveErrors = t.blobRecorded+blobOK, t.blobErrors+blobErr, t.liveRecorded+liveOK, t.liveErrors+liveErr
	t.mu.Unlock()
}

func (t *dispatchSnapshotTracker) mergeCallLocked(te *coordinator.ToolEvent, fallbackName string) *snapshotCallState {
	callID := strings.TrimSpace(te.CallID)
	call := t.calls[callID]
	if callID == "" || call == nil {
		call = &snapshotCallState{callID: callID}
		if callID != "" {
			t.calls[callID] = call
		}
	}
	call.toolName = firstNonEmptyString(call.toolName, te.ToolName, fallbackName)
	if te.Action != "" && (call.action == "" || call.action == "other") {
		call.action = te.Action
	}
	call.action = cmp.Or(call.action, snapshotToolAction(call.toolName))
	if len(te.Paths) > 0 {
		call.paths = slices.Clone(te.Paths)
	}
	call.command = firstNonEmptyString(call.command, te.Command)
	return call
}

func collectSnapshotPaths(wtDir string, call *snapshotCallState, writes bool) []string {
	var rawPaths []string
	switch {
	case call.action == "exec" && call.command != "":
		reads, ws := coordinator.ClassifyShellCommand(call.command)
		if writes {
			rawPaths = ws
		} else {
			rawPaths = reads
		}
	case writes && call.action == "write", !writes && call.action == "read":
		rawPaths = call.paths
	default:
		return nil
	}
	seen, out := make(map[string]bool, len(rawPaths)), make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		if rel, ok := normalizeSnapshotWorktreePath(wtDir, raw); ok && !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	return out
}

func snapshotWorkerPrincipal(ad *ActiveDispatch) deskkit.Principal {
	if ad != nil {
		return deskkit.Principal{Role: deskkit.RoleAgent, ID: firstNonEmptyString(ad.holder, snapshotActorWorker)}
	}
	return deskkit.Principal{Role: deskkit.RoleAgent, ID: snapshotActorWorker}
}

func classifySnapshotCallTriggers(call *snapshotCallState) (preSubmit bool, postTrigger string) {
	if call == nil {
		return false, ""
	}
	switch strings.ToLower(strings.TrimSpace(call.toolName)) {
	case "vrn_submit", "vrn_agent_submit":
		preSubmit = true
	case "vrn_evaluate", "vrn_agent_evaluate", "vrn_eval":
		postTrigger = snapshotTriggerEvalCheck
	}
	if call.action == "exec" && strings.TrimSpace(call.command) != "" {
		preCmd, postCmd := ClassifyDispatchSnapshotCommand(call.command)
		preSubmit, postTrigger = preSubmit || preCmd, cmp.Or(postCmd, postTrigger)
	}
	return preSubmit, postTrigger
}

// ClassifyDispatchSnapshotCommand classifies a worker shell command into Level-2 checkpoint
// triggers: preSubmit (on EventToolStart before submit closes the run) and postTrigger
// ("eval_check" or "test_run" on EventToolEnd).
func ClassifyDispatchSnapshotCommand(cmd string) (preSubmit bool, postTrigger string) {
	var hasEval, hasTest bool
	for _, seg := range extractShellCommandSegments(cmd) {
		tokens := stripLeadingShellEnv(seg)
		if len(tokens) == 0 || slices.ContainsFunc(tokens[1:], func(a string) bool { return a == "-h" || a == "--help" || a == "-help" }) {
			continue
		}
		switch classifyVRNCommand(tokens) {
		case snapshotTriggerPreSubmit:
			preSubmit = true
		case snapshotTriggerEvalCheck:
			hasEval = true
		}
		if coordinator.IsTestCommand(joinQuotedShellTokens(tokens)) {
			hasTest = true
		}
	}
	if hasEval {
		return preSubmit, snapshotTriggerEvalCheck
	}
	if hasTest {
		return preSubmit, snapshotTriggerTestRun
	}
	return preSubmit, ""
}

func joinQuotedShellTokens(tokens []string) string {
	out := make([]string, len(tokens))
	for i, tok := range tokens {
		if strings.ContainsAny(tok, " \t;&|\n'\"") {
			tok = "'" + strings.ReplaceAll(tok, "'", "") + "'"
		}
		out[i] = tok
	}
	return strings.Join(out, " ")
}

func classifyVRNCommand(tokens []string) string {
	bin, rest := strings.ToLower(filepath.Base(tokens[0])), tokens[1:]
	if bin == "go" && len(rest) >= 2 && rest[0] == "run" {
		i := slices.IndexFunc(rest[1:], func(t string) bool { return !strings.HasPrefix(t, "-") })
		if i < 0 || !strings.HasSuffix("/"+strings.ToLower(strings.TrimSuffix(rest[i+1], "/")), "/cmd/vrn") {
			return ""
		}
		bin, rest = "vrn", rest[i+2:]
	}
	if bin == "vrn" {
		sub, tail := nextNonFlagToken(rest)
		if sub != "agent" {
			return ""
		}
		rest = tail
	} else if bin != "vrn-agent" {
		return ""
	}
	sub, tail := nextNonFlagToken(rest)
	switch sub {
	case "submit":
		return snapshotTriggerPreSubmit
	case "evaluate", "eval", "test-guard":
		return snapshotTriggerEvalCheck
	case "arch":
		if next, _ := nextNonFlagToken(tail); next == "check" {
			return snapshotTriggerEvalCheck
		}
	}
	return ""
}

func nextNonFlagToken(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			return strings.ToLower(args[i]), args[i+1:]
		}
		switch strings.TrimLeft(strings.ToLower(args[i]), "-") {
		case "port", "host", "dir", "repo", "part", "run", "rev", "ref", "sha", "holder", "body", "cmd", "scenario", "timeout", "evidence", "base", "tier":
			if !strings.Contains(args[i], "=") && i+1 < len(args) {
				i++
			}
		}
	}
	return "", nil
}

func stripLeadingShellEnv(tokens []string) []string {
	for len(tokens) > 0 {
		key, _, ok := strings.Cut(tokens[0], "=")
		if !ok || key == "" || (key[0] >= '0' && key[0] <= '9') || strings.IndexFunc(key, func(r rune) bool {
			return !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_')
		}) >= 0 {
			break
		}
		tokens = tokens[1:]
	}
	return tokens
}

func extractShellCommandSegments(cmd string) [][]string {
	var segs [][]string
	var cur []string
	var tok strings.Builder
	var quote byte
	flush := func(endSeg bool) {
		if tok.Len() > 0 {
			cur = append(cur, tok.String())
			tok.Reset()
		}
		if endSeg && len(cur) > 0 {
			segs, cur = append(segs, cur), nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quote != '\'' && c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
			if end := findMatchingParen(cmd, i+2); end > i+2 {
				segs = append(segs, extractShellCommandSegments(cmd[i+2:end])...)
				tok.WriteString(cmd[i : end+1])
				i = end
			} else {
				tok.WriteByte(c)
			}
		case quote != 0 && c == quote:
			quote = 0
		case quote == '"' && c == '\\' && i+1 < len(cmd):
			i++
			tok.WriteByte(cmd[i])
		case quote != 0:
			tok.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
		case c == '\\' && i+1 < len(cmd):
			i++
			tok.WriteByte(cmd[i])
		case c == ' ' || c == '\t':
			flush(false)
		case c == ';' || c == '\n' || c == '|' || (c == '&' && i+1 < len(cmd) && cmd[i+1] == '&'):
			flush(true)
			if (c == '|' || c == '&') && i+1 < len(cmd) && cmd[i+1] == c {
				i++
			}
		default:
			tok.WriteByte(c)
		}
	}
	flush(true)
	return segs
}

func findMatchingParen(s string, start int) int {
	for i, depth, q := start, 1, byte(0); i < len(s); i++ {
		switch c := s[i]; {
		case q != 0 && c == q:
			q = 0
		case q == '"' && c == '\\' && i+1 < len(s):
			i++
		case q != 0:
		case c == '\'' || c == '"':
			q = c
		case c == '\\':
			i++
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

func normalizeSnapshotWorktreePath(worktreeDir, raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return "", false
	}
	cleaned := filepath.Clean(p)
	if filepath.IsAbs(cleaned) {
		rel, ok := relPathWithinRoot(strings.TrimSpace(worktreeDir), cleaned)
		if !ok {
			return "", false
		}
		cleaned = rel
	}
	rel := path.Clean(filepath.ToSlash(strings.TrimPrefix(cleaned, "./")))
	ok := rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") && !strings.HasPrefix(rel, "/") &&
		rel != ".git" && !strings.HasPrefix(rel, ".git/") && !strings.Contains(rel, "\\") && gitcmd.ValidPath(rel)
	return rel, ok
}

func relPathWithinRoot(root, absTarget string) (string, bool) {
	if root == "" {
		return "", false
	}
	if rel, err := filepath.Rel(root, absTarget); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}
	evalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	evalTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		evalDir, dErr := filepath.EvalSymlinks(filepath.Dir(absTarget))
		if dErr != nil {
			return "", false
		}
		evalTarget = filepath.Join(evalDir, filepath.Base(absTarget))
	}
	rel, err := filepath.Rel(evalRoot, evalTarget)
	return rel, err == nil && filepath.IsLocal(rel)
}

func resolveBaseBlobOID(ctx context.Context, wtDir, baseSHA, relPath string) string {
	if strings.TrimSpace(wtDir) == "" || strings.TrimSpace(relPath) == "" {
		return ""
	}
	rev := strings.TrimSpace(baseSHA)
	if !gitcmd.SHAPattern.MatchString(rev) {
		rev = "HEAD"
	}
	oid, err := (gitcmd.Repo{Path: wtDir, Timeout: supervisorSnapshotBlobTimeout}).Run(ctx, "rev-parse", "--verify", "--quiet", rev+":"+relPath)
	if err != nil || !gitcmd.SHAPattern.MatchString(oid) {
		return ""
	}
	return strings.ToLower(oid)
}

func snapshotToolAction(toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "read_file", "view_file", "view_file_outline", "view_code_item", "read", "notebookread", "list_dir", "list_files", "ls", "fetch", "webfetch":
		return "read"
	case "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content", "edit", "write", "multiedit", "notebookedit", "file_change", "patch", "apply_patch", "delete", "move", "create":
		return "write"
	case "run_command", "bash", "command_execution", "execute", "shell", "terminal", "command", "send_command_input":
		return "exec"
	case "grep_search", "find_by_name", "grep", "glob", "search", "websearch", "find", "codebase_search":
		return "search"
	default:
		return "other"
	}
}

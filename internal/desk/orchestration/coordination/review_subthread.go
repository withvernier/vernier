package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/factsheet"
	"vernier/internal/security"
)

const (
	reviewSubthreadGitTimeout, reviewSubthreadSpecTimeout = 4 * time.Second, 3 * time.Second
	maxReviewSubthreadPathLen, maxReviewSubthreadMetaLen  = 512, 600
)

var (
	reviewSubthreadSHARe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	reviewSubthreadFPRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reviewSubthreadADRRe = regexp.MustCompile(`\b(?:ADR-\d{4}|INV-\d{3})\b`)
)

type reviewSubthreadDBState struct {
	task       dbgen.ReviewSubthreadResolveTaskRow
	req        dbgen.ReviewSubthreadGetRequestGroundingRow
	hasReq     bool
	cmp        dbgen.ReviewSubthreadGetCompareSnapshotRow
	hasCmp     bool
	evalRows   []dbgen.EvalListRunOutcomesByTreeRow
	scenRows   []dbgen.AutonomyListScenarioEvidenceRow
	testGuard  dbgen.AutonomyGetTestGuardOutcomeRow
	hasTestGrd bool
}

// RunReviewSubthread executes an ephemeral Read-only Review Subthread grounded exclusively
// on server-verified artifacts without touching operator_hunk_note or mutating Desk state.
func (a *Services) RunReviewSubthread(ctx context.Context, req ReviewSubthreadRequest) (ReviewSubthreadResponse, error) {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return ReviewSubthreadResponse{}, deskkit.Forbidden("Доступ к Read-only Review Subthread ограничен ролями ревьюера проекта.")
	}
	if a == nil || a.DB == nil {
		return ReviewSubthreadResponse{}, deskkit.Internal(deskkit.InternalAPIErrorMessage)
	}
	cleanReq, err := sanitizeAndValidateReviewSubthreadRequest(ctx, req)
	if err != nil {
		return ReviewSubthreadResponse{}, err
	}
	grounding, err := a.loadReviewSubthreadGrounding(ctx, cleanReq)
	if err != nil {
		return ReviewSubthreadResponse{}, err
	}
	profileID, baseProf, exec, err := a.resolveReviewSubthreadRuntime(ctx, cleanReq.ProfileID, cleanReq.DryRun)
	if err != nil {
		return ReviewSubthreadResponse{}, err
	}
	spoke := &coordinator.ReviewSubthreadSpoke{
		ProfileID: profileID, BaseProfile: baseProf, Executor: exec,
		Auditor: reviewSubthreadOutputAuditor, Timeout: coordinator.DefaultReviewSubthreadTimeout,
	}
	res, err := spoke.Ask(ctx, coordinator.ReviewSubthreadInput{
		Question: cleanReq.Question, History: cleanReq.History, Grounding: grounding,
		DryRun: cleanReq.DryRun, Language: firstReviewNonEmpty(string(locale.FromContext(ctx)), "ru"),
	})
	if err != nil {
		return ReviewSubthreadResponse{}, mapReviewSubthreadErr(err)
	}
	return res, nil
}

func sanitizeReviewSubthreadText(raw string) string {
	cleaned, _ := security.StripIngressUnicode(raw)
	return strings.TrimSpace(strings.TrimPrefix(cleaned, "\uFEFF"))
}

func sanitizeAndValidateReviewSubthreadRequest(ctx context.Context, req ReviewSubthreadRequest) (ReviewSubthreadRequest, error) {
	out := req
	out.ScopeKind = strings.ToLower(strings.TrimSpace(req.ScopeKind))
	if !coordinator.ValidReviewSubthreadScope(out.ScopeKind) {
		return out, deskkit.Problem("Укажите корректный scope_kind: hunk, file или decision_delta.")
	}
	out.Part, out.Repo, out.ProfileID = strings.TrimSpace(req.Part), strings.TrimSpace(req.Repo), strings.TrimSpace(req.ProfileID)
	out.TreeSHA, out.BlobOID, out.HunkFingerprint = strings.ToLower(strings.TrimSpace(req.TreeSHA)), strings.ToLower(strings.TrimSpace(req.BlobOID)), strings.ToLower(strings.TrimSpace(req.HunkFingerprint))
	out.FilePath, out.HunkHeader, out.LineKey, out.Question = sanitizeReviewSubthreadText(req.FilePath), sanitizeReviewSubthreadText(req.HunkHeader), sanitizeReviewSubthreadText(req.LineKey), sanitizeReviewSubthreadText(req.Question)
	if out.Question == "" || len([]rune(out.Question)) > coordinator.MaxReviewSubthreadQuestionRunes || out.RequestID < 0 || out.CompareRequestID < 0 {
		return out, deskkit.Problem("Проверьте вопрос (до 4000 символов) и идентификаторы запроса Review Subthread.")
	}
	if err := validateReviewSubthreadAnchorFields(out); err != nil {
		return out, err
	}
	auditFields := []string{out.Question, out.FilePath, out.HunkHeader, out.LineKey}
	if len(req.History) > coordinator.MaxReviewSubthreadHistoryTurns {
		return out, deskkit.Problem(fmt.Sprintf("История субтреда не может превышать %d реплик.", coordinator.MaxReviewSubthreadHistoryTurns))
	}
	if len(req.History) > 0 {
		out.History = make([]coordinator.ReviewSubthreadTurn, 0, len(req.History))
		for _, h := range req.History {
			role, text := strings.ToLower(strings.TrimSpace(h.Role)), sanitizeReviewSubthreadText(h.Text)
			if (role != "operator" && role != "advisor") || text == "" || len([]rune(text)) > coordinator.MaxReviewSubthreadTurnTextRunes {
				return out, deskkit.Problem("Некорректная реплика в истории Review Subthread.")
			}
			out.History = append(out.History, coordinator.ReviewSubthreadTurn{Role: role, Text: text})
			auditFields = append(auditFields, text)
		}
	}
	return out, auditReviewSubthreadInput(ctx, auditFields...)
}

func validateReviewSubthreadAnchorFields(req ReviewSubthreadRequest) error {
	fp := req.FilePath
	if (req.ScopeKind == coordinator.ReviewSubthreadScopeHunk || req.ScopeKind == coordinator.ReviewSubthreadScopeFile) && fp == "" {
		return deskkit.Problem("Для scope_kind hunk или file необходимо указать file_path.")
	}
	if fp != "" && (len([]rune(fp)) > maxReviewSubthreadPathLen || strings.Contains(fp, "\x00") ||
		strings.Contains(fp, "..") || strings.HasPrefix(fp, "/") || strings.HasPrefix(fp, `\`)) {
		return deskkit.Problem("Некорректный file_path для Review Subthread.")
	}
	if (req.TreeSHA != "" && !reviewSubthreadSHARe.MatchString(req.TreeSHA)) ||
		(req.BlobOID != "" && !reviewSubthreadSHARe.MatchString(req.BlobOID)) ||
		(req.HunkFingerprint != "" && !reviewSubthreadFPRe.MatchString(req.HunkFingerprint)) {
		return deskkit.Problem("Некорректные криптографические якоря (tree_sha, blob_oid или hunk_fingerprint).")
	}
	if len([]rune(req.HunkHeader)) > maxReviewSubthreadMetaLen || len([]rune(req.LineKey)) > maxReviewSubthreadMetaLen {
		return deskkit.Problem("Слишком длинный hunk_header или line_key.")
	}
	return nil
}

func auditReviewSubthreadInput(ctx context.Context, fields ...string) error {
	if err := transaction.CheckNoSecrets(ctx, fields...); err != nil {
		return err
	}
	var nonEmpty []string
	for _, f := range fields {
		if strings.TrimSpace(f) != "" {
			nonEmpty = append(nonEmpty, f)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	report, err := security.AuditText(ctx, "review_subthread_input", strings.Join(nonEmpty, "\n"))
	if err != nil {
		return deskkit.Problem("Не удалось проверить запрос Review Subthread на безопасность.")
	}
	if !report.OK || report.HighCount > 0 {
		return deskkit.Problem(formatAuditRejectMessage(report.Findings))
	}
	return nil
}

func formatAuditRejectMessage(findings []security.AuditFinding) string {
	seen, rules := make(map[string]bool, len(findings)), make([]string, 0, len(findings))
	for _, f := range findings {
		if id := strings.TrimSpace(f.RuleID); id != "" && !seen[id] {
			seen[id] = true
			rules = append(rules, id)
		}
	}
	slices.Sort(rules)
	if len(rules) == 0 {
		return "Запрос отклонён проверкой безопасности."
	}
	return fmt.Sprintf("Запрос отклонён проверкой безопасности (%s). Удалите недопустимые фрагменты.", strings.Join(rules, ", "))
}

func reviewSubthreadOutputAuditor(ctx context.Context, label, text string) ([]string, error) {
	if err := transaction.CheckNoSecrets(ctx, text); err != nil {
		return []string{"secret_detected: " + err.Error()}, nil
	}
	return coord.DeskIntakeAuditText(ctx, label, text)
}

func parseReviewTaskRef(ref string) (string, int32, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", 0, false
	}
	if deskkit.IsUUID(ref) {
		return ref, 0, true
	}
	numStr := ref
	if _, after, found := strings.Cut(strings.ToUpper(ref), "-"); found {
		numStr = after
	}
	num, err := strconv.Atoi(numStr)
	if err != nil || num <= 0 {
		return "", 0, false
	}
	return "", int32(num), true
}

func (a *Services) loadReviewSubthreadGrounding(ctx context.Context, req ReviewSubthreadRequest) (coordinator.ReviewSubthreadGrounding, error) {
	taskIDArg, taskNumArg, ok := parseReviewTaskRef(req.TaskRef)
	if !ok {
		return coordinator.ReviewSubthreadGrounding{}, deskkit.NotFound("Задача не найдена.")
	}
	var st reviewSubthreadDBState
	err := pgx.BeginTxFunc(ctx, a.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		tRow, err := q.ReviewSubthreadResolveTask(ctx, dbgen.ReviewSubthreadResolveTaskParams{TaskID: taskIDArg, TaskNumber: taskNumArg})
		if errors.Is(err, pgx.ErrNoRows) {
			return deskkit.NotFound("Задача не найдена.")
		}
		if err != nil {
			return err
		}
		st.task = tRow
		rRow, err := q.ReviewSubthreadGetRequestGrounding(ctx, dbgen.ReviewSubthreadGetRequestGroundingParams{
			TaskID: tRow.TaskID, RequestID: req.RequestID, Part: req.Part, TreeSha: req.TreeSHA,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			st.req, st.hasReq = rRow, true
		} else if req.RequestID > 0 {
			return deskkit.NotFound("Запрос ревью не найден для указанной задачи.")
		}
		if st.hasReq && (req.ScopeKind == coordinator.ReviewSubthreadScopeDecisionDelta || req.CompareRequestID > 0) {
			if cRow, cErr := q.ReviewSubthreadGetCompareSnapshot(ctx, dbgen.ReviewSubthreadGetCompareSnapshotParams{
				TaskID: tRow.TaskID, CompareRequestID: req.CompareRequestID, Part: rRow.Part, BeforeRequestID: rRow.RequestID,
			}); cErr == nil {
				st.cmp, st.hasCmp = cRow, true
			} else if !errors.Is(cErr, pgx.ErrNoRows) {
				return cErr
			}
		}
		if st.hasReq {
			st.scenRows, _ = q.AutonomyListScenarioEvidence(ctx, st.req.RequestID)
			reqID := st.req.RequestID
			if tg, tgErr := q.AutonomyGetTestGuardOutcome(ctx, &reqID); tgErr == nil {
				st.testGuard, st.hasTestGrd = tg, true
			}
			if st.req.RunID > 0 {
				st.evalRows, _ = q.EvalListRunOutcomesByTree(ctx, dbgen.EvalListRunOutcomesByTreeParams{RunID: st.req.RunID, TreeSha: st.req.SnapshotTreeSha})
			}
		}
		return nil
	})
	if err != nil {
		return coordinator.ReviewSubthreadGrounding{}, err
	}
	if !st.hasReq && req.TreeSHA == "" {
		return coordinator.ReviewSubthreadGrounding{}, deskkit.Problem("Для привязки Review Subthread требуется request_id/снимок ревью или неизменяемый tree_sha.")
	}
	return a.assembleReviewSubthreadGrounding(ctx, req, st), nil
}

func (a *Services) assembleReviewSubthreadGrounding(ctx context.Context, req ReviewSubthreadRequest, st reviewSubthreadDBState) coordinator.ReviewSubthreadGrounding {
	repoKey, taskKey := firstReviewNonEmpty(req.Repo, st.req.SnapshotRepo, st.task.Repo, a.Project), st.task.TaskID
	if st.task.Number > 0 {
		taskKey = fmt.Sprintf("VRN-%d", st.task.Number)
	}
	curBlobs, cmpBlobs := decodeFileBlobsMap(st.req.SnapshotFileBlobs), decodeFileBlobsMap(st.cmp.FileBlobs)
	anchor := coordinator.ReviewSubthreadAnchor{
		ScopeKind: req.ScopeKind, TaskID: st.task.TaskID, TaskKey: taskKey, Part: firstReviewNonEmpty(req.Part, st.req.Part),
		Repo: repoKey, RequestID: st.req.RequestID, CompareRequestID: st.cmp.RequestID,
		BaseSHA: firstReviewNonEmpty(st.req.SnapshotBaseSha, st.req.RunBaseSha), BaseTreeSHA: st.req.SnapshotBaseTreeSha,
		HeadSHA: firstReviewNonEmpty(st.req.SnapshotHeadSha, commitSHAFromJSON(st.req.Commits, repoKey)),
		TreeSHA: firstReviewNonEmpty(req.TreeSHA, st.req.SnapshotTreeSha),
		FilePath: req.FilePath, BlobOID: firstReviewNonEmpty(req.BlobOID, strings.ToLower(curBlobs[req.FilePath])),
		HunkHeader: req.HunkHeader, HunkFingerprint: req.HunkFingerprint, LineKey: req.LineKey,
	}
	g := coordinator.ReviewSubthreadGrounding{
		Anchor: anchor, TaskTitle: st.task.Title, PartCriterion: st.req.CriterionText, SubmitBody: st.req.SubmitBody,
		FactSheet:         projectReviewSubthreadFactSheet(st.req.FactSheet, anchor.FilePath),
		Episode:           a.resolveReviewSubthreadEpisode(st.req, st.hasReq),
		EvaluatorOutcomes: buildReviewSubthreadEvalOutcomes(st.evalRows, st.scenRows, st.testGuard, st.hasTestGrd),
		SpecRefs:          a.collectReviewSubthreadSpecRefs(ctx, repoKey, anchor.FilePath, st.task.Title, st.req.CriterionText, st.req.SubmitBody),
	}
	if st.hasReq && (anchor.TreeSHA != "" || anchor.HeadSHA != "") {
		snap := &coordinator.ReviewSubthreadSnapshotFact{
			RequestID: st.req.RequestID, Repo: repoKey, BaseSHA: anchor.BaseSHA, BaseTreeSHA: anchor.BaseTreeSHA,
			HeadSHA: anchor.HeadSHA, TreeSHA: anchor.TreeSHA, FileBlobOID: anchor.BlobOID, FileCount: len(curBlobs),
			PatchExcerpt: a.readRedactedDiffExcerpt(ctx, repoKey, firstReviewNonEmpty(anchor.BaseTreeSHA, anchor.BaseSHA), firstReviewNonEmpty(anchor.TreeSHA, anchor.HeadSHA), anchor.FilePath),
			CompareRequestID: st.cmp.RequestID, CompareTreeSHA: st.cmp.TreeSha, CompareFileBlobOID: strings.ToLower(strings.TrimSpace(cmpBlobs[anchor.FilePath])),
		}
		if st.hasCmp {
			snap.DecisionDeltaPatch = a.readRedactedDiffExcerpt(ctx, repoKey, firstReviewNonEmpty(st.cmp.TreeSha, st.cmp.HeadSha), firstReviewNonEmpty(anchor.TreeSHA, anchor.HeadSHA), anchor.FilePath)
		}
		g.Snapshot = snap
	}
	if _, twoTier := a.reviewSubthreadDeps(); twoTier != nil {
		g.WriteBlobSnapshots, g.LiveTreeSnapshots, g.HunkProvenance = twoTier.LoadTwoTierGrounding(ctx, st.req.RunID, anchor)
	}
	if g.HunkProvenance == nil {
		g.HunkProvenance = deriveBaselineHunkProvenance(anchor, g.Episode, curBlobs, cmpBlobs, st.hasCmp)
	}
	return g
}

func (a *Services) resolveReviewSubthreadEpisode(reqRow dbgen.ReviewSubthreadGetRequestGroundingRow, hasReq bool) *coordinator.ReviewSubthreadEpisodeFact {
	if !hasReq {
		return nil
	}
	if reqRow.DispatchID > 0 {
		if ep, ok := a.lookupSupervisorEpisode(reqRow.DispatchID); ok {
			out := &coordinator.ReviewSubthreadEpisodeFact{
				RunID: reqRow.RunID, DispatchID: reqRow.DispatchID, Coverage: ep.Coverage, TotalSteps: ep.TotalSteps,
				TestRunsFailed: ep.TestRunsFailed, FinalDiffFiles: slices.Clone(ep.FinalDiffFiles), ReadFiles: slices.Clone(ep.ReadFiles), Truncated: ep.Truncated,
			}
			for _, tp := range ep.TurningPoints {
				if tp.Kind == coordinator.TPBlindEdit {
					out.BlindEditPaths = append(out.BlindEditPaths, tp.Paths...)
				}
				out.TurningPoints = append(out.TurningPoints, fmt.Sprintf("%s [%s] paths=%s %s", tp.ID, tp.Kind, strings.Join(tp.Paths, ","), tp.Summary))
			}
			for _, arc := range ep.TestArcs {
				out.TestArcs = append(out.TestArcs, fmt.Sprintf("%s->%s (%s, %s, attempts=%d)", arc.FailTP, arc.PassTP, arc.Status, arc.PivotKind, arc.Attempts))
			}
			for _, ab := range ep.AbandonedEdits {
				out.AbandonedEdits = append(out.AbandonedEdits, fmt.Sprintf("%s (%s, writes=%d)", ab.Path, ab.Kind, ab.WriteOps))
			}
			return out
		}
	}
	var raw map[string]json.RawMessage
	var retro episodeRetrospective
	if len(reqRow.LedgerJson) <= 2 || json.Unmarshal(reqRow.LedgerJson, &raw) != nil ||
		len(raw[episodeRetrospectiveKey]) <= 2 || json.Unmarshal(raw[episodeRetrospectiveKey], &retro) != nil || retro.SchemaVersion == 0 {
		return nil
	}
	out := &coordinator.ReviewSubthreadEpisodeFact{
		RunID: retro.RunID, DispatchID: retro.DispatchID, Coverage: retro.Coverage, TotalSteps: retro.TotalSteps,
		TestRunsFailed: retro.TestRunsFailed, FinalDiffFiles: slices.Clone(retro.FinalDiffFiles), Truncated: retro.Truncated,
	}
	for _, tp := range retro.TurningPoints {
		if tp.Kind == coordinator.TPBlindEdit {
			out.BlindEditPaths = append(out.BlindEditPaths, tp.Paths...)
		}
		out.TurningPoints = append(out.TurningPoints, fmt.Sprintf("%s [%s] paths=%s", tp.ID, tp.Kind, strings.Join(tp.Paths, ",")))
	}
	for _, arc := range retro.TestArcs {
		out.TestArcs = append(out.TestArcs, fmt.Sprintf("%s->%s (%s, %s, attempts=%d)", arc.FailTP, arc.PassTP, arc.Status, arc.PivotKind, arc.Attempts))
	}
	for _, ab := range retro.AbandonedEdits {
		out.AbandonedEdits = append(out.AbandonedEdits, fmt.Sprintf("%s (%s, writes=%d)", ab.Path, ab.Kind, ab.WriteOps))
	}
	return out
}

func projectReviewSubthreadFactSheet(raw json.RawMessage, focusPath string) *coordinator.ReviewSubthreadFactSheetFact {
	var fs factsheet.FactSheet
	if len(raw) <= 2 || string(raw) == "null" || json.Unmarshal(raw, &fs) != nil ||
		(fs.BaseSHA == "" && fs.HeadSHA == "" && fs.Summary.FilesChanged == 0 && len(fs.UnwiredExports) == 0 && len(fs.SideEffects) == 0 && len(fs.Claims) == 0) {
		return nil
	}
	out := &coordinator.ReviewSubthreadFactSheetFact{
		BaseSHA: fs.BaseSHA, HeadSHA: fs.HeadSHA, Incomplete: fs.Incomplete, IncompleteReason: fs.IncompleteReason,
		FilesChanged:        fs.Summary.FilesChanged,
		UnevaluatedPackages: append(slices.Clone(fs.ImpactEval.UnevaluatedChangedPackages), fs.ImpactEval.UnevaluatedDownstreamPackages...),
		HasBreakingSurface:  fs.Surface.HasBreaking,
	}
	match := func(f string) bool { return focusPath == "" || f == focusPath }
	for _, u := range fs.UnwiredExports {
		if match(u.File) {
			out.UnwiredExports = append(out.UnwiredExports, fmt.Sprintf("%s:%d %s (%s, prod=%d, test=%d)", u.File, u.Line, u.Symbol, u.Status, u.ProdRefs, u.TestRefs))
		}
	}
	for _, r := range fs.UnwiredRoutes {
		if match(r.File) {
			out.UnwiredRoutes = append(out.UnwiredRoutes, fmt.Sprintf("%s %s (%s:%d)", r.Method, r.Path, r.File, r.Line))
		}
	}
	for _, s := range fs.UnwiredSQL {
		if match(s.File) {
			out.UnwiredSQL = append(out.UnwiredSQL, fmt.Sprintf("%s %s (%s:%d)", s.Kind, s.Name, s.File, s.Line))
		}
	}
	for _, sc := range fs.Surface.Changes {
		if match(sc.File) {
			out.SurfaceChanges = append(out.SurfaceChanges, fmt.Sprintf("%s %s.%s (%s)", sc.Change, sc.File, sc.Symbol, sc.Kind))
		}
	}
	for _, se := range fs.SideEffects {
		if match(se.File) {
			out.SideEffects = append(out.SideEffects, fmt.Sprintf("[%s] %s:%d %s", se.Category, se.File, se.Line, se.Pattern))
		}
	}
	for _, cm := range fs.Claims {
		out.ClaimMismatches = append(out.ClaimMismatches, fmt.Sprintf("[%s] %s (%s)", cm.Kind, cm.Claim, cm.Detail))
	}
	return out
}

func deriveBaselineHunkProvenance(anchor coordinator.ReviewSubthreadAnchor, ep *coordinator.ReviewSubthreadEpisodeFact, curBlobs, cmpBlobs map[string]string, hasCmp bool) *coordinator.ReviewSubthreadHunkProvenanceFact {
	fp := anchor.FilePath
	if fp == "" {
		return nil
	}
	if hasCmp {
		if curOID, cmpOID := strings.ToLower(strings.TrimSpace(curBlobs[fp])), strings.ToLower(strings.TrimSpace(cmpBlobs[fp])); curOID != "" && curOID == cmpOID {
			return &coordinator.ReviewSubthreadHunkProvenanceFact{
				Classification: coordinator.ReviewProvenanceCarriedOver, Observed: true,
				Evidence: []string{fmt.Sprintf("blob_oid %s не изменился между запросами #%d и #%d", curOID, anchor.CompareRequestID, anchor.RequestID)},
			}
		}
	}
	if ep == nil {
		return nil
	}
	switch {
	case slices.Contains(ep.BlindEditPaths, fp):
		return &coordinator.ReviewSubthreadHunkProvenanceFact{Classification: coordinator.ReviewProvenanceBlindEdit, Observed: true, Evidence: []string{"EpisodeTrace зафиксировал TPBlindEdit для " + fp}}
	case slices.Contains(ep.FinalDiffFiles, fp):
		return &coordinator.ReviewSubthreadHunkProvenanceFact{Classification: coordinator.ReviewProvenanceAgentObserved, Observed: true, Evidence: []string{fmt.Sprintf("EpisodeTrace run #%d подтвердил правку %s", ep.RunID, fp)}}
	case curBlobs[fp] != "" && ep.Coverage == coordinator.LedgerCoverageFull:
		return &coordinator.ReviewSubthreadHunkProvenanceFact{Classification: coordinator.ReviewProvenanceUnobservedDiff, Observed: true, Evidence: []string{"файл присутствует в снимке, но отсутствует в полной трассе EpisodeTrace"}}
	default:
		return nil
	}
}

func buildReviewSubthreadEvalOutcomes(evalRows []dbgen.EvalListRunOutcomesByTreeRow, scenRows []dbgen.AutonomyListScenarioEvidenceRow, tgRow dbgen.AutonomyGetTestGuardOutcomeRow, hasTG bool) []coordinator.ReviewSubthreadEvalOutcomeFact {
	out := make([]coordinator.ReviewSubthreadEvalOutcomeFact, 0, len(evalRows)+len(scenRows)+1)
	for _, r := range evalRows {
		out = append(out, coordinator.ReviewSubthreadEvalOutcomeFact{CheckKey: r.CheckKey, Source: r.Source, Passed: r.Passed, ExitCode: int(r.ExitCode), TreeSHA: r.TreeSha, CodeSHA: r.CodeSha, EvidenceRef: r.EvidenceRef, Detail: r.Command})
	}
	for _, s := range scenRows {
		out = append(out, coordinator.ReviewSubthreadEvalOutcomeFact{CheckKey: s.Scenario, Source: "scenario_evidence", Passed: strings.EqualFold(s.Status, "pass") || strings.EqualFold(s.Status, "passed"), TreeSHA: s.TreeSha, CodeSHA: s.CodeSha, Detail: "status=" + s.Status})
	}
	if hasTG {
		detail := "findings_digest=" + tgRow.FindingsDigest
		if tgRow.WaivedByLetter != nil && *tgRow.WaivedByLetter > 0 {
			detail += fmt.Sprintf(" (waived_by_letter=%d)", *tgRow.WaivedByLetter)
		}
		out = append(out, coordinator.ReviewSubthreadEvalOutcomeFact{CheckKey: "test_guard", Source: "test_guard", Passed: tgRow.Passed, EvidenceRef: tgRow.EvidenceRef, Detail: detail})
	}
	return out
}

func (a *Services) readRedactedDiffExcerpt(ctx context.Context, repoKey, base, head, filePath string) string {
	repo, ok := a.lookupReviewRepo(repoKey)
	if !ok || strings.TrimSpace(head) == "" {
		return ""
	}
	gitCtx, cancel := context.WithTimeout(ctx, reviewSubthreadGitTimeout)
	defer cancel()
	diff, err := repo.DiffPatch(gitCtx, base, head, 0, 0)
	if err != nil || len(diff.Files) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range diff.Files {
		if (filePath != "" && f.Path != filePath) || f.Patch == "" {
			continue
		}
		patch := f.Patch
		if redacted, _, rErr := security.Redact(gitCtx, patch); rErr == nil {
			patch = redacted
		}
		b.WriteString(patch)
		if !strings.HasSuffix(patch, "\n") {
			b.WriteByte('\n')
		}
		if b.Len() >= coordinator.MaxReviewSubthreadPatchBytes {
			break
		}
	}
	return b.String()
}

func (a *Services) collectReviewSubthreadSpecRefs(ctx context.Context, repoKey, filePath string, texts ...string) []coordinator.ReviewSubthreadSpecRefFact {
	corpus, seen := strings.Join(texts, "\n"), make(map[string]bool)
	var refs []coordinator.ReviewSubthreadSpecRefFact
	for _, match := range reviewSubthreadADRRe.FindAllString(corpus, 8) {
		if !seen[match] {
			seen[match] = true
			kind := "adr"
			if strings.HasPrefix(match, "INV-") {
				kind = "invariant"
			}
			refs = append(refs, coordinator.ReviewSubthreadSpecRefFact{Kind: kind, ID: match})
		}
	}
	repo, ok := a.lookupReviewRepo(repoKey)
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return refs
	}
	sCtx, cancel := context.WithTimeout(ctx, reviewSubthreadSpecTimeout)
	defer cancel()
	sha, err := repo.Head(sCtx, repo.Branch)
	if err != nil {
		return refs
	}
	snap, err := knowledge.BuildSnapshot(sCtx, repo, sha, transaction.CheckNoSecrets)
	if err != nil {
		return refs
	}
	for _, adr := range snap.ADRs {
		if seen[adr.ID] {
			for i := range refs {
				if refs[i].ID == adr.ID {
					refs[i].Title, refs[i].Path = adr.Title, adr.Path
				}
			}
		}
	}
	lowFile, lowCorpus := strings.ToLower(filePath), strings.ToLower(corpus)
	for _, sp := range snap.Specs {
		if len(refs) >= 6 || seen[sp.Name] {
			continue
		}
		if lowName := strings.ToLower(sp.Name); (lowFile != "" && strings.Contains(lowFile, lowName)) || strings.Contains(lowCorpus, lowName) {
			seen[sp.Name] = true
			refs = append(refs, coordinator.ReviewSubthreadSpecRefFact{Kind: "openspec", ID: sp.Name, Title: sp.Name, Path: sp.Path})
		}
	}
	return refs
}

func (a *Services) resolveReviewSubthreadRuntime(ctx context.Context, requestedProfile string, dryRun bool) (string, coordinator.RunnerProfile, coordinator.IntakeExecutor, error) {
	customExec, _ := a.reviewSubthreadDeps()
	engine := a.CoordinatorEngine()
	engine.mu.RLock()
	cfg, look := engine.runnersCfg, engine.lookPath
	engine.mu.RUnlock()
	var profileID string
	var baseProf coordinator.RunnerProfile
	if requestedProfile != "" {
		if id, prof, ok := coordinator.ResolveProfile(cfg, requestedProfile, look); ok {
			profileID, baseProf = id, prof
		}
	}
	if profileID == "" {
		profileID, baseProf = coord.ResolveIntakeProfile(ctx, dbgen.New(a.DB), cfg, look)
	}
	if customExec != nil || dryRun {
		if strings.TrimSpace(baseProf.Binary) == "" {
			baseProf = coordinator.BuiltinPresets()["claude"]
		}
		return profileID, baseProf, customExec, nil
	}
	if look == nil || strings.TrimSpace(baseProf.Binary) == "" {
		return "", coordinator.RunnerProfile{}, nil, deskkit.ServiceUnavailable("Не найден доступный CLI-профиль агента для Read-only Review Subthread.")
	}
	if _, err := look(baseProf.Binary); err != nil {
		return "", coordinator.RunnerProfile{}, nil, deskkit.ServiceUnavailable(fmt.Sprintf("CLI-профиль %q (%s) недоступен на хосте для Read-only Review Subthread.", profileID, baseProf.Binary))
	}
	return profileID, baseProf, coordinator.ZeroToolCLIExecutor{Timeout: coordinator.DefaultReviewSubthreadTimeout}, nil
}

func (a *Services) lookupReviewRepo(repoKey string) (gitcheck.Repository, bool) {
	if repoKey == a.Project && a.BranchResolver != nil {
		if active, ok := a.ActiveRepo(); ok {
			return active, true
		}
	}
	if r, ok := a.Repos[repoKey]; ok {
		return r, true
	}
	if len(a.Repos) == 1 {
		for _, r := range a.Repos {
			return r, true
		}
	}
	return gitcheck.Repository{}, false
}

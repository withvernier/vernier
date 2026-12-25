package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ReviewSubthreadScopeHunk, ReviewSubthreadScopeFile, ReviewSubthreadScopeDecisionDelta = "hunk", "file", "decision_delta"
	ReviewEpistemicObservedFact, ReviewEpistemicAgentHypothesis                           = "observed_fact", "agent_hypothesis"
	ReviewUnknownNotObserved, ReviewUnknownUnknown                                        = "not_observed", "unknown"
	ReviewGroundingObserved, ReviewGroundingNotObserved                                   = "observed", "not_observed"
	ReviewProvenanceAgentObserved, ReviewProvenanceBlindEdit                              = "agent_observed", "blind_edit"
	ReviewProvenanceCarriedOver, ReviewProvenanceHumanDirect                              = "carried_over", "human_direct"
	ReviewProvenanceUnobservedDiff, ReviewProvenanceNotObserved                           = "unobserved_diff", "not_observed"

	MaxReviewSubthreadQuestionRunes, MaxReviewSubthreadHistoryTurns, MaxReviewSubthreadTurnTextRunes = 4000, 12, 2000
	MaxReviewSubthreadPromptBytes, MaxReviewSubthreadPatchBytes, MaxReviewSubthreadResponseBytes     = 32768, 8192, 16384
	MaxReviewSubthreadFacts, MaxReviewSubthreadHypotheses, MaxReviewSubthreadUnknowns                = 48, 16, 24
	MaxReviewSubthreadSummaryBytes, MaxReviewSubthreadStmtBytes                                      = 2048, 1024
	DefaultReviewSubthreadTimeout                                                                    = 45 * time.Second
)

var (
	validReviewScopes      = map[string]bool{ReviewSubthreadScopeHunk: true, ReviewSubthreadScopeFile: true, ReviewSubthreadScopeDecisionDelta: true}
	validReviewConfNotes   = map[string]bool{"grounded": true, "tentative": true, "speculative": true}
	validReviewUnknownStat = map[string]bool{ReviewUnknownNotObserved: true, ReviewUnknownUnknown: true}
	reviewNumericConfRe    = regexp.MustCompile(`(?i)(?:\bconfidence|уверенность)\s*[:=]?\s*\d{1,3}\s*%`)
)

// ReviewSubthreadValidationError signals fail-closed schema, 0-tool, IFC, or audit rejection.
type ReviewSubthreadValidationError struct{ Reason string }

func (e *ReviewSubthreadValidationError) Error() string { return e.Reason }

// ValidReviewSubthreadScope reports whether kind is hunk, file, or decision_delta.
func ValidReviewSubthreadScope(kind string) bool {
	return validReviewScopes[strings.ToLower(strings.TrimSpace(kind))]
}

type ReviewSubthreadAnchor struct {
	ScopeKind        string `json:"scope_kind"`
	TaskID           string `json:"task_id,omitempty"`
	TaskKey          string `json:"task_key,omitempty"`
	Part             string `json:"part,omitempty"`
	Repo             string `json:"repo,omitempty"`
	RequestID        int64  `json:"request_id,omitempty"`
	CompareRequestID int64  `json:"compare_request_id,omitempty"`
	BaseSHA          string `json:"base_sha,omitempty"`
	BaseTreeSHA      string `json:"base_tree_sha,omitempty"`
	HeadSHA          string `json:"head_sha,omitempty"`
	TreeSHA          string `json:"tree_sha,omitempty"`
	FilePath         string `json:"file_path,omitempty"`
	BlobOID          string `json:"blob_oid,omitempty"`
	HunkHeader       string `json:"hunk_header,omitempty"`
	HunkFingerprint  string `json:"hunk_fingerprint,omitempty"`
	LineKey          string `json:"line_key,omitempty"`
}
type ReviewSubthreadTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
type ReviewSubthreadSnapshotFact struct {
	RequestID          int64  `json:"request_id,omitempty"`
	Repo               string `json:"repo,omitempty"`
	BaseSHA            string `json:"base_sha,omitempty"`
	BaseTreeSHA        string `json:"base_tree_sha,omitempty"`
	HeadSHA            string `json:"head_sha,omitempty"`
	TreeSHA            string `json:"tree_sha,omitempty"`
	FileBlobOID        string `json:"file_blob_oid,omitempty"`
	FileCount          int    `json:"file_count,omitempty"`
	PatchExcerpt       string `json:"patch_excerpt,omitempty"`
	CompareRequestID   int64  `json:"compare_request_id,omitempty"`
	CompareTreeSHA     string `json:"compare_tree_sha,omitempty"`
	CompareFileBlobOID string `json:"compare_file_blob_oid,omitempty"`
	DecisionDeltaPatch string `json:"decision_delta_patch,omitempty"`
}
type ReviewSubthreadFactSheetFact struct {
	BaseSHA             string   `json:"base_sha,omitempty"`
	HeadSHA             string   `json:"head_sha,omitempty"`
	Incomplete          bool     `json:"incomplete,omitempty"`
	IncompleteReason    string   `json:"incomplete_reason,omitempty"`
	FilesChanged        int      `json:"files_changed,omitempty"`
	UnwiredExports      []string `json:"unwired_exports,omitempty"`
	UnwiredRoutes       []string `json:"unwired_routes,omitempty"`
	UnwiredSQL          []string `json:"unwired_sql,omitempty"`
	UnevaluatedPackages []string `json:"unevaluated_packages,omitempty"`
	SurfaceChanges      []string `json:"surface_changes,omitempty"`
	HasBreakingSurface  bool     `json:"has_breaking_surface,omitempty"`
	SideEffects         []string `json:"side_effects,omitempty"`
	ClaimMismatches     []string `json:"claim_mismatches,omitempty"`
}
type ReviewSubthreadEpisodeFact struct {
	RunID          int64    `json:"run_id,omitempty"`
	DispatchID     int64    `json:"dispatch_id,omitempty"`
	Coverage       string   `json:"coverage,omitempty"`
	TotalSteps     int      `json:"total_steps,omitempty"`
	TestRunsFailed int      `json:"test_runs_failed,omitempty"`
	BlindEditPaths []string `json:"blind_edit_paths,omitempty"`
	TurningPoints  []string `json:"turning_points,omitempty"`
	TestArcs       []string `json:"test_arcs,omitempty"`
	AbandonedEdits []string `json:"abandoned_edits,omitempty"`
	FinalDiffFiles []string `json:"final_diff_files,omitempty"`
	ReadFiles      []string `json:"read_files,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
}
type ReviewSubthreadWriteBlobFact struct {
	Seq         int64  `json:"seq"`
	ToolCallID  string `json:"tool_call_id,omitempty"`
	FilePath    string `json:"file_path"`
	PrevBlobOID string `json:"prev_blob_oid,omitempty"`
	NewBlobOID  string `json:"new_blob_oid"`
	OriginKind  string `json:"origin_kind,omitempty"`
}
type ReviewSubthreadLiveTreeFact struct {
	Seq           int64  `json:"seq"`
	TreeSHA       string `json:"tree_sha"`
	ParentTreeSHA string `json:"parent_tree_sha,omitempty"`
	TriggerKind   string `json:"trigger_kind,omitempty"`
	OriginKind    string `json:"origin_kind,omitempty"`
	ActorKind     string `json:"actor_kind,omitempty"`
}
type ReviewSubthreadHunkProvenanceFact struct {
	Classification string   `json:"classification"`
	Observed       bool     `json:"observed"`
	Evidence       []string `json:"evidence,omitempty"`
}
type ReviewSubthreadEvalOutcomeFact struct {
	CheckKey    string `json:"check_key"`
	Source      string `json:"source,omitempty"`
	Passed      bool   `json:"passed"`
	ExitCode    int    `json:"exit_code,omitempty"`
	TreeSHA     string `json:"tree_sha,omitempty"`
	CodeSHA     string `json:"code_sha,omitempty"`
	EvidenceRef string `json:"evidence_ref,omitempty"`
	Detail      string `json:"detail,omitempty"`
}
type ReviewSubthreadSpecRefFact struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Path    string `json:"path,omitempty"`
	Summary string `json:"summary,omitempty"`
}
// ReviewSubthreadGrounding holds exclusively server-verified artifacts for the review subthread.
// Private operator_hunk_note threads are structurally excluded by design (ADR-0063 §5).
type ReviewSubthreadGrounding struct {
	Anchor             ReviewSubthreadAnchor              `json:"anchor"`
	TaskTitle          string                             `json:"task_title,omitempty"`
	PartCriterion      string                             `json:"part_criterion,omitempty"`
	SubmitBody         string                             `json:"submit_body,omitempty"`
	Snapshot           *ReviewSubthreadSnapshotFact       `json:"snapshot,omitempty"`
	FactSheet          *ReviewSubthreadFactSheetFact      `json:"fact_sheet,omitempty"`
	Episode            *ReviewSubthreadEpisodeFact        `json:"episode,omitempty"`
	WriteBlobSnapshots []ReviewSubthreadWriteBlobFact     `json:"write_blob_snapshots,omitempty"`
	LiveTreeSnapshots  []ReviewSubthreadLiveTreeFact      `json:"live_tree_snapshots,omitempty"`
	HunkProvenance     *ReviewSubthreadHunkProvenanceFact `json:"hunk_provenance,omitempty"`
	EvaluatorOutcomes  []ReviewSubthreadEvalOutcomeFact   `json:"evaluator_outcomes,omitempty"`
	SpecRefs           []ReviewSubthreadSpecRefFact       `json:"spec_refs,omitempty"`
	SourceStatus       map[string]string                  `json:"source_status,omitempty"`
}
type ReviewSubthreadObservedFact struct {
	ID             string `json:"id"`
	EpistemicClass string `json:"epistemic_class"`
	Source         string `json:"source"`
	Anchor         string `json:"anchor,omitempty"`
	Statement      string `json:"statement"`
	Cited          bool   `json:"cited"`
}
type ReviewSubthreadHypothesis struct {
	EpistemicClass string   `json:"epistemic_class"`
	Statement      string   `json:"statement"`
	GroundedBy     []string `json:"grounded_by"`
	ConfidenceNote string   `json:"confidence_note"`
}
type ReviewSubthreadUnknown struct {
	Topic  string `json:"topic"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Source string `json:"source"`
}
type ReviewSubthreadInput struct {
	Question  string                   `json:"question"`
	History   []ReviewSubthreadTurn    `json:"history,omitempty"`
	Grounding ReviewSubthreadGrounding `json:"grounding"`
	DryRun    bool                     `json:"dry_run,omitempty"`
	Language  string                   `json:"language,omitempty"`
}
type ReviewSubthreadResult struct {
	Anchor               ReviewSubthreadAnchor         `json:"anchor"`
	Ephemeral            bool                          `json:"ephemeral"`
	ReadOnly             bool                          `json:"read_only"`
	ZeroToolVerified     bool                          `json:"zero_tool_verified"`
	PrivateNotesExcluded bool                          `json:"private_notes_excluded"`
	Executed             bool                          `json:"executed"`
	ProfileID            string                        `json:"profile_id,omitempty"`
	Summary              string                        `json:"summary"`
	ObservedFacts        []ReviewSubthreadObservedFact `json:"observed_facts"`
	AgentHypotheses      []ReviewSubthreadHypothesis   `json:"agent_hypotheses"`
	Unknowns             []ReviewSubthreadUnknown      `json:"unknowns"`
	GroundingStatus      map[string]string             `json:"grounding_status"`
	Prompt               string                        `json:"prompt,omitempty"`
}

type reviewSubthreadModelPayload struct {
	Summary      string                           `json:"summary"`
	CitedFactIDs []string                         `json:"cited_fact_ids"`
	Hypotheses   []reviewSubthreadModelHypothesis `json:"hypotheses"`
	Unknowns     []reviewSubthreadModelUnknown    `json:"unknowns"`
}
type reviewSubthreadModelHypothesis struct {
	Statement      string   `json:"statement"`
	GroundedBy     []string `json:"grounded_by"`
	ConfidenceNote string   `json:"confidence_note,omitempty"`
	EpistemicClass string   `json:"epistemic_class,omitempty"`
}
type reviewSubthreadModelUnknown struct {
	Topic  string `json:"topic"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// ReviewSubthreadSpoke executes an ephemeral, strict 0-write-tool advisor turn
// grounded exclusively on server-verified facts (ADR-0063 §5, ADR-0033).
type ReviewSubthreadSpoke struct {
	ProfileID   string
	BaseProfile RunnerProfile
	Executor    IntakeExecutor
	Auditor     IntakeTextAuditor
	Timeout     time.Duration
}

// Ask enforces BuildZeroToolProfile/ValidateZeroToolProfile, extracts server facts,
// runs the ephemeral 0-tool advisor, and verifies output epistemic boundaries.
func (s *ReviewSubthreadSpoke) Ask(ctx context.Context, input ReviewSubthreadInput) (ReviewSubthreadResult, error) {
	if err := validateReviewSubthreadInput(input); err != nil {
		return ReviewSubthreadResult{}, err
	}
	profile := BuildZeroToolProfile(s.ProfileID, s.BaseProfile)
	if err := ValidateZeroToolProfile(profile); err != nil {
		return ReviewSubthreadResult{}, &ReviewSubthreadValidationError{Reason: "нарушен контракт 0-write-tool: " + err.Error()}
	}
	facts, serverUnknowns, status := BuildReviewSubthreadFacts(input.Grounding)
	prompt := BuildReviewSubthreadPrompt(input, facts, serverUnknowns)
	res := ReviewSubthreadResult{Anchor: input.Grounding.Anchor, Ephemeral: true, ReadOnly: true, ZeroToolVerified: true, PrivateNotesExcluded: true, ProfileID: strings.TrimSpace(s.ProfileID), ObservedFacts: nonNilSlice(facts), AgentHypotheses: []ReviewSubthreadHypothesis{}, Unknowns: nonNilSlice(serverUnknowns), GroundingStatus: status}
	if input.DryRun {
		res.Prompt, res.Summary = prompt, "Режим предварительной сборки контекста (dry_run): модель не вызывалась, собраны только проверенные серверные факты."
		return res, nil
	}
	if s.Executor == nil {
		return ReviewSubthreadResult{}, errors.New("review subthread executor is not configured")
	}
	execCtx := ctx
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}
	rawOut, err := s.Executor.Execute(execCtx, profile, prompt)
	if err != nil {
		return ReviewSubthreadResult{}, err
	}
	parsed, err := ParseReviewSubthreadModelResponse(rawOut, facts, serverUnknowns)
	if err != nil {
		return ReviewSubthreadResult{}, err
	}
	if err := auditReviewSubthreadResponse(ctx, parsed, s.Auditor); err != nil {
		return ReviewSubthreadResult{}, err
	}
	res.Executed, res.Summary = true, parsed.Summary
	res.ObservedFacts, res.AgentHypotheses, res.Unknowns = parsed.ObservedFacts, parsed.AgentHypotheses, parsed.Unknowns
	return res, nil
}

func validateReviewSubthreadInput(input ReviewSubthreadInput) error {
	if q := strings.TrimSpace(input.Question); q == "" || utf8.RuneCountInString(q) > MaxReviewSubthreadQuestionRunes {
		return &ReviewSubthreadValidationError{Reason: fmt.Sprintf("вопрос обязателен и не должен превышать %d символов", MaxReviewSubthreadQuestionRunes)}
	}
	if !ValidReviewSubthreadScope(input.Grounding.Anchor.ScopeKind) || len(input.History) > MaxReviewSubthreadHistoryTurns {
		return &ReviewSubthreadValidationError{Reason: "некорректный scope_kind или превышен лимит истории субтреда"}
	}
	for i, turn := range input.History {
		role := strings.ToLower(strings.TrimSpace(turn.Role))
		if (role != "operator" && role != "advisor") || strings.TrimSpace(turn.Text) == "" || utf8.RuneCountInString(turn.Text) > MaxReviewSubthreadTurnTextRunes {
			return &ReviewSubthreadValidationError{Reason: fmt.Sprintf("некорректная реплика history[%d]", i)}
		}
	}
	return nil
}
type factCollector struct {
	facts    []ReviewSubthreadObservedFact
	unknowns []ReviewSubthreadUnknown
	status   map[string]string
}
func (c *factCollector) addFact(source, anchor, statement string) {
	if stmt := strings.TrimSpace(statement); len(c.facts) < MaxReviewSubthreadFacts && stmt != "" {
		c.facts = append(c.facts, ReviewSubthreadObservedFact{ID: fmt.Sprintf("F%d", len(c.facts)+1), EpistemicClass: ReviewEpistemicObservedFact, Source: source, Anchor: strings.TrimSpace(anchor), Statement: truncateUTF8Bytes(stmt, MaxReviewSubthreadStmtBytes)})
	}
}
func (c *factCollector) markMissing(source, topic, reason string) {
	c.status[source] = ReviewGroundingNotObserved
	if len(c.unknowns) < MaxReviewSubthreadUnknowns {
		c.unknowns = append(c.unknowns, ReviewSubthreadUnknown{Topic: topic, Status: ReviewUnknownNotObserved, Reason: reason, Source: "server"})
	}
}

// BuildReviewSubthreadFacts deterministically extracts server-verified observed_fact
// entries and not_observed gaps from grounding. Models can cite these facts but never forge them.
func BuildReviewSubthreadFacts(g ReviewSubthreadGrounding) ([]ReviewSubthreadObservedFact, []ReviewSubthreadUnknown, map[string]string) {
	c := &factCollector{status: make(map[string]string, 10)}
	maps.Copy(c.status, g.SourceStatus)
	collectSnapshotFacts(c, g)
	collectFactSheetAndEpisodeFacts(c, g)
	collectTwoTierAndProvenanceFacts(c, g)
	collectEvalAndSpecFacts(c, g)
	return nonNilSlice(c.facts), nonNilSlice(c.unknowns), c.status
}

func collectSnapshotFacts(c *factCollector, g ReviewSubthreadGrounding) {
	snap := g.Snapshot
	if snap == nil || (snap.TreeSHA == "" && snap.HeadSHA == "") {
		c.markMissing("git_snapshot", "review_request_git_snapshot", "Неизменяемый снимок review_request_git_snapshot не зафиксирован.")
		return
	}
	c.status["git_snapshot"] = ReviewGroundingObserved
	c.addFact("git_snapshot", cmpOr(snap.TreeSHA, snap.HeadSHA), fmt.Sprintf("Снимок request #%d (repo=%s): tree_sha=%s, base_tree_sha=%s, head_sha=%s, files=%d.", snap.RequestID, snap.Repo, cmpOr(snap.TreeSHA, "n/a"), cmpOr(snap.BaseTreeSHA, "n/a"), cmpOr(snap.HeadSHA, "n/a"), snap.FileCount))
	if g.Anchor.FilePath != "" {
		c.addFact("git_snapshot", g.Anchor.FilePath, fmt.Sprintf("Якорь %s: blob_oid=%s, hunk=%s, line_key=%s.", g.Anchor.FilePath, cmpOr(snap.FileBlobOID, cmpOr(g.Anchor.BlobOID, "not_observed")), cmpOr(g.Anchor.HunkHeader, "file"), cmpOr(g.Anchor.LineKey, "n/a")))
	}
	if strings.EqualFold(g.Anchor.ScopeKind, ReviewSubthreadScopeDecisionDelta) || snap.CompareRequestID > 0 {
		if snap.CompareTreeSHA != "" || snap.DecisionDeltaPatch != "" {
			c.status["decision_delta"] = ReviewGroundingObserved
			c.addFact("decision_delta", fmt.Sprintf("%s..%s", cmpOr(snap.CompareTreeSHA, "prev"), cmpOr(snap.TreeSHA, "cur")), fmt.Sprintf("decision_delta: request #%d (tree=%s) -> request #%d (tree=%s).", snap.CompareRequestID, cmpOr(snap.CompareTreeSHA, "n/a"), snap.RequestID, cmpOr(snap.TreeSHA, "n/a")))
		} else {
			c.markMissing("decision_delta", "decision_delta", "Предыдущий снимок для decision_delta не найден.")
		}
	}
}
func collectFactSheetAndEpisodeFacts(c *factCollector, g ReviewSubthreadGrounding) {
	if fs := g.FactSheet; fs == nil {
		c.markMissing("fact_sheet", "FactSheet", "Commit FactSheet не зафиксирован для данного запроса ревью.")
	} else {
		c.status["fact_sheet"] = ReviewGroundingObserved
		c.addFact("fact_sheet", cmpOr(fs.HeadSHA, g.Anchor.TreeSHA), fmt.Sprintf("FactSheet (%s..%s): files=%d, unwired_exports=%d, unwired_routes=%d, unwired_sql=%d, unevaluated_pkgs=%d, side_effects=%d, claim_mismatches=%d, breaking_surface=%t.", cmpOr(fs.BaseSHA, "n/a"), cmpOr(fs.HeadSHA, "n/a"), fs.FilesChanged, len(fs.UnwiredExports), len(fs.UnwiredRoutes), len(fs.UnwiredSQL), len(fs.UnevaluatedPackages), len(fs.SideEffects), len(fs.ClaimMismatches), fs.HasBreakingSurface))
		if fs.Incomplete {
			c.addFact("fact_sheet", "incomplete", "FactSheet неполный: "+cmpOr(fs.IncompleteReason, "timeout/partial"))
		}
		for _, p := range []struct {
			k string
			v []string
			n int
		}{{"unwired_export", fs.UnwiredExports, 4}, {"unwired_route", fs.UnwiredRoutes, 3}, {"unwired_sql", fs.UnwiredSQL, 3}, {"unevaluated_pkg", fs.UnevaluatedPackages, 4}, {"surface_change", fs.SurfaceChanges, 4}, {"side_effect", fs.SideEffects, 4}, {"claim_mismatch", fs.ClaimMismatches, 4}} {
			appendCappedFacts(c, "fact_sheet", p.k, p.v, p.n)
		}
	}
	if ep := g.Episode; ep == nil {
		c.markMissing("episode_trace", "EpisodeTrace", "Трасса эпизода EpisodeTrace не зафиксирована для данного запуска.")
	} else {
		c.status["episode_trace"] = ReviewGroundingObserved
		c.addFact("episode_trace", fmt.Sprintf("run#%d", ep.RunID), fmt.Sprintf("EpisodeTrace (coverage=%s): steps=%d, failed_tests=%d, tps=%d, arcs=%d, abandoned=%d, blind_edits=%d.", cmpOr(ep.Coverage, "unknown"), ep.TotalSteps, ep.TestRunsFailed, len(ep.TurningPoints), len(ep.TestArcs), len(ep.AbandonedEdits), len(ep.BlindEditPaths)))
		appendCappedFacts(c, "episode_trace", "turning_point", ep.TurningPoints, 5)
		appendCappedFacts(c, "episode_trace", "test_arc", ep.TestArcs, 3)
		appendCappedFacts(c, "episode_trace", "abandoned_edit", ep.AbandonedEdits, 3)
	}
}

func collectTwoTierAndProvenanceFacts(c *factCollector, g ReviewSubthreadGrounding) {
	if len(g.WriteBlobSnapshots) == 0 {
		c.markMissing("write_blob_snapshot", "run_write_blob_snapshot", "Пофайловые blob-снимки Уровня 1 (run_write_blob_snapshot) не зафиксированы.")
	} else {
		c.status["write_blob_snapshot"] = ReviewGroundingObserved
		last := g.WriteBlobSnapshots[len(g.WriteBlobSnapshots)-1]
		c.addFact("write_blob_snapshot", last.FilePath, fmt.Sprintf("run_write_blob_snapshot: всего %d; последний seq=%d file=%s blob=%s origin=%s.", len(g.WriteBlobSnapshots), last.Seq, last.FilePath, last.NewBlobOID, cmpOr(last.OriginKind, "unknown")))
	}
	if len(g.LiveTreeSnapshots) == 0 {
		c.markMissing("live_snapshot", "run_live_snapshot", "Чекпойнтные снимки Уровня 2 (run_live_snapshot) не зафиксированы.")
	} else {
		c.status["live_snapshot"] = ReviewGroundingObserved
		last := g.LiveTreeSnapshots[len(g.LiveTreeSnapshots)-1]
		c.addFact("live_snapshot", last.TreeSHA, fmt.Sprintf("run_live_snapshot: всего %d; последний seq=%d tree=%s trigger=%s origin=%s actor=%s.", len(g.LiveTreeSnapshots), last.Seq, last.TreeSHA, cmpOr(last.TriggerKind, "unknown"), cmpOr(last.OriginKind, "unknown"), cmpOr(last.ActorKind, "unknown")))
	}
	if hp := g.HunkProvenance; hp == nil || !hp.Observed || hp.Classification == "" || hp.Classification == ReviewProvenanceNotObserved {
		c.markMissing("hunk_provenance", "HunkProvenance", "Происхождение hunk (HunkProvenance) не подтверждено снимками или EpisodeTrace.")
	} else {
		c.status["hunk_provenance"] = ReviewGroundingObserved
		detail := fmt.Sprintf("HunkProvenance (%s): classification=%s.", cmpOr(g.Anchor.FilePath, "scope"), hp.Classification)
		if len(hp.Evidence) > 0 {
			detail += " " + strings.Join(hp.Evidence, "; ")
		}
		c.addFact("hunk_provenance", cmpOr(g.Anchor.FilePath, g.Anchor.TreeSHA), detail)
	}
}

func collectEvalAndSpecFacts(c *factCollector, g ReviewSubthreadGrounding) {
	if len(g.EvaluatorOutcomes) == 0 {
		c.markMissing("evaluator", "Evaluator", "Результаты проверок Evaluator (A0) не найдены для данного tree_sha / запроса.")
	} else {
		c.status["evaluator"] = ReviewGroundingObserved
		for i, ev := range g.EvaluatorOutcomes {
			if i >= 8 {
				break
			}
			verdict := "FAIL"
			if ev.Passed {
				verdict = "PASS"
			}
			c.addFact("evaluator", ev.CheckKey, fmt.Sprintf("Evaluator %s (%s): %s (exit=%d, tree=%s). %s", ev.CheckKey, cmpOr(ev.Source, "evaluate"), verdict, ev.ExitCode, cmpOr(ev.TreeSHA, "n/a"), ev.Detail))
		}
	}
	if len(g.SpecRefs) == 0 {
		c.markMissing("specs", "OpenSpec/ADR", "Связанные документы OpenSpec/ADR не сопоставлены с данным якорем.")
		return
	}
	c.status["specs"] = ReviewGroundingObserved
	for i, sp := range g.SpecRefs {
		if i >= 6 {
			break
		}
		stmt := fmt.Sprintf("%s %s: %s", strings.ToUpper(cmpOr(sp.Kind, "spec")), sp.ID, cmpOr(sp.Title, sp.Path))
		if sp.Summary != "" {
			stmt += " — " + sp.Summary
		}
		c.addFact("spec", cmpOr(sp.ID, sp.Path), stmt)
	}
}
func appendCappedFacts(c *factCollector, source, prefix string, items []string, limit int) {
	for i, item := range items {
		if i >= limit {
			break
		}
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			c.addFact(source, prefix, prefix+": "+trimmed)
		}
	}
}

// BuildReviewSubthreadPrompt formats a bounded, redacted, strict-JSON read-only advisor prompt.
func BuildReviewSubthreadPrompt(input ReviewSubthreadInput, facts []ReviewSubthreadObservedFact, unknowns []ReviewSubthreadUnknown) string {
	var b strings.Builder
	a := input.Grounding.Anchor
	fmt.Fprintf(&b, "# Read-only Review Subthread (LLM-as-Advisor, 0 write tools) — %s %s\nLanguage: %s. Mode: STRICT READ-ONLY ADVISOR (0 tools, no edits, no shell, no mutations). Private operator_hunk_note excluded.\nRules: cite ONLY F1..Fn in cited_fact_ids/grounded_by; put ALL reasoning in hypotheses (epistemic_class=\"agent_hypothesis\"); report missing evidence in unknowns (not_observed|unknown); NO numeric confidence percentages.\nReturn SINGLE JSON: {\"summary\":\"...\",\"cited_fact_ids\":[\"F1\"],\"hypotheses\":[{\"statement\":\"...\",\"grounded_by\":[\"F1\"],\"confidence_note\":\"grounded|tentative|speculative\",\"epistemic_class\":\"agent_hypothesis\"}],\"unknowns\":[{\"topic\":\"...\",\"status\":\"not_observed|unknown\",\"reason\":\"...\"}]}\n\n## Anchor\nscope=%s task=%s part=%s request=%d tree_sha=%s file=%s hunk=%s line_key=%s\n",
		cmpOr(a.TaskKey, a.TaskID), a.Part, cmpOr(strings.TrimSpace(input.Language), "ru"), a.ScopeKind, cmpOr(a.TaskKey, a.TaskID), a.Part, a.RequestID, cmpOr(a.TreeSHA, "n/a"), cmpOr(a.FilePath, "n/a"), cmpOr(a.HunkHeader, "n/a"), cmpOr(a.LineKey, "n/a"))
	if input.Grounding.TaskTitle != "" {
		fmt.Fprintf(&b, "title=%s\n", truncateUTF8Bytes(input.Grounding.TaskTitle, 240))
	}
	if input.Grounding.PartCriterion != "" {
		fmt.Fprintf(&b, "criterion=%s\n", truncateUTF8Bytes(input.Grounding.PartCriterion, 400))
	}
	b.WriteString("\n## Server-Verified Observed Facts\n")
	for _, f := range facts {
		fmt.Fprintf(&b, "- [%s] (%s, anchor=%s) %s\n", f.ID, f.Source, cmpOr(f.Anchor, "-"), f.Statement)
	}
	if len(unknowns) > 0 {
		b.WriteString("\n## Unobserved Sources\n")
		for _, u := range unknowns {
			fmt.Fprintf(&b, "- %s [%s]: %s\n", u.Topic, u.Status, u.Reason)
		}
	}
	if snap := input.Grounding.Snapshot; snap != nil {
		if delta := strings.TrimSpace(snap.DecisionDeltaPatch); delta != "" {
			fmt.Fprintf(&b, "\n## Decision Delta Patch\n```diff\n%s\n```\n", truncateUTF8Bytes(delta, MaxReviewSubthreadPatchBytes/2))
		}
		if patch := strings.TrimSpace(snap.PatchExcerpt); patch != "" {
			fmt.Fprintf(&b, "\n## Snapshot Diff Excerpt\n```diff\n%s\n```\n", truncateUTF8Bytes(patch, MaxReviewSubthreadPatchBytes/2))
		}
	}
	if len(input.History) > 0 {
		b.WriteString("\n## Ephemeral Subthread History\n")
		for _, turn := range input.History {
			fmt.Fprintf(&b, "- %s: %s\n", strings.ToLower(strings.TrimSpace(turn.Role)), truncateUTF8Bytes(strings.TrimSpace(turn.Text), 600))
		}
	}
	fmt.Fprintf(&b, "\n## Operator Question\n%s\n", strings.TrimSpace(input.Question))
	return truncateUTF8Bytes(redactPromptSecrets(b.String(), nil), MaxReviewSubthreadPromptBytes)
}

// ParseReviewSubthreadModelResponse parses model JSON strictly while keeping observed_fact
// exclusively server-authored and all model claims tagged agent_hypothesis.
func ParseReviewSubthreadModelResponse(raw string, serverFacts []ReviewSubthreadObservedFact, serverUnknowns []ReviewSubthreadUnknown) (ReviewSubthreadResult, error) {
	if len(raw) > MaxReviewSubthreadResponseBytes*2 {
		return ReviewSubthreadResult{}, &ReviewSubthreadValidationError{Reason: "ответ Review Subthread превышает допустимый размер"}
	}
	var payload reviewSubthreadModelPayload
	if err := decodeStrictIntake(raw, &payload, "ReviewSubthreadResponse"); err != nil {
		return ReviewSubthreadResult{}, &ReviewSubthreadValidationError{Reason: err.Error()}
	}
	summary := strings.TrimSpace(payload.Summary)
	if summary == "" || len(summary) > MaxReviewSubthreadSummaryBytes || reviewNumericConfRe.MatchString(summary) {
		return ReviewSubthreadResult{}, &ReviewSubthreadValidationError{Reason: "summary пустой, превышает лимит или содержит числовые проценты уверенности"}
	}
	validIDs, facts, cited := make(map[string]bool, len(serverFacts)), slices.Clone(serverFacts), make(map[string]bool, len(payload.CitedFactIDs))
	for _, f := range facts {
		validIDs[f.ID] = true
	}
	for _, id := range payload.CitedFactIDs {
		if norm := strings.ToUpper(strings.TrimSpace(id)); validIDs[norm] {
			cited[norm] = true
		}
	}
	hyps, err := parseReviewHypotheses(payload.Hypotheses, validIDs, cited)
	if err != nil {
		return ReviewSubthreadResult{}, err
	}
	for i := range facts {
		facts[i].Cited, facts[i].EpistemicClass = cited[facts[i].ID], ReviewEpistemicObservedFact
	}
	return ReviewSubthreadResult{Summary: summary, ObservedFacts: nonNilSlice(facts), AgentHypotheses: nonNilSlice(hyps), Unknowns: nonNilSlice(mergeReviewSubthreadUnknowns(serverUnknowns, payload.Unknowns))}, nil
}

func parseReviewHypotheses(raw []reviewSubthreadModelHypothesis, validIDs, cited map[string]bool) ([]ReviewSubthreadHypothesis, error) {
	if len(raw) > MaxReviewSubthreadHypotheses {
		return nil, &ReviewSubthreadValidationError{Reason: fmt.Sprintf("число agent_hypothesis (%d) превышает лимит %d", len(raw), MaxReviewSubthreadHypotheses)}
	}
	hyps := make([]ReviewSubthreadHypothesis, 0, len(raw))
	for i, h := range raw {
		stmt := strings.TrimSpace(h.Statement)
		if stmt == "" || len(stmt) > MaxReviewSubthreadStmtBytes || reviewNumericConfRe.MatchString(stmt) {
			return nil, &ReviewSubthreadValidationError{Reason: fmt.Sprintf("некорректная гипотеза[%d] или запрещённые проценты уверенности", i)}
		}
		if ec := strings.TrimSpace(h.EpistemicClass); ec != "" && ec != ReviewEpistemicAgentHypothesis {
			return nil, &ReviewSubthreadValidationError{Reason: fmt.Sprintf("гипотеза[%d] не может иметь epistemic_class=%q", i, ec)}
		}
		grounded, seenRef := make([]string, 0, len(h.GroundedBy)), make(map[string]bool, len(h.GroundedBy))
		for _, ref := range h.GroundedBy {
			if norm := strings.ToUpper(strings.TrimSpace(ref)); validIDs[norm] && !seenRef[norm] {
				seenRef[norm], cited[norm] = true, true
				grounded = append(grounded, norm)
			}
		}
		note := strings.ToLower(strings.TrimSpace(h.ConfidenceNote))
		if !validReviewConfNotes[note] {
			note = map[bool]string{true: "grounded", false: "tentative"}[len(grounded) > 0]
		}
		hyps = append(hyps, ReviewSubthreadHypothesis{EpistemicClass: ReviewEpistemicAgentHypothesis, Statement: stmt, GroundedBy: grounded, ConfidenceNote: note})
	}
	return hyps, nil
}
func mergeReviewSubthreadUnknowns(serverUnknowns []ReviewSubthreadUnknown, modelUnknowns []reviewSubthreadModelUnknown) []ReviewSubthreadUnknown {
	out, seen := make([]ReviewSubthreadUnknown, 0, len(serverUnknowns)+len(modelUnknowns)), make(map[string]bool, len(serverUnknowns)+len(modelUnknowns))
	for _, u := range serverUnknowns {
		if key := strings.ToLower(strings.TrimSpace(u.Topic)); key != "" && !seen[key] && len(out) < MaxReviewSubthreadUnknowns {
			seen[key] = true
			out = append(out, u)
		}
	}
	for _, mu := range modelUnknowns {
		topic, reason := strings.TrimSpace(mu.Topic), strings.TrimSpace(mu.Reason)
		key := strings.ToLower(topic)
		if topic == "" || reason == "" || seen[key] || len(out) >= MaxReviewSubthreadUnknowns {
			continue
		}
		seen[key] = true
		st := strings.ToLower(strings.TrimSpace(mu.Status))
		if !validReviewUnknownStat[st] {
			st = ReviewUnknownUnknown
		}
		out = append(out, ReviewSubthreadUnknown{Topic: truncateUTF8Bytes(topic, 160), Status: st, Reason: truncateUTF8Bytes(reason, MaxReviewSubthreadStmtBytes), Source: "advisor"})
	}
	return out
}
func auditReviewSubthreadResponse(ctx context.Context, res ReviewSubthreadResult, auditor IntakeTextAuditor) error {
	lines := append(make([]string, 0, 1+len(res.AgentHypotheses)+len(res.Unknowns)), res.Summary)
	for _, h := range res.AgentHypotheses {
		lines = append(lines, h.Statement)
	}
	for _, u := range res.Unknowns {
		if u.Source == "advisor" {
			lines = append(lines, u.Topic+": "+u.Reason)
		}
	}
	corpus := strings.Join(lines, "\n")
	if intakeDirectiveRe.MatchString(corpus) {
		return &ReviewSubthreadValidationError{Reason: "обнаружена скрытая директива prompt-injection в ответе Review Subthread"}
	}
	if auditor != nil {
		if findings, err := auditor(ctx, "review_subthread_response", corpus); err != nil || len(findings) > 0 {
			return &ReviewSubthreadValidationError{Reason: fmt.Sprintf("аудит безопасности отклонил ответ Review Subthread: %v %s", err, strings.Join(findings, "; "))}
		}
	}
	return nil
}
// MarshalJSONBounded marshals ReviewSubthreadResult and verifies size bounds.
func (r ReviewSubthreadResult) MarshalJSONBounded() ([]byte, error) {
	raw, err := json.Marshal(r)
	if err == nil && len(raw) > MaxReviewSubthreadResponseBytes*4 {
		return nil, &ReviewSubthreadValidationError{Reason: "сериализованный ответ Review Subthread превышает лимит"}
	}
	return raw, err
}

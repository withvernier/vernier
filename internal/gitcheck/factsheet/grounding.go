package factsheet

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	EpistemicVerified                 = "verified"
	EpistemicSelfReportedOnly         = "self_reported_only"
	EpistemicContradicted             = "contradicted"
	IssueKindUnobservedReadClaim      = "unobserved_read_claim"
	IssueKindStaleTestClaim           = "stale_test_claim"
	IssueKindUnobservedFailureClaim   = "unobserved_failure_claim"
	IssueKindUnverifiedTPRef          = "unverified_tp_ref"
	IssueKindUnexplainedAbandonedEdit = "unexplained_abandoned_edit"
	IssueKindUnexplainedFriction      = "unexplained_friction"
	SeverityContradicted              = "contradicted"
	SeverityOmittedSignal             = "omitted_signal"
	SeverityWarning                   = "warning"
)

// ProcessTrace is a decoupled process-evidence view consumed by GroundChronicle
// without importing internal/coordinator.
type ProcessTrace struct {
	Coverage           string               `json:"coverage"`
	TestRuns           int                  `json:"test_runs"`
	TestRunsPassed     int                  `json:"test_runs_passed"`
	TestRunsFailed     int                  `json:"test_runs_failed"`
	EditsAfterLastTest int                  `json:"edits_after_last_test"`
	TurningPoints      []TraceTurningPoint  `json:"turning_points,omitempty"`
	TestArcs           []TraceTestArc       `json:"test_arcs,omitempty"`
	AbandonedEdits     []TraceAbandonedEdit `json:"abandoned_edits,omitempty"`
	ReadFiles          []string             `json:"read_files,omitempty"`
	FinalDiffFiles     []string             `json:"final_diff_files,omitempty"`
	BlindEditFiles     []string             `json:"blind_edit_files,omitempty"`
}

// TraceTurningPoint describes one observed process turning point.
type TraceTurningPoint struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Subtype string   `json:"subtype,omitempty"`
	Code    string   `json:"code,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Repeat  int      `json:"repeat,omitempty"`
}

// TraceTestArc summarizes one observed test failure and recovery arc.
type TraceTestArc struct {
	FailTP      string   `json:"fail_tp"`
	PassTP      string   `json:"pass_tp,omitempty"`
	Status      string   `json:"status"`
	PivotKind   string   `json:"pivot_kind,omitempty"`
	FailedTests []string `json:"failed_tests,omitempty"`
	Packages    []string `json:"packages,omitempty"`
}

// TraceAbandonedEdit describes an in-repo file written during the run and absent from the final diff.
type TraceAbandonedEdit struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	WriteOps    int    `json:"write_ops"`
	AfterFailTP string `json:"after_fail_tp,omitempty"`
}

// ClosingNote carries structured summary items submitted alongside submitBody.
type ClosingNote struct {
	Summary string     `json:"summary,omitempty"`
	Items   []NoteItem `json:"items,omitempty"`
}

// NoteItem is one structured statement inside a ClosingNote.
type NoteItem struct {
	ID      string   `json:"id,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Text    string   `json:"text"`
	Paths   []string `json:"paths,omitempty"`
	Refs    []string `json:"refs,omitempty"`
	Claimed string   `json:"claimed,omitempty"`
}

// GroundedIssue records one process-grounding contradiction or omitted signal.
type GroundedIssue struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Claim    string `json:"claim,omitempty"`
	Detail   string `json:"detail"`
	Ref      string `json:"ref,omitempty"`
}

// GroundedNoteItem attaches an epistemic verification status to a NoteItem.
type GroundedNoteItem struct {
	Item      NoteItem `json:"item"`
	Epistemic string   `json:"epistemic"`
	Reasons   []string `json:"reasons,omitempty"`
}

// GroundingReport is the deterministic verification output of GroundChronicle.
type GroundingReport struct {
	SuppressedClaims []ClaimMismatch    `json:"suppressed_claims,omitempty"`
	RemainingClaims  []ClaimMismatch    `json:"remaining_claims,omitempty"`
	Issues           []GroundedIssue    `json:"issues,omitempty"`
	NoteItems        []GroundedNoteItem `json:"note_items,omitempty"`
}

var (
	reGreenTestClaim  = regexp.MustCompile(`(?i)(?:тесты\s+(?:зелёные|зеленые|прошли|пройдены|успешны|ok|ок)|проверено(?:\s+тестами)?|tests?\s+(?:are\s+)?(?:green|passing|passed|clean|ok)|verified\s+(?:by|with)\s+tests?)`)
	reNegatedTest     = regexp.MustCompile(`(?i)(?:не\s+прошл|не\s+зелён|не\s+зелен|не\s+проверен|not\s+pass|did\s+not\s+pass|didn't\s+pass|tests?\s+fail)`)
	reTestNameToken   = regexp.MustCompile(`\b(Test[A-Z][A-Za-z0-9_/-]*|test_[a-z0-9_]+)\b`)
	reFailureContext  = regexp.MustCompile(`(?i)(?:\bfail(?:ed|ing|s|ure)?\b|\bbroke(?:n)?\b|\bpanic(?:ked|s)?\b|\berror\b|упал[аои]?|падал[аои]?|провалил|сломал|ошибк)`)
	reTPRef           = regexp.MustCompile(`(?i)^tp-\d+$`)
	reNoIssuesClaim   = regexp.MustCompile(`(?i)(?:без\s+проблем|проблем\s+не\s+было|без\s+сбоев|без\s+отказов|без\s+ошибок|с\s+первого\s+раза|прошл[оа]\s+гладко|no\s+issues|no\s+problems|no\s+errors|no\s+friction|without\s+(?:any\s+)?(?:issues|problems|errors)|clean\s+run|on\s+the\s+first\s+try|went\s+smoothly)`)
	reFrictionMention = regexp.MustCompile(`(?i)(?:\bhook(?:_deny)?\b|\bdenied\b|\bdeny\b|\bblocked\b|\brot(?:_trigger)?\b|\bcompact(?:ion|ed)?\b|\bthrash|хук|отклон|заблок|повтор|ротац|компакц)`)
	reClauseSplit     = regexp.MustCompile(`[.!?\n;]+`)
)

type groundingIndex struct {
	deletedNewPaths, observedPaths, nonexistentPaths map[string]bool
	knownTPIDs, observedFailedTests                  map[string]bool
	hasUnresolvedArc, hasHookDeny, hasRotTrigger     bool
	fullCoverage                                     bool
	totalHookDenies, editsAfterLastTest              int
	testRunsFailed                                   int
}

// GroundChronicle cross-checks FactSheet claims, submitBody, and ClosingNote against ProcessTrace.
func GroundChronicle(sheet *FactSheet, trace *ProcessTrace, submitBody string, note *ClosingNote) GroundingReport {
	var report GroundingReport
	idx := buildGroundingIndex(sheet, trace)

	if sheet != nil && len(sheet.Claims) > 0 {
		report.RemainingClaims, report.SuppressedClaims = FilterNonexistentPathClaims(sheet.Claims, idx.deletedNewPaths)
		for _, c := range report.RemainingClaims {
			if c.Kind == ClaimKindNonexistentPath {
				idx.nonexistentPaths[normalizeGroundingPath(c.Claim)] = true
			}
		}
	}

	combinedText := buildCombinedNarrative(submitBody, note)
	mentionedPaths := collectMentionedPaths(submitBody, note)
	if trace != nil {
		report.Issues = append(report.Issues, checkUnobservedReadClaims(mentionedPaths, idx)...)
		report.Issues = append(report.Issues, checkStaleTestClaim(combinedText, idx)...)
		report.Issues = append(report.Issues, checkUnobservedFailureClaims(combinedText, idx)...)
		report.Issues = append(report.Issues, checkUnverifiedTPRefs(note, idx)...)
		report.Issues = append(report.Issues, checkUnexplainedAbandonedEdits(trace, combinedText, mentionedPaths)...)
		report.Issues = append(report.Issues, checkUnexplainedFriction(combinedText, idx)...)
	}
	if note != nil && len(note.Items) > 0 {
		report.NoteItems = make([]GroundedNoteItem, 0, len(note.Items))
		for _, item := range note.Items {
			report.NoteItems = append(report.NoteItems, tagNoteItem(item, trace, idx))
		}
	}
	sortGroundedIssues(report.Issues)
	return report
}

func buildGroundingIndex(sheet *FactSheet, trace *ProcessTrace) groundingIndex {
	idx := groundingIndex{
		deletedNewPaths: make(map[string]bool), observedPaths: make(map[string]bool),
		nonexistentPaths: make(map[string]bool), knownTPIDs: make(map[string]bool),
		observedFailedTests: make(map[string]bool),
	}
	if sheet != nil {
		for _, sc := range sheet.Surface.Changes {
			if p := normalizeGroundingPath(sc.File); p != "" {
				idx.observedPaths[p] = true
			}
		}
	}
	if trace == nil {
		return idx
	}
	idx.fullCoverage = strings.EqualFold(strings.TrimSpace(trace.Coverage), "full")
	idx.editsAfterLastTest, idx.testRunsFailed = trace.EditsAfterLastTest, trace.TestRunsFailed
	for _, list := range [][]string{trace.ReadFiles, trace.FinalDiffFiles} {
		for _, p := range list {
			if norm := normalizeGroundingPath(p); norm != "" {
				idx.observedPaths[norm] = true
			}
		}
	}
	for _, ae := range trace.AbandonedEdits {
		if norm := normalizeGroundingPath(ae.Path); norm != "" {
			idx.observedPaths[norm] = true
			if strings.EqualFold(strings.TrimSpace(ae.Kind), "deleted_new") {
				idx.deletedNewPaths[norm] = true
			}
		}
	}
	for _, tp := range trace.TurningPoints {
		if id := strings.ToLower(strings.TrimSpace(tp.ID)); id != "" {
			idx.knownTPIDs[id] = true
		}
		switch strings.ToLower(strings.TrimSpace(tp.Kind)) {
		case "hook_deny":
			idx.hasHookDeny = true
			idx.totalHookDenies += max(tp.Repeat, 1)
		case "rot_trigger":
			idx.hasRotTrigger = true
		}
	}
	for _, arc := range trace.TestArcs {
		if strings.EqualFold(strings.TrimSpace(arc.Status), "unresolved") {
			idx.hasUnresolvedArc = true
		}
		for _, tname := range arc.FailedTests {
			if trimmed := strings.TrimSpace(tname); trimmed != "" {
				idx.observedFailedTests[trimmed] = true
			}
		}
	}
	return idx
}

func checkUnobservedReadClaims(mentionedPaths []string, idx groundingIndex) []GroundedIssue {
	if !idx.fullCoverage {
		return nil
	}
	var out []GroundedIssue
	for _, p := range mentionedPaths {
		if idx.observedPaths[p] || idx.nonexistentPaths[p] {
			continue
		}
		out = append(out, GroundedIssue{
			Kind: IssueKindUnobservedReadClaim, Severity: SeverityContradicted, Claim: p,
			Detail: fmt.Sprintf("path %q was referenced in the report but not observed in read_files, final_diff_files, or abandoned_edits", p),
		})
	}
	return out
}

func checkStaleTestClaim(text string, idx groundingIndex) []GroundedIssue {
	if idx.editsAfterLastTest <= 0 && !idx.hasUnresolvedArc {
		return nil
	}
	phrase := findGreenTestClaim(text)
	if phrase == "" {
		return nil
	}
	detail := fmt.Sprintf("report claims tests are green, but %d edit(s) occurred after the last test run", idx.editsAfterLastTest)
	if idx.hasUnresolvedArc {
		detail = "report claims tests are green, but the trace still has an unresolved test failure arc"
	}
	return []GroundedIssue{{Kind: IssueKindStaleTestClaim, Severity: SeverityContradicted, Claim: phrase, Detail: detail}}
}

func checkUnobservedFailureClaims(text string, idx groundingIndex) []GroundedIssue {
	var out []GroundedIssue
	for _, tname := range extractClaimedFailedTests(text) {
		if idx.testRunsFailed > 0 && matchesObservedFailedTest(tname, idx.observedFailedTests) {
			continue
		}
		out = append(out, GroundedIssue{
			Kind: IssueKindUnobservedFailureClaim, Severity: SeverityContradicted, Claim: tname,
			Detail: fmt.Sprintf("report claims test %q failed, but it was not observed in failed test arcs (failed runs=%d)", tname, idx.testRunsFailed),
		})
	}
	return out
}

func checkUnverifiedTPRefs(note *ClosingNote, idx groundingIndex) []GroundedIssue {
	if note == nil || len(note.Items) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []GroundedIssue
	for _, item := range note.Items {
		for _, ref := range item.Refs {
			trimmed := strings.TrimSpace(ref)
			lower := strings.ToLower(trimmed)
			if !reTPRef.MatchString(lower) || idx.knownTPIDs[lower] || seen[lower] {
				continue
			}
			seen[lower] = true
			out = append(out, GroundedIssue{
				Kind: IssueKindUnverifiedTPRef, Severity: SeverityContradicted, Claim: trimmed, Ref: trimmed,
				Detail: fmt.Sprintf("turning point reference %q does not exist in trace turning_points", trimmed),
			})
		}
	}
	return out
}

func checkUnexplainedAbandonedEdits(trace *ProcessTrace, combinedText string, mentionedPaths []string) []GroundedIssue {
	if len(trace.AbandonedEdits) == 0 {
		return nil
	}
	mentionedSet := make(map[string]bool, len(mentionedPaths))
	for _, p := range mentionedPaths {
		mentionedSet[p] = true
	}
	lowerText := strings.ToLower(combinedText)
	var out []GroundedIssue
	for _, ae := range trace.AbandonedEdits {
		if ae.WriteOps < 2 && strings.TrimSpace(ae.AfterFailTP) == "" {
			continue
		}
		norm := normalizeGroundingPath(ae.Path)
		if norm == "" || mentionedSet[norm] || strings.Contains(lowerText, strings.ToLower(norm)) {
			continue
		}
		out = append(out, GroundedIssue{
			Kind: IssueKindUnexplainedAbandonedEdit, Severity: SeverityOmittedSignal,
			Claim: norm, Ref: strings.TrimSpace(ae.AfterFailTP),
			Detail: fmt.Sprintf("abandoned edit %q (%s, write_ops=%d) is not mentioned in submitBody or ClosingNote", norm, ae.Kind, ae.WriteOps),
		})
	}
	return out
}

func checkUnexplainedFriction(text string, idx groundingIndex) []GroundedIssue {
	if !idx.hasHookDeny && !idx.hasRotTrigger {
		return nil
	}
	if m := reNoIssuesClaim.FindString(text); m != "" {
		return []GroundedIssue{{
			Kind: IssueKindUnexplainedFriction, Severity: SeverityContradicted, Claim: strings.TrimSpace(m),
			Detail: "report claims an issue-free run despite observed hook_deny or rot_trigger events",
		}}
	}
	if (idx.hasRotTrigger || idx.totalHookDenies >= 2) && !reFrictionMention.MatchString(text) {
		return []GroundedIssue{{
			Kind: IssueKindUnexplainedFriction, Severity: SeverityOmittedSignal,
			Detail: "significant process friction (rot_trigger or repeated hook_deny) was omitted from the report",
		}}
	}
	return nil
}

func tagNoteItem(item NoteItem, trace *ProcessTrace, idx groundingIndex) GroundedNoteItem {
	var contradictions []string
	hasAnchor := false
	for _, ref := range item.Refs {
		trimmed := strings.TrimSpace(ref)
		lower := strings.ToLower(trimmed)
		if !reTPRef.MatchString(lower) {
			continue
		}
		if idx.knownTPIDs[lower] {
			hasAnchor = true
		} else {
			contradictions = append(contradictions, "unverified_tp_ref:"+trimmed)
		}
	}
	for _, p := range collectItemPaths(item) {
		switch {
		case idx.nonexistentPaths[p]:
			contradictions = append(contradictions, "nonexistent_path:"+p)
		case idx.observedPaths[p]:
			hasAnchor = true
		case idx.fullCoverage:
			contradictions = append(contradictions, "unobserved_read:"+p)
		}
	}
	if trace != nil {
		if (idx.editsAfterLastTest > 0 || idx.hasUnresolvedArc) && findGreenTestClaim(item.Text) != "" {
			contradictions = append(contradictions, IssueKindStaleTestClaim)
		}
		for _, tname := range extractClaimedFailedTests(item.Text) {
			if idx.testRunsFailed > 0 && matchesObservedFailedTest(tname, idx.observedFailedTests) {
				hasAnchor = true
			} else {
				contradictions = append(contradictions, "unobserved_failure:"+tname)
			}
		}
		if (idx.hasHookDeny || idx.hasRotTrigger) && reNoIssuesClaim.MatchString(item.Text) {
			contradictions = append(contradictions, IssueKindUnexplainedFriction)
		}
	}
	if len(contradictions) > 0 {
		return GroundedNoteItem{Item: item, Epistemic: EpistemicContradicted, Reasons: contradictions}
	}
	if hasAnchor {
		return GroundedNoteItem{Item: item, Epistemic: EpistemicVerified}
	}
	return GroundedNoteItem{Item: item, Epistemic: EpistemicSelfReportedOnly}
}

func buildCombinedNarrative(submitBody string, note *ClosingNote) string {
	var parts []string
	if s := strings.TrimSpace(submitBody); s != "" {
		parts = append(parts, s)
	}
	if note != nil {
		if s := strings.TrimSpace(note.Summary); s != "" {
			parts = append(parts, s)
		}
		for _, item := range note.Items {
			if s := strings.TrimSpace(item.Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func collectMentionedPaths(submitBody string, note *ClosingNote) []string {
	seen := make(map[string]bool)
	var out []string
	addList := func(paths []string) {
		for _, raw := range paths {
			if p := normalizeGroundingPath(raw); p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	addList(extractClaimedPaths(submitBody))
	if note != nil {
		addList(extractClaimedPaths(note.Summary))
		for _, item := range note.Items {
			addList(collectItemPaths(item))
		}
	}
	slices.Sort(out)
	return out
}

func collectItemPaths(item NoteItem) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range [][]string{item.Paths, extractClaimedPaths(item.Text)} {
		for _, raw := range list {
			if p := normalizeGroundingPath(raw); p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}

func findGreenTestClaim(text string) string {
	for _, clause := range reClauseSplit.Split(text, -1) {
		trimmed := strings.TrimSpace(clause)
		if trimmed == "" || reNegatedTest.MatchString(trimmed) {
			continue
		}
		if m := broadTestClaimRe.FindString(trimmed); m != "" {
			return strings.TrimSpace(m)
		}
		if m := reGreenTestClaim.FindString(trimmed); m != "" {
			return strings.TrimSpace(m)
		}
	}
	return ""
}

func extractClaimedFailedTests(text string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, clause := range reClauseSplit.Split(text, -1) {
		if !reFailureContext.MatchString(clause) {
			continue
		}
		for _, m := range reTestNameToken.FindAllStringSubmatch(clause, -1) {
			if len(m) >= 2 {
				if name := strings.TrimSpace(m[1]); name != "" && !seen[name] {
					seen[name] = true
					out = append(out, name)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func matchesObservedFailedTest(claimed string, observed map[string]bool) bool {
	if observed[claimed] {
		return true
	}
	for obs := range observed {
		if strings.HasPrefix(obs, claimed+"/") || strings.HasPrefix(claimed, obs+"/") {
			return true
		}
	}
	return false
}

func normalizeGroundingPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = path.Clean(strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "./"))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") {
		return ""
	}
	return p
}

func sortGroundedIssues(issues []GroundedIssue) {
	slices.SortFunc(issues, func(a, b GroundedIssue) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		if a.Claim != b.Claim {
			return strings.Compare(a.Claim, b.Claim)
		}
		return strings.Compare(a.Ref, b.Ref)
	})
}

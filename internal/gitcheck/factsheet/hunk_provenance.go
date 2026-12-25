package factsheet

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

// ProvenanceLabel classifies the deterministic origin of a changed file or hunk (ADR-0061 §3).
type ProvenanceLabel string

const (
	ProvenanceAgentObserved  ProvenanceLabel = "agent_observed"
	ProvenanceBlindEdit      ProvenanceLabel = "blind_edit"
	ProvenanceCarriedOver    ProvenanceLabel = "carried_over"
	ProvenanceHumanDirect    ProvenanceLabel = "human_direct"
	ProvenanceUnobservedDiff ProvenanceLabel = "unobserved_diff"
	ProvenanceNotObserved    ProvenanceLabel = "not_observed"

	EpistemicObservedFact = "observed_fact"
	EpistemicNotObserved  = "not_observed"

	CoverageFull    = "full"
	CoveragePartial = "partial"
	CoverageNone    = "none"
	CoverageUnknown = "unknown"

	ReasonCarriedOverBlob        = "matched_prev_decision_blob"
	ReasonConfirmedHumanDirect   = "confirmed_human_direct"
	ReasonIncompleteCoverage     = "incomplete_trace_coverage"
	ReasonBlindEditObserved      = "blind_edit_tp"
	ReasonAgentBlobMatched       = "blob_snapshot_matched"
	ReasonAgentReadAndWritten    = "read_and_written"
	ReasonAgentWritten           = "observed_write_event"
	ReasonNoObservedWriteEvent   = "no_observed_write_event"
	ReasonBlobMismatchAfterWrite = "blob_mismatch_after_agent_write"
)

// DiffFileBlob represents one file entry in diff(base, head) with full Git blob OIDs.
type DiffFileBlob struct {
	Path       string `json:"path"`
	Status     string `json:"status,omitempty"`
	OldBlobOID string `json:"old_blob_oid,omitempty"`
	NewBlobOID string `json:"new_blob_oid,omitempty"`
}

// WriteBlobSnapshotInput describes one Level-1 O(1) blob snapshot recorded on PostToolUse/EventToolEnd.
type WriteBlobSnapshotInput struct {
	Path        string `json:"path"`
	PrevBlobOID string `json:"prev_blob_oid,omitempty"`
	NewBlobOID  string `json:"new_blob_oid,omitempty"`
	OriginKind  string `json:"origin_kind,omitempty"`
}

// HumanDirectEditInput describes a server-confirmed direct human edit (e.g. hold_release, vrn pair, operator accept).
type HumanDirectEditInput struct {
	Path       string `json:"path"`
	NewBlobOID string `json:"new_blob_oid,omitempty"`
	ActorID    string `json:"actor_id,omitempty"`
}

// HunkInput describes one diff hunk extracted from a patch, keyed by content rather than unstable line numbers.
type HunkInput struct {
	Header   string   `json:"header"`
	OldLines []string `json:"old_lines,omitempty"`
	NewLines []string `json:"new_lines,omitempty"`
}

// ProvenanceInput supplies deterministic Git, snapshot, and trace facts for HunkProvenance classification.
type ProvenanceInput struct {
	RunID              int64                    `json:"run_id,omitempty"`
	Coverage           string                   `json:"coverage,omitempty"`
	Trace              *ProcessTrace            `json:"trace,omitempty"`
	WrittenFiles       []string                 `json:"written_files,omitempty"`
	ReadFiles          []string                 `json:"read_files,omitempty"`
	BlindEditFiles     []string                 `json:"blind_edit_files,omitempty"`
	DiffFiles          []DiffFileBlob           `json:"diff_files,omitempty"`
	PrevDecisionBlobs  map[string]string        `json:"prev_decision_blobs,omitempty"`
	WriteBlobSnapshots []WriteBlobSnapshotInput `json:"write_blob_snapshots,omitempty"`
	HumanDirectEdits   []HumanDirectEditInput   `json:"human_direct_edits,omitempty"`
	HunksByPath        map[string][]HunkInput   `json:"hunks_by_path,omitempty"`
}

// HunkProvenance attaches blob-anchored provenance and content fingerprint to a single diff hunk.
type HunkProvenance struct {
	Path            string          `json:"path"`
	OldBlobOID      string          `json:"old_blob_oid,omitempty"`
	NewBlobOID      string          `json:"new_blob_oid,omitempty"`
	HunkHeader      string          `json:"hunk_header"`
	HunkFingerprint string          `json:"hunk_fingerprint"`
	Label           ProvenanceLabel `json:"label"`
	Epistemic       string          `json:"epistemic"`
	Reason          string          `json:"reason"`
	RunID           int64           `json:"run_id,omitempty"`
}

// FileProvenance records the deterministic provenance of a changed file and its hunks.
type FileProvenance struct {
	Path       string           `json:"path"`
	Status     string           `json:"status,omitempty"`
	OldBlobOID string           `json:"old_blob_oid,omitempty"`
	NewBlobOID string           `json:"new_blob_oid,omitempty"`
	Label      ProvenanceLabel  `json:"label"`
	Epistemic  string           `json:"epistemic"`
	Reason     string           `json:"reason"`
	RunID      int64            `json:"run_id,omitempty"`
	Hunks      []HunkProvenance `json:"hunks,omitempty"`
}

// ProvenanceSummary aggregates per-label file counts for a ProvenanceReport.
type ProvenanceSummary struct {
	TotalFiles     int `json:"total_files"`
	AgentObserved  int `json:"agent_observed"`
	BlindEdit      int `json:"blind_edit"`
	CarriedOver    int `json:"carried_over"`
	HumanDirect    int `json:"human_direct"`
	UnobservedDiff int `json:"unobserved_diff"`
	NotObserved    int `json:"not_observed"`
}

// ProvenanceReport is the deterministic output of ClassifyHunkProvenance.
type ProvenanceReport struct {
	Epistemic         string            `json:"epistemic"`
	Coverage          string            `json:"coverage"`
	RunID             int64             `json:"run_id,omitempty"`
	Files             []FileProvenance  `json:"files"`
	UnobservedPaths   []string          `json:"unobserved_paths,omitempty"`
	HasUnobservedDiff bool              `json:"has_unobserved_diff"`
	Summary           ProvenanceSummary `json:"summary"`
}

// UnobservedDiffResult summarizes the submit-time unobserved_diff detector outcome.
type UnobservedDiffResult struct {
	Coverage        string   `json:"coverage"`
	Epistemic       string   `json:"epistemic"`
	Blocking        bool     `json:"blocking"`
	UnobservedPaths []string `json:"unobserved_paths,omitempty"`
}

// ComputeHunkFingerprint returns a deterministic 64-char SHA-256 hex digest of a hunk's
// old and new content lines, independent of line numbers so identity survives merge-tree/squash.
func ComputeHunkFingerprint(oldLines, newLines []string) string {
	h := sha256.New()
	_, _ = h.Write([]byte("old\x00"))
	for _, line := range oldLines {
		_, _ = h.Write([]byte(strings.TrimSuffix(line, "\r")))
		_, _ = h.Write([]byte{'\n'})
	}
	_, _ = h.Write([]byte("\x00new\x00"))
	for _, line := range newLines {
		_, _ = h.Write([]byte(strings.TrimSuffix(line, "\r")))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ParseDiffHunks extracts per-file content hunks from a unified git diff patch.
func ParseDiffHunks(patch string) map[string][]HunkInput {
	out := make(map[string][]HunkInput)
	var curPath string
	var curHunk *HunkInput

	flushHunk := func() {
		if curPath != "" && curHunk != nil {
			out[curPath] = append(out[curPath], *curHunk)
		}
		curHunk = nil
	}

	for _, rawLine := range strings.Split(patch, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flushHunk()
			curPath = parseDiffGitPath(line)
		case strings.HasPrefix(line, "+++ "):
			if p := parsePlusPlusPath(line); p != "" {
				curPath = p
			}
		case strings.HasPrefix(line, "@@ "):
			flushHunk()
			if curPath != "" {
				curHunk = &HunkInput{Header: line}
			}
		case curHunk != nil && strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			curHunk.OldLines = append(curHunk.OldLines, line[1:])
		case curHunk != nil && strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			curHunk.NewLines = append(curHunk.NewLines, line[1:])
		}
	}
	flushHunk()
	return out
}

// ClassifyHunkProvenance deterministically attributes every changed file and hunk
// without calling any LLM, degrading honestly to not_observed when coverage != full.
func ClassifyHunkProvenance(in ProvenanceInput) ProvenanceReport {
	idx := buildProvenanceIndex(in)
	epistemic := EpistemicNotObserved
	if idx.coverage == CoverageFull {
		epistemic = EpistemicObservedFact
	}

	diffFiles := normalizeDiffFiles(in.DiffFiles)
	rep := ProvenanceReport{
		Epistemic: epistemic,
		Coverage:  idx.coverage,
		RunID:     in.RunID,
		Files:     make([]FileProvenance, 0, len(diffFiles)),
	}

	for _, df := range diffFiles {
		label, fileEpistemic, reason := idx.classifyFile(df)
		fp := FileProvenance{
			Path:       df.Path,
			Status:     df.Status,
			OldBlobOID: df.OldBlobOID,
			NewBlobOID: df.NewBlobOID,
			Label:      label,
			Epistemic:  fileEpistemic,
			Reason:     reason,
			RunID:      in.RunID,
		}
		if hunks := idx.hunksByPath[df.Path]; len(hunks) > 0 {
			fp.Hunks = make([]HunkProvenance, 0, len(hunks))
			for _, h := range hunks {
				fp.Hunks = append(fp.Hunks, HunkProvenance{
					Path:            df.Path,
					OldBlobOID:      df.OldBlobOID,
					NewBlobOID:      df.NewBlobOID,
					HunkHeader:      h.Header,
					HunkFingerprint: ComputeHunkFingerprint(h.OldLines, h.NewLines),
					Label:           label,
					Epistemic:       fileEpistemic,
					Reason:          reason,
					RunID:           in.RunID,
				})
			}
		}
		rep.Files = append(rep.Files, fp)
		rep.Summary.record(label)
		if label == ProvenanceUnobservedDiff {
			rep.UnobservedPaths = append(rep.UnobservedPaths, df.Path)
		}
	}

	rep.HasUnobservedDiff = len(rep.UnobservedPaths) > 0
	return rep
}

// DetectUnobservedDiff runs the submit-time unobserved_diff detector (ADR-0061 §3).
// When trace coverage is not full, Blocking is always false and Epistemic is not_observed.
func DetectUnobservedDiff(in ProvenanceInput) UnobservedDiffResult {
	rep := ClassifyHunkProvenance(in)
	return UnobservedDiffResult{
		Coverage:        rep.Coverage,
		Epistemic:       rep.Epistemic,
		Blocking:        rep.Coverage == CoverageFull && rep.HasUnobservedDiff,
		UnobservedPaths: rep.UnobservedPaths,
	}
}

type provenanceIndex struct {
	coverage         string
	writtenFiles     map[string]bool
	readFiles        map[string]bool
	blindEditFiles   map[string]bool
	prevBlobs        map[string]string
	humanEdits       map[string][]string // path -> allowed new_blob_oids ("" means any blob for path)
	agentBlobs       map[string]map[string]bool
	hasBlobSnapshots bool
	hunksByPath      map[string][]HunkInput
}

func buildProvenanceIndex(in ProvenanceInput) provenanceIndex {
	covRaw := strings.TrimSpace(in.Coverage)
	if covRaw == "" && in.Trace != nil {
		covRaw = strings.TrimSpace(in.Trace.Coverage)
	}
	idx := provenanceIndex{
		coverage:       normalizeCoverage(covRaw),
		writtenFiles:   make(map[string]bool),
		readFiles:      make(map[string]bool),
		blindEditFiles: make(map[string]bool),
		prevBlobs:      make(map[string]string),
		humanEdits:     make(map[string][]string),
		agentBlobs:     make(map[string]map[string]bool),
		hunksByPath:    make(map[string][]HunkInput),
	}

	for _, p := range in.WrittenFiles {
		if norm := normalizeProvenancePath(p); norm != "" {
			idx.writtenFiles[norm] = true
		}
	}
	for _, p := range in.ReadFiles {
		if norm := normalizeProvenancePath(p); norm != "" {
			idx.readFiles[norm] = true
		}
	}
	for _, p := range in.BlindEditFiles {
		if norm := normalizeProvenancePath(p); norm != "" {
			idx.blindEditFiles[norm] = true
		}
	}
	if in.Trace != nil {
		for _, p := range in.Trace.ReadFiles {
			if norm := normalizeProvenancePath(p); norm != "" {
				idx.readFiles[norm] = true
			}
		}
		for _, p := range in.Trace.BlindEditFiles {
			if norm := normalizeProvenancePath(p); norm != "" {
				idx.blindEditFiles[norm] = true
			}
		}
		for _, tp := range in.Trace.TurningPoints {
			if strings.EqualFold(strings.TrimSpace(tp.Kind), "blind_edit") {
				for _, p := range tp.Paths {
					if norm := normalizeProvenancePath(p); norm != "" {
						idx.blindEditFiles[norm] = true
					}
				}
			}
		}
	}
	for rawPath, rawOID := range in.PrevDecisionBlobs {
		if norm := normalizeProvenancePath(rawPath); norm != "" {
			if oid := normalizeBlobOID(rawOID); oid != "" {
				idx.prevBlobs[norm] = oid
			}
		}
	}
	for _, he := range in.HumanDirectEdits {
		if norm := normalizeProvenancePath(he.Path); norm != "" {
			idx.humanEdits[norm] = append(idx.humanEdits[norm], normalizeBlobOID(he.NewBlobOID))
		}
	}
	for _, snap := range in.WriteBlobSnapshots {
		norm := normalizeProvenancePath(snap.Path)
		if norm == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(snap.OriginKind), string(ProvenanceHumanDirect)) {
			idx.humanEdits[norm] = append(idx.humanEdits[norm], normalizeBlobOID(snap.NewBlobOID))
			continue
		}
		idx.hasBlobSnapshots = true
		idx.writtenFiles[norm] = true
		if idx.agentBlobs[norm] == nil {
			idx.agentBlobs[norm] = make(map[string]bool)
		}
		idx.agentBlobs[norm][normalizeBlobOID(snap.NewBlobOID)] = true
	}
	for rawPath, hunks := range in.HunksByPath {
		if norm := normalizeProvenancePath(rawPath); norm != "" && len(hunks) > 0 {
			idx.hunksByPath[norm] = hunks
		}
	}
	return idx
}

func (idx provenanceIndex) classifyFile(df DiffFileBlob) (ProvenanceLabel, string, string) {
	// 1. Carried over unchanged from previous decision snapshot of the same part.
	if prevOID, ok := idx.prevBlobs[df.Path]; ok && prevOID != "" && df.NewBlobOID != "" && strings.EqualFold(prevOID, df.NewBlobOID) {
		return ProvenanceCarriedOver, EpistemicObservedFact, ReasonCarriedOverBlob
	}
	// 2. Confirmed server-side human_direct fact (never unobserved_diff, never pollutes EpisodeTrace).
	if idx.matchesHumanDirect(df.Path, df.NewBlobOID) {
		return ProvenanceHumanDirect, EpistemicObservedFact, ReasonConfirmedHumanDirect
	}
	// 3. Honest degradation (ADR-0027): incomplete coverage cannot prove or disprove unobserved_diff.
	if idx.coverage != CoverageFull {
		return ProvenanceNotObserved, EpistemicNotObserved, ReasonIncompleteCoverage
	}
	// 4. Observed agent write path (checked against Level-1 blob snapshots when present for mixed-file detection).
	wrote := idx.writtenFiles[df.Path] || idx.blindEditFiles[df.Path]
	if !wrote {
		return ProvenanceUnobservedDiff, EpistemicObservedFact, ReasonNoObservedWriteEvent
	}
	if blobs := idx.agentBlobs[df.Path]; len(blobs) > 0 && !blobs[df.NewBlobOID] {
		return ProvenanceUnobservedDiff, EpistemicObservedFact, ReasonBlobMismatchAfterWrite
	}
	if idx.blindEditFiles[df.Path] {
		return ProvenanceBlindEdit, EpistemicObservedFact, ReasonBlindEditObserved
	}
	if idx.hasBlobSnapshots && idx.agentBlobs[df.Path][df.NewBlobOID] {
		return ProvenanceAgentObserved, EpistemicObservedFact, ReasonAgentBlobMatched
	}
	if idx.readFiles[df.Path] {
		return ProvenanceAgentObserved, EpistemicObservedFact, ReasonAgentReadAndWritten
	}
	return ProvenanceAgentObserved, EpistemicObservedFact, ReasonAgentWritten
}

func (idx provenanceIndex) matchesHumanDirect(relPath, newOID string) bool {
	oids, ok := idx.humanEdits[relPath]
	if !ok {
		return false
	}
	for _, allowed := range oids {
		if allowed == "" || strings.EqualFold(allowed, newOID) {
			return true
		}
	}
	return false
}

func (s *ProvenanceSummary) record(label ProvenanceLabel) {
	s.TotalFiles++
	switch label {
	case ProvenanceAgentObserved:
		s.AgentObserved++
	case ProvenanceBlindEdit:
		s.BlindEdit++
	case ProvenanceCarriedOver:
		s.CarriedOver++
	case ProvenanceHumanDirect:
		s.HumanDirect++
	case ProvenanceUnobservedDiff:
		s.UnobservedDiff++
	default:
		s.NotObserved++
	}
}

func computeFactSheetProvenance(ctx context.Context, repo gitcmd.Repo, baseSHA, headSHA string, entries []rawDiffEntry, in ProvenanceInput) ProvenanceReport {
	if len(in.DiffFiles) == 0 {
		in.DiffFiles = make([]DiffFileBlob, 0, len(entries))
		for _, e := range entries {
			in.DiffFiles = append(in.DiffFiles, DiffFileBlob{
				Path:       e.path,
				Status:     e.status,
				OldBlobOID: e.oldOID,
				NewBlobOID: e.newOID,
			})
		}
	}
	if len(in.HunksByPath) == 0 && len(entries) > 0 && ctx.Err() == nil {
		if rawPatch, err := gitCommandBytes(ctx, repo, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--unified=0", baseSHA, headSHA, "--"); err == nil {
			in.HunksByPath = ParseDiffHunks(string(rawPatch))
		}
	}
	return ClassifyHunkProvenance(in)
}

func normalizeDiffFiles(in []DiffFileBlob) []DiffFileBlob {
	byPath := make(map[string]DiffFileBlob, len(in))
	for _, df := range in {
		norm := normalizeProvenancePath(df.Path)
		if norm == "" {
			continue
		}
		byPath[norm] = DiffFileBlob{
			Path:       norm,
			Status:     strings.TrimSpace(df.Status),
			OldBlobOID: normalizeBlobOID(df.OldBlobOID),
			NewBlobOID: normalizeBlobOID(df.NewBlobOID),
		}
	}
	out := make([]DiffFileBlob, 0, len(byPath))
	for _, df := range byPath {
		out = append(out, df)
	}
	slices.SortFunc(out, func(a, b DiffFileBlob) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return out
}

func normalizeCoverage(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case CoverageFull:
		return CoverageFull
	case CoveragePartial:
		return CoveragePartial
	case CoverageNone:
		return CoverageNone
	default:
		return CoverageUnknown
	}
}

func normalizeProvenancePath(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func normalizeBlobOID(raw string) string {
	oid := strings.ToLower(strings.TrimSpace(raw))
	if oid == "" || strings.Trim(oid, "0") == "" {
		return ""
	}
	return oid
}

func parseDiffGitPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	parts := strings.Split(rest, " b/")
	if len(parts) < 2 {
		return ""
	}
	return normalizeProvenancePath(parts[len(parts)-1])
}

func parsePlusPlusPath(line string) string {
	p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
	if p == "/dev/null" {
		return ""
	}
	p = strings.TrimPrefix(p, "b/")
	return normalizeProvenancePath(p)
}

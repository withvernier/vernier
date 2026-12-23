package coord

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/coordinator"
	"vernier/internal/openspec"
)

const (
	MaxRetrospectiveHotspots = 12
	maxHotspotIncidentRefs   = 4
)

type HotspotSource string

const (
	HotspotEpisode  HotspotSource = "episode_trace"
	HotspotCheck    HotspotSource = "check"
	HotspotFriction HotspotSource = "friction"
	HotspotReview   HotspotSource = "review"
	HotspotGit      HotspotSource = "git"
)

type HotspotKind string

const (
	HotspotTestAssertion HotspotKind = coordinator.FailureKindAssertion
	HotspotTestPanic     HotspotKind = coordinator.FailureKindPanic
	HotspotTestTimeout   HotspotKind = coordinator.FailureKindTimeout
	HotspotWriteScope    HotspotKind = "write_scope"
	HotspotC4Boundary    HotspotKind = "c4_boundary"
	HotspotProtectedEdit HotspotKind = "protected_path_edit"
	HotspotBlindEdit     HotspotKind = "blind_edit"
	HotspotRevertedEdit  HotspotKind = "reverted_edit"
)

// HotspotSignature identifies a typed finding. Test findings require a package and
// a Go test identifier so unrelated failures on a shared path stay separate.
type HotspotSignature struct {
	Kind    HotspotKind `json:"kind"`
	Package string      `json:"package,omitempty"`
	Test    string      `json:"test,omitempty"`
}

// HotspotEvidenceRef identifies one source record. ID is tp-N for an episode
// turning point, a positive decimal record ID unique within its Desk source,
// or a full commit OID for Git correction evidence.
type HotspotEvidenceRef struct {
	Source HotspotSource `json:"source"`
	RunID  int64         `json:"run_id"`
	ID     string        `json:"id"`
}

// HotspotEvidence is a path-attributed finding projected from structured source
// data. Callers supply failed checks, corroborated friction, typed review
// corrections, or Git corrections with known run attribution.
type HotspotEvidence struct {
	Path      string
	Signature HotspotSignature
	Ref       HotspotEvidenceRef
}

// HotspotRetry connects attempts of the same incident. Links may refer to runs
// outside the evidence window and must come from retry lineage.
type HotspotRetry struct {
	RunID, PreviousRunID int64
}

type HotspotFollowUp string

const (
	HotspotProposeInvariant      HotspotFollowUp = "INV-*"
	HotspotProposeProtectedPaths HotspotFollowUp = "ProtectedPaths"
	HotspotProposeHoldout        HotspotFollowUp = "holdout"
)

type HotspotIncidentRef struct {
	RunID      int64                `json:"run_id"`
	References []HotspotEvidenceRef `json:"references"`
}

// RetrospectiveHotspotProposal is advisory. Its key identifies a candidate
// across retrospective windows and does not allocate an accepted invariant ID.
type RetrospectiveHotspotProposal struct {
	Key           string               `json:"key"`
	Component     string               `json:"component"`
	Path          string               `json:"path"`
	Signature     HotspotSignature     `json:"signature"`
	FollowUp      HotspotFollowUp      `json:"follow_up"`
	Verification  string               `json:"verification"`
	IncidentCount int                  `json:"incident_count"`
	Evidence      []HotspotIncidentRef `json:"evidence"`
}

type hotspotGroup struct {
	component, path string
	signature       HotspotSignature
}

// DetectRetrospectiveHotspots ranks recurrent findings from one repository by
// independent incident count. Ambiguous or unowned paths are skipped. The result
// includes up to four incident examples with one reference per source each.
func DetectRetrospectiveHotspots(arch openspec.Architecture, evidence []HotspotEvidence, retries []HotspotRetry) []RetrospectiveHotspotProposal {
	runLinks := make(hotspotRunLinks)
	for _, retry := range retries {
		if retry.RunID > 0 && retry.PreviousRunID > 0 {
			runLinks.join(retry.RunID, retry.PreviousRunID)
		}
	}

	findings := make([]HotspotEvidence, 0, len(evidence))
	paths := make(map[string]struct{})
	for _, finding := range evidence {
		finding.Path = normalizeHotspotPath(finding.Path)
		finding.Ref = normalizeHotspotRef(finding.Ref)
		if finding.Path == "" || finding.Ref.ID == "" || !validHotspotSignature(finding.Signature) {
			continue
		}
		findings = append(findings, finding)
		paths[finding.Path] = struct{}{}
	}
	owners := hotspotOwners(arch, slices.Sorted(maps.Keys(paths)))
	groups := make(map[hotspotGroup][]HotspotEvidenceRef)
	for _, finding := range findings {
		if owner := owners[finding.Path]; owner != "" {
			group := hotspotGroup{owner, finding.Path, finding.Signature}
			groups[group] = append(groups[group], finding.Ref)
		}
	}

	var ranked []RetrospectiveHotspotProposal
	for group, refs := range groups {
		count, examples := hotspotIncidents(refs, runLinks)
		if count < 2 {
			continue
		}
		followUp, verification := hotspotFollowUp(group.signature.Kind)
		ranked = append(ranked, RetrospectiveHotspotProposal{
			Key: group.key(), Component: group.component, Path: group.path, Signature: group.signature,
			FollowUp: followUp, Verification: verification, IncidentCount: count, Evidence: examples,
		})
	}
	slices.SortFunc(ranked, func(a, b RetrospectiveHotspotProposal) int {
		return cmp.Or(
			cmp.Compare(b.IncidentCount, a.IncidentCount),
			cmp.Compare(a.Component, b.Component),
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Signature.Kind, b.Signature.Kind),
			cmp.Compare(a.Signature.Package, b.Signature.Package),
			cmp.Compare(a.Signature.Test, b.Signature.Test),
		)
	})
	return ranked[:min(len(ranked), MaxRetrospectiveHotspots)]
}

func (group hotspotGroup) key() string {
	signature := group.signature
	value := strings.Join([]string{group.component, group.path, string(signature.Kind), signature.Package, signature.Test}, "\x00")
	sum := sha256.Sum256([]byte(value))
	return "hotspot-" + hex.EncodeToString(sum[:])
}

func hotspotOwners(arch openspec.Architecture, paths []string) map[string]string {
	owners := make(map[string]string)
	for _, hint := range openspec.ResolvePathHints(arch, paths) {
		for _, name := range hint.Matched {
			if _, ambiguous := owners[name]; ambiguous {
				owners[name] = ""
			} else {
				owners[name] = hint.Component
			}
		}
	}
	return owners
}

func normalizeHotspotPath(raw string) string {
	name := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if len(name) > 1024 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) ||
		validateChronicleRelPath(name) != nil {
		return ""
	}
	name = path.Clean(name)
	if validateChronicleRelPath(name) != nil || name == ".git" || strings.HasPrefix(name, ".git/") {
		return ""
	}
	return name
}

func normalizeHotspotRef(ref HotspotEvidenceRef) HotspotEvidenceRef {
	if ref.RunID <= 0 {
		return HotspotEvidenceRef{}
	}
	switch ref.Source {
	case HotspotGit:
		if len(ref.ID) != 40 && len(ref.ID) != 64 {
			return HotspotEvidenceRef{}
		}
		if _, err := hex.DecodeString(ref.ID); err != nil || strings.Trim(ref.ID, "0") == "" {
			return HotspotEvidenceRef{}
		}
		ref.ID = strings.ToLower(ref.ID)
	case HotspotEpisode:
		if id, ok := strings.CutPrefix(ref.ID, "tp-"); !ok || !validHotspotRecordID(id) {
			return HotspotEvidenceRef{}
		}
	case HotspotCheck, HotspotReview, HotspotFriction:
		if !validHotspotRecordID(ref.ID) {
			return HotspotEvidenceRef{}
		}
	default:
		return HotspotEvidenceRef{}
	}
	return ref
}

func validHotspotRecordID(id string) bool {
	number, err := strconv.ParseInt(id, 10, 64)
	return err == nil && number > 0 && strconv.FormatInt(number, 10) == id
}

var (
	hotspotTestPackage = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-/]*$`)
	hotspotTestName    = regexp.MustCompile(`^Test[\p{L}\p{N}_]+(/[A-Za-z0-9_.#-]+)*$`)
)

func validHotspotSignature(signature HotspotSignature) bool {
	switch signature.Kind {
	case HotspotTestAssertion, HotspotTestPanic, HotspotTestTimeout:
		return len(signature.Package) <= 256 && hotspotTestPackage.MatchString(signature.Package) &&
			path.Clean(signature.Package) == signature.Package &&
			len(signature.Test) <= 256 && hotspotTestName.MatchString(signature.Test)
	case HotspotWriteScope, HotspotC4Boundary, HotspotProtectedEdit, HotspotBlindEdit, HotspotRevertedEdit:
		return signature.Package == "" && signature.Test == ""
	default:
		return false
	}
}

func hotspotFollowUp(kind HotspotKind) (HotspotFollowUp, string) {
	switch kind {
	case HotspotTestAssertion:
		return HotspotProposeHoldout, "Preserve the named test's failing input and expected behavior in an independent regression test."
	case HotspotTestPanic:
		return HotspotProposeHoldout, "Replay the named test's panic-triggering input and assert the expected outcome."
	case HotspotTestTimeout:
		return HotspotProposeHoldout, "Replay the named test with controlled scheduling and verify completion within a fixed deadline."
	case HotspotProtectedEdit:
		return HotspotProposeProtectedPaths, "Verify that a diff touching this path blocks the merge and a sibling-only diff passes the protection check."
	case HotspotWriteScope:
		return HotspotProposeInvariant, "Verify that writes to this path are rejected when it is outside the assigned scope."
	case HotspotC4Boundary:
		return HotspotProposeInvariant, "Add a strict C4 reflexion fixture for a forbidden dependency from the owning component on this path."
	case HotspotBlindEdit:
		return HotspotProposeInvariant, "Verify that the edit guard detects a write to the existing path before its contents are read."
	case HotspotRevertedEdit:
		return HotspotProposeHoldout, "Reproduce the behavior corrected by the revert and freeze that behavior in an independent regression test."
	default:
		return "", ""
	}
}

// hotspotRunLinks uses the lowest linked run ID as a stable representative.
type hotspotRunLinks map[int64]int64

func (links hotspotRunLinks) root(run int64) int64 {
	root := run
	for links[root] != 0 {
		root = links[root]
	}
	for run != root {
		next := links[run]
		links[run] = root
		run = next
	}
	return root
}

func (links hotspotRunLinks) join(a, b int64) {
	a, b = links.root(a), links.root(b)
	if a != b {
		links[max(a, b)] = min(a, b)
	}
}

func hotspotIncidents(refs []HotspotEvidenceRef, retries hotspotRunLinks) (int, []HotspotIncidentRef) {
	type sourceRecord struct {
		source HotspotSource
		id     string
	}
	seen := make(map[sourceRecord]int64)
	overlaps := make(hotspotRunLinks)
	for _, ref := range refs {
		if ref.Source == HotspotEpisode {
			continue // Turning point IDs are local to the episode's run.
		}
		run := retries.root(ref.RunID)
		key := sourceRecord{ref.Source, ref.ID}
		if previous := seen[key]; previous > 0 {
			overlaps.join(run, previous)
		} else {
			seen[key] = run
		}
	}

	byIncident := make(map[int64]map[HotspotSource]HotspotEvidenceRef)
	for _, ref := range refs {
		run := overlaps.root(retries.root(ref.RunID))
		if byIncident[run] == nil {
			byIncident[run] = make(map[HotspotSource]HotspotEvidenceRef)
		}
		best := byIncident[run][ref.Source]
		if best.ID == "" || cmp.Or(cmp.Compare(ref.RunID, best.RunID), cmp.Compare(ref.ID, best.ID)) < 0 {
			byIncident[run][ref.Source] = ref
		}
	}

	var examples []HotspotIncidentRef
	runs := slices.Sorted(maps.Keys(byIncident))
	for _, run := range runs[:min(len(runs), maxHotspotIncidentRefs)] {
		sources := byIncident[run]
		example := HotspotIncidentRef{RunID: run}
		for _, source := range slices.Sorted(maps.Keys(sources)) {
			example.References = append(example.References, sources[source])
		}
		examples = append(examples, example)
	}
	return len(byIncident), examples
}

// RetrospectiveEpisodeEvidence projects path-attributed turning points. A test
// arc can supply a path for its first failure when it follows edits to one path.
func RetrospectiveEpisodeEvidence(runID int64, trace coordinator.EpisodeTrace) []HotspotEvidence {
	var evidence []HotspotEvidence
	add := func(id string, paths []string, signature HotspotSignature) {
		if !validHotspotSignature(signature) {
			return
		}
		ref := HotspotEvidenceRef{Source: HotspotEpisode, RunID: runID, ID: id}
		for _, name := range paths {
			evidence = append(evidence, HotspotEvidence{Path: name, Signature: signature, Ref: ref})
		}
	}
	points := make(map[string]coordinator.TurningPoint, len(trace.TurningPoints))
	for _, point := range trace.TurningPoints {
		switch point.Kind {
		case coordinator.TPTestFail:
			points[point.ID] = point
			add(point.ID, point.Paths, hotspotTestSignature(point.Failure))
		case coordinator.TPBlindEdit:
			add(point.ID, point.Paths, HotspotSignature{Kind: HotspotBlindEdit})
		case coordinator.TPExplicitRevert:
			add(point.ID, point.Paths, HotspotSignature{Kind: HotspotRevertedEdit})
		case coordinator.TPHookDeny:
			switch point.Code {
			case "write_scope_denied":
				add(point.ID, point.Paths, HotspotSignature{Kind: HotspotWriteScope})
			case "protected_contract_path":
				add(point.ID, point.Paths, HotspotSignature{Kind: HotspotProtectedEdit})
			}
		}
	}
	for _, arc := range trace.TestArcs {
		if len(arc.EditsBefore) != 1 {
			continue
		}
		point := points[arc.FailTP]
		if len(point.Paths) != 0 {
			continue
		}
		digest := point.Failure
		if digest == nil && arc.Attempts == 1 {
			digest = arc.Failure
		}
		add(arc.FailTP, arc.EditsBefore, hotspotTestSignature(digest))
	}
	return evidence
}

func hotspotTestSignature(digest *coordinator.TestFailureDigest) HotspotSignature {
	if digest == nil || len(digest.Packages) != 1 || len(digest.FailedTests) != 1 {
		return HotspotSignature{}
	}
	kind := HotspotKind(digest.FailureKind)
	switch kind {
	case HotspotTestAssertion, HotspotTestPanic, HotspotTestTimeout:
		return HotspotSignature{Kind: kind, Package: digest.Packages[0], Test: digest.FailedTests[0]}
	default:
		return HotspotSignature{}
	}
}

package contextpack

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const (
	HoldFactKind      = "hold_release_fact"
	HoldFactSection   = "dynamic_tail"
	HoldFactOrigin    = "human_direct"
	HoldFactActorKind = "operator"
	maxHoldLineFiles  = 12
)

// HoldReleaseFact is a compact dynamic_tail fact injected after an operator releases a run hold,
// preserving StablePrefixSHA invariance (ADR-0063 §6, §8.5 / INV-002).
type HoldReleaseFact struct {
	Kind          string   `json:"kind"`
	Section       string   `json:"section"`
	Run           int64    `json:"run"`
	Part          string   `json:"part"`
	Origin        string   `json:"origin"`
	ActorKind     string   `json:"actor_kind"`
	ActorID       string   `json:"actor_id,omitempty"`
	TreeSHA       string   `json:"tree_sha"`
	Files         []string `json:"files"`
	A0Invalidated bool     `json:"a0_invalidated"`
	ReleasedAt    string   `json:"released_at,omitempty"`
	Line          string   `json:"line"`
}

func normalizeHoldFiles(raw []string) []string {
	if len(raw) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		clean := strings.TrimSpace(item)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	slices.Sort(out)
	return out
}

// FormatHoldFactLine renders a deterministic compact fact line for the dynamic_tail section.
func FormatHoldFactLine(f HoldReleaseFact) string {
	origin := strings.TrimSpace(f.Origin)
	if origin == "" {
		origin = HoldFactOrigin
	}
	actorKind := strings.TrimSpace(f.ActorKind)
	if actorKind == "" {
		actorKind = HoldFactActorKind
	}
	files := normalizeHoldFiles(f.Files)
	fileSummary := "none"
	if len(files) > 0 {
		shown := files
		extra := 0
		if len(shown) > maxHoldLineFiles {
			extra = len(shown) - maxHoldLineFiles
			shown = shown[:maxHoldLineFiles]
		}
		fileSummary = strings.Join(shown, ", ")
		if extra > 0 {
			fileSummary += fmt.Sprintf(" (+%d)", extra)
		}
	}
	tree := strings.TrimSpace(f.TreeSHA)
	if len(tree) > 12 {
		tree = tree[:12]
	}
	if tree == "" {
		tree = "unknown"
	}
	return fmt.Sprintf(
		"%s (%s): run %d (%s) hold_release tree=%s files=[%s] a0_invalidated=%t",
		origin, actorKind, f.Run, strings.TrimSpace(f.Part), tree, fileSummary, f.A0Invalidated,
	)
}

// BuildHoldReleaseFacts builds dynamic_tail fact entries for resumed runs with recorded
// human_direct hold_release checkpoints.
func BuildHoldReleaseFacts(t task, focus *part) []object {
	if len(t.Runs) == 0 {
		return nil
	}
	runs := slices.Clone(t.Runs)
	slices.SortFunc(runs, func(a, b binding) int {
		return cmp.Or(cmp.Compare(a.Part, b.Part), cmp.Compare(a.ID, b.ID))
	})
	var facts []object
	for _, r := range runs {
		if r.HoldActive {
			continue
		}
		if focus != nil && focus.Key != "" && r.Part != focus.Key {
			continue
		}
		tree := strings.TrimSpace(r.HoldLastReleasedTree)
		files := normalizeHoldFiles(r.HoldLastChangedFiles)
		if tree == "" && len(files) == 0 {
			continue
		}
		origin := strings.TrimSpace(r.HoldLastOrigin)
		if origin == "" {
			origin = HoldFactOrigin
		}
		actorKind := strings.TrimSpace(r.HoldLastActorKind)
		if actorKind == "" {
			actorKind = HoldFactActorKind
		}
		fact := HoldReleaseFact{
			Kind:          HoldFactKind,
			Section:       HoldFactSection,
			Run:           r.ID,
			Part:          r.Part,
			Origin:        origin,
			ActorKind:     actorKind,
			ActorID:       strings.TrimSpace(r.HoldLastReleasedBy),
			TreeSHA:       tree,
			Files:         files,
			A0Invalidated: r.HoldLastA0Invalidated,
			ReleasedAt:    strings.TrimSpace(r.HoldLastReleasedAt),
		}
		fact.Line = FormatHoldFactLine(fact)
		item := object{
			"kind":           fact.Kind,
			"section":        fact.Section,
			"run":            fact.Run,
			"part":           fact.Part,
			"origin":         fact.Origin,
			"actor_kind":     fact.ActorKind,
			"tree_sha":       fact.TreeSHA,
			"files":          fact.Files,
			"a0_invalidated": fact.A0Invalidated,
			"line":           fact.Line,
		}
		if fact.ActorID != "" {
			item["actor_id"] = fact.ActorID
		}
		if fact.ReleasedAt != "" {
			item["released_at"] = fact.ReleasedAt
		}
		facts = append(facts, item)
	}
	return facts
}

// AppendHoldReleaseFacts appends hold_release_fact items into materials["items"] where
// PartitionAndOrderMaterials places them strictly in dynamic_tail (rank 5).
func AppendHoldReleaseFacts(materials object, facts []object) object {
	if len(facts) == 0 {
		return materials
	}
	if materials == nil {
		materials = object{}
	}
	items := extractObjects(materials["items"])
	items = append(items, facts...)
	materials["items"] = items
	return materials
}

func extractHoldReleaseFacts(materialsRaw any) []object {
	materials, ok := asObject(materialsRaw)
	if !ok {
		return nil
	}
	var out []object
	for _, item := range extractObjects(materials["items"]) {
		if normalizedKind(item) == HoldFactKind {
			out = append(out, item)
		}
	}
	return out
}

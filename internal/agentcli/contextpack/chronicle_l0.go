package contextpack

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

const (
	DefaultChronicleL0MaxItems = 3
	DefaultChronicleL0MaxBytes = 1024
	// Budget the serialized index at one token per UTF-8 byte, an upper
	// bound for byte-based tokenizers even on Unicode and escaped JSON.
	DefaultChronicleL0MaxTokens = 768

	chronicleJournalPath        = "/api/agent/coordinator/journal"
	chronicleRetrospectiveQuery = "retrospective:candidates"

	chronicleFreshnessFresh           = "fresh"
	chronicleFreshnessIndirectlyStale = "indirectly_stale"
	chronicleFreshnessDirectlyStale   = "directly_stale"
	chronicleFreshnessExpired         = "expired"
)

// ChronicleL0Input describes a chronicle journal entry before L0 index compaction.
type ChronicleL0Input struct {
	ID             int64    `json:"id"`
	Task           string   `json:"task,omitempty"`
	Part           string   `json:"part,omitempty"`
	Title          string   `json:"title"`
	Paths          []string `json:"paths,omitempty"`
	Component      string   `json:"component,omitempty"`
	Freshness      string   `json:"freshness"`
	EpistemicClass string   `json:"epistemic_class"`
	Bytes          int      `json:"bytes"`
	Pinned         bool     `json:"pinned,omitempty"`
}

// ChronicleL0Entry is a compact L0 index pointer placed in dynamic_tail (rank 5) of vrn agent context.
type ChronicleL0Entry struct {
	ID             int64    `json:"id"`
	Task           string   `json:"task,omitempty"`
	Part           string   `json:"part,omitempty"`
	Title          string   `json:"title"`
	Paths          []string `json:"paths,omitempty"`
	Component      string   `json:"component,omitempty"`
	Freshness      string   `json:"freshness"`
	EpistemicClass string   `json:"epistemic_class"`
	Bytes          int      `json:"bytes"`
	TokensEst      int      `json:"tokens_est"` // Estimated cost of reading the full journal body.
	ReadCmd        string   `json:"read_cmd"`
}

// BuildChronicleL0Index selects non-expired entries within the item, JSON byte and token caps.
func BuildChronicleL0Index(entries []ChronicleL0Input, maxItems, maxBytes int) []ChronicleL0Entry {
	if maxItems <= 0 {
		maxItems = DefaultChronicleL0MaxItems
	}
	if maxBytes <= 0 {
		maxBytes = DefaultChronicleL0MaxBytes
	}
	candidates := make([]ChronicleL0Input, 0, len(entries))
	for _, in := range entries {
		if in.ID <= 0 {
			continue
		}
		if normalizeChronicleFreshness(in.Freshness) == chronicleFreshnessExpired {
			continue
		}
		candidates = append(candidates, in)
	}
	if len(candidates) == 0 {
		return nil
	}
	slices.SortFunc(candidates, compareChronicleL0Inputs)

	out := make([]ChronicleL0Entry, 0, min(len(candidates), maxItems))
	for _, in := range candidates {
		if len(out) >= maxItems {
			break
		}
		entry := buildCompactChronicleEntry(in, 80, 3)
		if fitsChronicleCap(out, entry, maxBytes) {
			out = append(out, entry)
			continue
		}
		// Retry with tighter title and fewer paths to fit inside the strict byte cap.
		shrunk := buildCompactChronicleEntry(in, 40, 1)
		if fitsChronicleCap(out, shrunk, maxBytes) {
			out = append(out, shrunk)
			continue
		}
		minPaths := 0
		if in.Component != "" {
			// Retrospective pointers need an intact matching path and C4 owner.
			minPaths = 1
		}
		minimal := buildCompactChronicleEntry(in, 24, minPaths)
		if fitsChronicleCap(out, minimal, maxBytes) {
			out = append(out, minimal)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildCompactChronicleEntry(in ChronicleL0Input, maxTitleRunes, maxPaths int) ChronicleL0Entry {
	title := excerpt(strings.TrimSpace(in.Title), maxTitleRunes)
	if title == "" {
		title = fmt.Sprintf("Chronicle #%d", in.ID)
	}
	var paths []string
	if maxPaths > 0 && len(in.Paths) > 0 {
		n := min(len(in.Paths), maxPaths)
		paths = make([]string, 0, n)
		for _, p := range in.Paths[:n] {
			if clean := strings.TrimSpace(p); clean != "" {
				paths = append(paths, clean)
			}
		}
	}
	bodyBytes := max(in.Bytes, 0)
	tokensEst := max(1, estimateTokens(bodyBytes))
	epistemic := strings.TrimSpace(in.EpistemicClass)
	if epistemic == "" {
		epistemic = "agent_hypothesis"
	}
	return ChronicleL0Entry{
		ID:             in.ID,
		Task:           strings.TrimSpace(in.Task),
		Part:           strings.TrimSpace(in.Part),
		Title:          title,
		Paths:          paths,
		Component:      in.Component,
		Freshness:      normalizeChronicleFreshness(in.Freshness),
		EpistemicClass: epistemic,
		Bytes:          bodyBytes,
		TokensEst:      tokensEst,
		ReadCmd:        fmt.Sprintf("vrn agent journal show %d", in.ID),
	}
}

func fitsChronicleCap(existing []ChronicleL0Entry, next ChronicleL0Entry, maxBytes int) bool {
	trial := make([]ChronicleL0Entry, len(existing)+1)
	copy(trial, existing)
	trial[len(existing)] = next
	raw, err := json.Marshal(trial)
	return err == nil && len(raw) <= min(maxBytes, DefaultChronicleL0MaxTokens)
}

func normalizeChronicleFreshness(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case chronicleFreshnessFresh:
		return chronicleFreshnessFresh
	case chronicleFreshnessIndirectlyStale:
		return chronicleFreshnessIndirectlyStale
	case chronicleFreshnessDirectlyStale:
		return chronicleFreshnessDirectlyStale
	case chronicleFreshnessExpired:
		return chronicleFreshnessExpired
	default:
		return chronicleFreshnessFresh
	}
}

func chronicleFreshnessRank(raw string) int {
	switch normalizeChronicleFreshness(raw) {
	case chronicleFreshnessFresh:
		return 0
	case chronicleFreshnessIndirectlyStale:
		return 1
	case chronicleFreshnessDirectlyStale:
		return 2
	default:
		return 3
	}
}

func compareChronicleL0Inputs(a, b ChronicleL0Input) int {
	if c := cmp.Compare(chronicleFreshnessRank(a.Freshness), chronicleFreshnessRank(b.Freshness)); c != 0 {
		return c
	}
	if a.Pinned != b.Pinned {
		if a.Pinned {
			return -1
		}
		return 1
	}
	return cmp.Compare(b.ID, a.ID)
}

type chronicleJournalAPIEntry struct {
	ID           int64          `json:"id"`
	Kind         string         `json:"kind"`
	Title        string         `json:"title"`
	BodyMarkdown string         `json:"body_markdown"`
	Pinned       bool           `json:"pinned"`
	FactsJSON    map[string]any `json:"facts_json"`
}

type chronicleJournalAPIResponse struct {
	Entries []chronicleJournalAPIEntry `json:"entries"`
}

func fetchChronicleL0ForContext(ctx context.Context, c deskclient.Client, taskKey string, paths []string) []ChronicleL0Entry {
	q := url.Values{"kind": {"chronicle_note"}, "limit": {"10"}}
	taskQuery := maps.Clone(q)
	if taskKey = strings.TrimSpace(taskKey); taskKey != "" {
		taskQuery.Set("task", taskKey)
	}
	taskPaths := make([]string, 0, min(len(paths), 8))
	for _, p := range paths {
		if s := strings.TrimSpace(p); s != "" && len(taskPaths) < 8 {
			taskPaths = append(taskPaths, s)
		}
	}
	if len(taskPaths) > 0 {
		taskQuery.Set("paths", strings.Join(taskPaths, ","))
	}
	inputs := make(map[int64]ChronicleL0Input)
	for _, e := range listChronicleJournal(ctx, c, taskQuery) {
		inputs[e.ID] = chronicleAPIEntryToL0Input(e, taskKey)
	}

	focus := chronicleRetrospectiveFocus(paths)
	if len(focus) > 0 {
		q.Set("paths", strings.Join(focus, ","))
		q.Set("q", chronicleRetrospectiveQuery)
		for _, e := range listChronicleJournal(ctx, c, q) {
			in := chronicleAPIEntryToL0Input(e, "")
			freshness, _ := e.FactsJSON["freshness"].(string)
			component, _ := e.FactsJSON["component"].(string)
			in.Component = strings.TrimSpace(component)
			in.Paths = matchingChroniclePaths(in.Paths, focus)
			if strings.EqualFold(strings.TrimSpace(freshness), chronicleFreshnessFresh) && in.Component != "" && len(in.Paths) > 0 {
				inputs[e.ID] = in
			}
		}
	}
	return BuildChronicleL0Index(slices.Collect(maps.Values(inputs)), DefaultChronicleL0MaxItems, DefaultChronicleL0MaxBytes)
}

func listChronicleJournal(ctx context.Context, c deskclient.Client, q url.Values) []chronicleJournalAPIEntry {
	var resp chronicleJournalAPIResponse
	if err := c.Request(ctx, http.MethodGet, chronicleJournalPath+"?"+q.Encode(), nil, &resp); err != nil {
		return nil
	}
	return slices.DeleteFunc(resp.Entries, func(e chronicleJournalAPIEntry) bool {
		return e.ID <= 0 || (e.Kind != "" && e.Kind != "chronicle_note")
	})
}

func chronicleRetrospectiveFocus(paths []string) []string {
	var focus []string
	for _, p := range paths {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
		// A comma cannot be represented as part of a path in the list filter.
		if strings.Contains(p, ",") || strings.Contains("/"+p+"/", "/../") {
			continue
		}
		if clean := path.Clean(p); clean != "." && !path.IsAbs(clean) {
			focus = append(focus, clean)
		}
	}
	slices.Sort(focus)
	return slices.Compact(focus)
}

func matchingChroniclePaths(entryPaths, focus []string) []string {
	return slices.DeleteFunc(entryPaths, func(p string) bool {
		return !slices.ContainsFunc(focus, func(f string) bool {
			return p == f || strings.HasPrefix(p, f+"/") || strings.HasPrefix(f, p+"/")
		})
	})
}

func chronicleAPIEntryToL0Input(e chronicleJournalAPIEntry, fallbackTask string) ChronicleL0Input {
	taskKey := fallbackTask
	partKey := ""
	freshness := chronicleFreshnessFresh
	epistemic := "agent_hypothesis"
	var entryPaths []string
	if e.FactsJSON != nil {
		if s, ok := e.FactsJSON["task_key"].(string); ok && strings.TrimSpace(s) != "" {
			taskKey = strings.TrimSpace(s)
		}
		if s, ok := e.FactsJSON["part_key"].(string); ok {
			partKey = strings.TrimSpace(s)
		}
		if s, ok := e.FactsJSON["freshness"].(string); ok && strings.TrimSpace(s) != "" {
			freshness = s
		}
		if s, ok := e.FactsJSON["epistemic_class"].(string); ok && strings.TrimSpace(s) != "" {
			epistemic = s
		}
		for _, raw := range extractAnySlice(e.FactsJSON["paths"]) {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				entryPaths = append(entryPaths, strings.TrimSpace(s))
			}
		}
	}
	return ChronicleL0Input{
		ID:             e.ID,
		Task:           taskKey,
		Part:           partKey,
		Title:          e.Title,
		Paths:          entryPaths,
		Freshness:      freshness,
		EpistemicClass: epistemic,
		Bytes:          len(e.BodyMarkdown),
		Pinned:         e.Pinned,
	}
}

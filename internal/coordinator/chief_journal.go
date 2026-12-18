package coordinator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxChiefJournalPacketBytes    = 2048
	MaxChiefJournalRecentEntries  = 3
	MaxChiefJournalNoteRunes      = 600
	MaxChiefJournalTitleBytes     = 160
	JournalKindNote               = "note"
	JournalKindWaveSummary        = "wave_summary"
	JournalKindDailyDigest        = "daily_digest"
	JournalKindOperatorNote       = "operator_note"
	JournalDigestProfilePreferred = "agy-fast"
)

var validJournalKinds = map[string]bool{
	JournalKindNote:         true,
	JournalKindWaveSummary:  true,
	JournalKindDailyDigest:  true,
	JournalKindOperatorNote: true,
}

// ChiefJournalContext is a compact public episodic memory item injected into CoordinatorTurnPacket.
type ChiefJournalContext struct {
	ID              int64    `json:"id"`
	EntryDate       string   `json:"entry_date"`
	Kind            string   `json:"kind"`
	Title           string   `json:"title"`
	Summary         string   `json:"summary"`
	Refs            []string `json:"refs,omitempty"`
	Pinned          bool     `json:"pinned,omitempty"`
	Confidentiality string   `json:"-"`
}

// ChiefJournalNote captures an optional incidental Chief note (<= 600 chars) in a vrn-actions turn output.
// Accepts either a JSON string or a structured JSON object.
type ChiefJournalNote struct {
	Title        string   `json:"title,omitempty"`
	BodyMarkdown string   `json:"body_markdown,omitempty"`
	Refs         []string `json:"refs,omitempty"`
	Pinned       bool     `json:"pinned,omitempty"`
}

// ChiefDigestOutput represents the structured JSON output of an ephemeral daily/wave digest turn.
type ChiefDigestOutput struct {
	Title        string   `json:"title"`
	BodyMarkdown string   `json:"body_markdown"`
	Refs         []string `json:"refs,omitempty"`
}

func ValidJournalKind(kind string) bool {
	return validJournalKinds[strings.ToLower(strings.TrimSpace(kind))]
}

func ContainsLLMConfidencePct(text string) bool {
	return llmConfidencePctRe.MatchString(text)
}

func (n *ChiefJournalNote) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*n = ChiefJournalNote{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*n = ChiefJournalNote{BodyMarkdown: strings.TrimSpace(s)}
		return nil
	}
	var raw struct {
		Title        string   `json:"title"`
		BodyMarkdown string   `json:"body_markdown"`
		Body         string   `json:"body"`
		Text         string   `json:"text"`
		Refs         []string `json:"refs"`
		Pinned       bool     `json:"pinned"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing data in journal_note")
	}
	body := firstNonEmpty(strings.TrimSpace(raw.BodyMarkdown), strings.TrimSpace(raw.Body), strings.TrimSpace(raw.Text))
	*n = ChiefJournalNote{
		Title:        strings.TrimSpace(raw.Title),
		BodyMarkdown: body,
		Refs:         raw.Refs,
		Pinned:       raw.Pinned,
	}
	return nil
}

// ValidateChiefJournalNote enforces the <= 600-char ceiling, bans LLM confidence %, and normalizes refs.
func ValidateChiefJournalNote(note *ChiefJournalNote) (*ChiefJournalNote, error) {
	if note == nil {
		return nil, nil
	}
	body := strings.TrimSpace(note.BodyMarkdown)
	if body == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(body) > MaxChiefJournalNoteRunes {
		return nil, fmt.Errorf("journal_note превышает лимит %d символов", MaxChiefJournalNoteRunes)
	}
	title := strings.TrimSpace(note.Title)
	if title == "" {
		title = deriveJournalNoteTitle(body)
	}
	title = truncateUTF8Bytes(title, MaxChiefJournalTitleBytes)
	if ContainsLLMConfidencePct(title + "\n" + body) {
		return nil, errors.New("journal_note содержит запрещённые проценты уверенности LLM")
	}
	refs := collectUniqueJournalRefs(note.Refs, title, body)
	return &ChiefJournalNote{
		Title:        title,
		BodyMarkdown: body,
		Refs:         refs,
		Pinned:       note.Pinned,
	}, nil
}

func deriveJournalNoteTitle(body string) string {
	line := strings.TrimSpace(body)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	line = strings.TrimLeft(line, "#*-• \t")
	if line == "" {
		return "Попутная заметка Шефа"
	}
	return truncateUTF8Bytes(line, 100)
}

func collectUniqueJournalRefs(explicit []string, texts ...string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		key := strings.ToLower(ref)
		if strings.HasPrefix(strings.ToUpper(ref), "VRN-") {
			ref = strings.ToUpper(ref)
			key = ref
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ref)
	}
	for _, r := range explicit {
		add(r)
	}
	for _, r := range ExtractVerifiableRefs(texts) {
		add(r)
	}
	return out
}

// SelectJournalPacketEntries merges pinned lessons and up to 3 latest recent public entries within <= 2 KiB.
func SelectJournalPacketEntries(pinned, recent []ChiefJournalContext, maxBytes int) []ChiefJournalContext {
	if maxBytes <= 0 || maxBytes > MaxChiefJournalPacketBytes {
		maxBytes = MaxChiefJournalPacketBytes
	}
	seen := make(map[int64]bool)
	combined := make([]ChiefJournalContext, 0, len(pinned)+MaxChiefJournalRecentEntries)
	appendSafe := func(item ChiefJournalContext, forcePinned bool) bool {
		if !isPublicJournalContext(item) {
			return false
		}
		if item.ID > 0 && seen[item.ID] {
			return false
		}
		if item.ID > 0 {
			seen[item.ID] = true
		}
		item.Confidentiality = IntakeConfidentialityPublic
		if forcePinned {
			item.Pinned = true
		}
		item.Title = truncateUTF8Bytes(strings.TrimSpace(item.Title), 120)
		item.Summary = truncateUTF8Bytes(strings.TrimSpace(item.Summary), 360)
		item.Refs = slices.Clone(item.Refs)
		combined = append(combined, item)
		return true
	}
	for _, p := range pinned {
		appendSafe(p, true)
	}
	recentAdded := 0
	for _, r := range recent {
		if recentAdded >= MaxChiefJournalRecentEntries {
			break
		}
		if appendSafe(r, false) {
			recentAdded++
		}
	}
	return fitJournalEntriesToBudget(combined, maxBytes)
}

func boundJournalContext(entries []ChiefJournalContext, maxBytes int) []ChiefJournalContext {
	if len(entries) == 0 {
		return nil
	}
	var pinned, recent []ChiefJournalContext
	for _, e := range entries {
		if e.Pinned {
			pinned = append(pinned, e)
		} else {
			recent = append(recent, e)
		}
	}
	return SelectJournalPacketEntries(pinned, recent, maxBytes)
}

func isPublicJournalContext(item ChiefJournalContext) bool {
	conf := strings.TrimSpace(item.Confidentiality)
	if conf != "" && !strings.EqualFold(conf, IntakeConfidentialityPublic) {
		return false
	}
	corpus := item.Title + "\n" + item.Summary
	if strings.TrimSpace(corpus) == "" {
		return false
	}
	if intakeDirectiveRe.MatchString(corpus) || llmConfidencePctRe.MatchString(corpus) {
		return false
	}
	return true
}

func fitJournalEntriesToBudget(entries []ChiefJournalContext, maxBytes int) []ChiefJournalContext {
	if len(entries) == 0 {
		return nil
	}
	out := slices.Clone(entries)
	raw, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	if len(raw) <= maxBytes {
		return out
	}
	// Stage 1: trim summaries of non-pinned entries first, then drop non-pinned from the tail.
	for i := len(out) - 1; i >= 0 && len(raw) > maxBytes; i-- {
		if out[i].Pinned {
			continue
		}
		if len(out[i].Summary) > 120 {
			out[i].Summary = truncateUTF8Bytes(out[i].Summary, 120)
			if raw, err = json.Marshal(out); err != nil || len(raw) <= maxBytes {
				break
			}
		}
	}
	for len(raw) > maxBytes {
		idx := -1
		for i := len(out) - 1; i >= 0; i-- {
			if !out[i].Pinned {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		out = slices.Delete(out, idx, idx+1)
		if raw, err = json.Marshal(out); err != nil {
			return nil
		}
	}
	// Stage 2: shrink pinned summaries and drop oldest pinned entries only if pinned alone exceed budget.
	for _, capBytes := range []int{180, 96, 48} {
		for i := range out {
			if len(out[i].Summary) > capBytes {
				out[i].Summary = truncateUTF8Bytes(out[i].Summary, capBytes)
			}
		}
		if raw, err = json.Marshal(out); err != nil || len(raw) <= maxBytes {
			break
		}
	}
	for len(out) > 0 && len(raw) > maxBytes {
		out = out[:len(out)-1]
		if raw, err = json.Marshal(out); err != nil {
			return nil
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func shrinkJournalStage(pkt *CoordinatorTurnPacket) bool {
	if len(pkt.Journal) == 0 {
		return false
	}
	for i := len(pkt.Journal) - 1; i >= 0; i-- {
		if !pkt.Journal[i].Pinned {
			pkt.Journal = slices.Delete(pkt.Journal, i, i+1)
			return true
		}
	}
	pkt.Journal = pkt.Journal[:len(pkt.Journal)-1]
	return true
}

// BuildJournalDigestPrompt builds a compact ephemeral prompt grounded strictly in PG17 daily facts.
func BuildJournalDigestPrompt(entryDate, kind string, factsJSON []byte) string {
	return BuildJournalDigestPromptForLocale(entryDate, kind, factsJSON, ChiefLocaleFromEnv())
}

// BuildJournalDigestPromptForLocale builds a compact ephemeral journal digest prompt with operator locale guidance.
func BuildJournalDigestPromptForLocale(entryDate, kind string, factsJSON []byte, locale string) string {
	label := "daily digest (daily_digest)"
	if strings.EqualFold(strings.TrimSpace(kind), JournalKindWaveSummary) {
		label = "wave summary (wave_summary)"
	}
	loc, ok := matchChiefLocale(normalizeChiefLocaleTag(locale))
	langRule := "Write human-readable prose (`title`, `body_markdown`) in English by default, or match the language of the operator facts when clearly written in another language; keep JSON keys strictly in English."
	if ok && loc != "en" {
		langRule = fmt.Sprintf("Write human-readable prose (`title`, `body_markdown`) in %s (%s) unless operator notes clearly request another language; keep JSON keys strictly in English.", chiefLanguageDisplayName(loc), loc)
	}
	return fmt.Sprintf(
		"Generate a concise %s for the Chief Coordinator Journal for %s strictly grounded in the PostgreSQL facts below.\n"+
			"Rules:\n"+
			"- Use ONLY facts and identifiers from the JSON below (never invent tasks, commits, cards, or counts).\n"+
			"- NEVER emit LLM confidence percentages or include private data or secrets.\n"+
			"- %s\n"+
			"- Return a single ```vrn-journal JSON block: {\"title\":\"...\",\"body_markdown\":\"...\",\"refs\":[\"VRN-...\"]}.\n\n"+
			"PG17 facts:\n```json\n%s\n```\n",
		label, entryDate, langRule, string(factsJSON),
	)
}

// ParseJournalDigestOutput parses an ephemeral Chief digest response into ChiefDigestOutput.
func ParseJournalDigestOutput(raw string) (ChiefDigestOutput, error) {
	payload, err := extractJournalDigestPayload(raw)
	if err != nil {
		return ChiefDigestOutput{}, err
	}
	var out ChiefDigestOutput
	dec := json.NewDecoder(bytes.NewReader([]byte(payload)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return ChiefDigestOutput{}, fmt.Errorf("некорректный JSON vrn-journal: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return ChiefDigestOutput{}, errors.New("некорректный JSON vrn-journal: лишние данные")
	}
	out.Title = truncateUTF8Bytes(strings.TrimSpace(out.Title), MaxChiefJournalTitleBytes)
	out.BodyMarkdown = strings.TrimSpace(out.BodyMarkdown)
	if out.Title == "" || out.BodyMarkdown == "" {
		return ChiefDigestOutput{}, errors.New("итог дня должен содержать непустые title и body_markdown")
	}
	if ContainsLLMConfidencePct(out.Title + "\n" + out.BodyMarkdown) {
		return ChiefDigestOutput{}, errors.New("итог дня содержит запрещённые проценты уверенности LLM")
	}
	out.Refs = collectUniqueJournalRefs(out.Refs, out.Title, out.BodyMarkdown)
	return out, nil
}

func extractJournalDigestPayload(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("пустой ответ генератора итога дня")
	}
	var env struct {
		Result string `json:"result"`
	}
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &env) == nil && strings.TrimSpace(env.Result) != "" {
		trimmed = strings.TrimSpace(env.Result)
	}
	for _, tag := range []string{"vrn-journal", "json"} {
		if block, ok := extractFencedBlock(trimmed, tag); ok {
			return block, nil
		}
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		return trimmed, nil
	}
	return "", errors.New("в ответе отсутствует JSON-блок ```vrn-journal")
}

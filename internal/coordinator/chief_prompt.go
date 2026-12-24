package coordinator

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// ChiefIntakeBrief pairs an IntakeBrief with its durable intake job ID for ordered cursor tracking.
type ChiefIntakeBrief struct {
	JobID int64
	Brief IntakeBrief
}

// ChiefIntakeTurnPacket holds an assembled ephemeral intake packet and job-level inclusion metadata.
type ChiefIntakeTurnPacket struct {
	Packet               CoordinatorTurnPacket
	Raw                  []byte
	IncludedIntakeJobIDs []int64
	IncludedIntakeCount  int
	CursorJobID          int64
	HasMore              bool
}

// BuildChiefIntakeTurnPacket assembles a <= 16 KiB ephemeral CoordinatorTurnPacket for job-tracked
// IntakeBriefs ordered by ascending JobID, returning exact included job IDs and a safe cursor.
func BuildChiefIntakeTurnPacket(in ChiefPacketInput, items []ChiefIntakeBrief) (ChiefIntakeTurnPacket, error) {
	ordered := slices.Clone(items)
	slices.SortStableFunc(ordered, func(a, b ChiefIntakeBrief) int {
		return cmp.Compare(a.JobID, b.JobID)
	})
	validBriefs := make([]IntakeBrief, 0, len(ordered))
	validJobIDs := make([]int64, 0, len(ordered))
	for _, item := range ordered {
		if sanitized, ok := sanitizePublicIntakeBrief(item.Brief); ok {
			validBriefs = append(validBriefs, sanitized)
			validJobIDs = append(validJobIDs, item.JobID)
		}
	}
	in.EphemeralIntake = true
	in.IntakeBriefs = validBriefs
	pkt, raw, err := BuildChiefTurnPacket(in)
	if err != nil {
		return ChiefIntakeTurnPacket{}, err
	}
	included := len(pkt.IntakeBriefs)
	var includedIDs []int64
	var cursorJobID int64
	if included > 0 {
		includedIDs = slices.Clone(validJobIDs[:included])
		cursorJobID = includedIDs[included-1]
	}
	raw = appendChiefIntentDrift(&pkt, raw, in.MaxBytes, in.IntentDrift, includedIDs)
	return ChiefIntakeTurnPacket{
		Packet:               pkt,
		Raw:                  raw,
		IncludedIntakeJobIDs: includedIDs,
		IncludedIntakeCount:  included,
		CursorJobID:          cursorJobID,
		HasMore:              included < len(validJobIDs),
	}, nil
}

// BuildChiefTurnPacket assembles a <= 16 KiB CoordinatorTurnPacket with strict IFC filtering.
// Main-session packets omit IntakeBriefs so the persistent Chief session remains untainted;
// EphemeralIntake packets include only validated public IntakeBriefs (never private or raw bodies).
func BuildChiefTurnPacket(in ChiefPacketInput) (CoordinatorTurnPacket, []byte, error) {
	var briefs []IntakeBrief
	var pendingDecs []ChiefPendingDecision
	handoff := strings.TrimSpace(in.SessionHandoff)
	if in.EphemeralIntake {
		briefs, handoff = filterPublicIntakeBriefs(in.IntakeBriefs), ""
	} else {
		lvl := strings.ToLower(strings.TrimSpace(in.Safety.ControlLevel))
		allowA3 := lvl == "a3" || lvl == "a4"
		pendingDecs = boundPendingDecisions(in.PendingDecisions, allowA3)
	}
	safety := in.Safety
	safety.ActiveTaints = slices.Clone(in.Safety.ActiveTaints)
	pkt := CoordinatorTurnPacket{
		Batch: sanitizePacketBatch(in.Batch), OpenCards: filterPublicOpenCards(in.OpenCards), PendingDecisions: pendingDecs, IntakeBriefs: briefs, Journal: boundJournalContext(in.Journal, MaxChiefJournalPacketBytes), Friction: boundFrictionContext(in.Friction, MaxChiefFrictionPacketBytes), Safety: safety,
		Schedule:       ChiefScheduleProjection{Compatible: nonNilSlice(slices.Clone(in.Schedule.Compatible)), Waiting: nonNilSlice(slices.Clone(in.Schedule.Waiting)), Active: nonNilSlice(slices.Clone(in.Schedule.Active))},
		SessionHandoff: truncateUTF8Bytes(handoff, MaxChiefCompactionBytes), Instruction: truncateUTF8Bytes(strings.TrimSpace(in.Instruction), MaxChiefOperatorInstructionBytes), Ephemeral: in.EphemeralIntake,
	}
	raw, err := marshalBoundedTurnPacket(&pkt, chiefPacketLimit(in.MaxBytes))
	if err != nil {
		return CoordinatorTurnPacket{}, nil, err
	}
	if !in.EphemeralIntake {
		raw = appendChiefIntentDrift(&pkt, raw, in.MaxBytes, in.IntentDrift, nil)
	}
	return pkt, raw, nil
}

func chiefPacketLimit(limit int) int {
	if limit <= 0 || limit > MaxChiefTurnPacketBytes {
		return MaxChiefTurnPacketBytes
	}
	return limit
}

const (
	maxChiefIntentDriftBytes = 2048
	chiefIntentCompanionPath = "intent_drift_companion_path"
	chiefIntentCheckGap      = "intent_drift_check_gap"
	chiefIntentRisk          = "intent_drift_risk"
)

var chiefIntentEvidenceToken = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./@+-]*$`)

// Use only the space remaining after normal packet filtering and trimming.
func appendChiefIntentDrift(pkt *CoordinatorTurnPacket, raw []byte, maxBytes int, items []ChiefIntentDriftAdvisory, jobIDs []int64) []byte {
	limit := min(chiefPacketLimit(maxBytes), len(raw)+maxChiefIntentDriftBytes)
	for _, a := range items {
		if len(a.Part) > 16 || !chiefIntentEvidenceToken.MatchString(a.Part) || a.PlanVersion <= 0 || !chiefIntentDriftMatches(pkt, a, jobIDs) {
			continue
		}
		switch a.Code {
		case chiefIntentCompanionPath, chiefIntentCheckGap, chiefIntentRisk:
		default:
			continue
		}
		a.Path = chiefIntentToken(a.Path)
		a.Components = chiefIntentTokens(a.Components)
		a.Candidates = chiefIntentTokens(a.Candidates)
		a.Factors = chiefIntentTokens(a.Factors)
		pkt.IntentDrift = append(pkt.IntentDrift, a)
		next, err := json.Marshal(pkt)
		if err != nil || len(next) > limit {
			pkt.IntentDrift = pkt.IntentDrift[:len(pkt.IntentDrift)-1]
			continue
		}
		raw = next
	}
	return raw
}

func chiefIntentDriftMatches(pkt *CoordinatorTurnPacket, a ChiefIntentDriftAdvisory, jobIDs []int64) bool {
	if len(a.TaskKey) > 48 || !chiefIntentEvidenceToken.MatchString(a.TaskKey) {
		return false
	}
	if pkt.Ephemeral {
		i := slices.Index(jobIDs, a.IntakeJobID)
		return a.RequestID == 0 && a.IntakeJobID > 0 && i >= 0 &&
			strings.EqualFold(strings.TrimSpace(pkt.IntakeBriefs[i].SuggestedTaskKey), a.TaskKey)
	}
	return a.IntakeJobID == 0 && a.RequestID > 0 && slices.ContainsFunc(pkt.PendingDecisions, func(d ChiefPendingDecision) bool {
		return d.Gate == "A2" && d.Kind == "plan" && d.RequestID == a.RequestID && d.TaskKey == a.TaskKey && d.Integrity == "trusted"
	})
}

func chiefIntentToken(s string) string {
	if len(s) <= 160 && chiefIntentEvidenceToken.MatchString(s) && !slices.Contains(strings.Split(s, "/"), "..") {
		return s
	}
	return ""
}

func chiefIntentTokens(items []string) []string {
	var out []string
	for _, item := range items[:min(len(items), 6)] {
		if s := chiefIntentToken(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func sanitizePacketBatch(b CoalescedBatch) CoalescedBatch {
	b.TriggerKinds = nonNilSlice(slices.Clone(b.TriggerKinds))
	out := make([]CoalescedEvent, 0, len(b.Events))
	for _, ev := range b.Events {
		ev.Instruction = truncateUTF8Bytes(strings.TrimSpace(ev.Instruction), 512)
		out = append(out, ev)
	}
	b.Events = out
	return b
}

func filterPublicOpenCards(cards []ChiefOpenCard) []ChiefOpenCard {
	out := make([]ChiefOpenCard, 0, len(cards))
	for _, c := range cards {
		if !strings.EqualFold(strings.TrimSpace(c.Confidentiality), IntakeConfidentialityPrivate) {
			c.Confidentiality = IntakeConfidentialityPublic
			out = append(out, c)
		}
	}
	return out
}

func sanitizePublicIntakeBrief(b IntakeBrief) (IntakeBrief, bool) {
	if !strings.EqualFold(strings.TrimSpace(b.Confidentiality), IntakeConfidentialityPublic) ||
		!strings.EqualFold(strings.TrimSpace(b.Integrity), IntakeIntegrityUntrusted) ||
		strings.TrimSpace(b.SourceBlobSHA256) == "" || !ValidIntakeSourceKind(b.SourceKind) ||
		intakeDirectiveRe.MatchString(b.Summary) {
		return IntakeBrief{}, false
	}
	b.Confidentiality, b.Integrity = IntakeConfidentialityPublic, IntakeIntegrityUntrusted
	b.Claims, b.RiskSignals, b.Entities = nonNilSlice(slices.Clone(b.Claims)), nonNilSlice(slices.Clone(b.RiskSignals)), nonNilSlice(slices.Clone(b.Entities))
	return b, true
}

func filterPublicIntakeBriefs(briefs []IntakeBrief) []IntakeBrief {
	out := make([]IntakeBrief, 0, len(briefs))
	for _, b := range briefs {
		if sanitized, ok := sanitizePublicIntakeBrief(b); ok {
			out = append(out, sanitized)
		}
	}
	return out
}

func marshalBoundedTurnPacket(pkt *CoordinatorTurnPacket, limit int) ([]byte, error) {
	raw, err := json.Marshal(pkt)
	if err != nil || len(raw) <= limit {
		return raw, err
	}
	pkt.Trimmed = true
	for stage := 0; stage < 9 && len(raw) > limit; stage++ {
		for len(raw) > limit && shrinkPacketStage(pkt, stage) {
			if raw, err = json.Marshal(pkt); err != nil {
				return nil, err
			}
		}
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("CoordinatorTurnPacket exceeds %d byte budget (%d bytes)", limit, len(raw))
	}
	return raw, nil
}

func shrinkPacketStage(pkt *CoordinatorTurnPacket, stage int) bool {
	switch stage {
	case 0:
		if pkt.SessionHandoff == "" {
			return shrinkFrictionOrJournalStage(pkt)
		}
		if len(pkt.SessionHandoff) > 256 {
			pkt.SessionHandoff = truncateUTF8Bytes(pkt.SessionHandoff, len(pkt.SessionHandoff)/2)
		} else {
			pkt.SessionHandoff = ""
		}
		return true
	case 1:
		return halveSlice(&pkt.Schedule.Waiting, 0)
	case 2:
		if halveSlice(&pkt.OpenCards, 0) {
			return true
		}
		return halveSlice(&pkt.PendingDecisions, 0)
	case 3:
		if len(pkt.IntakeBriefs) > 1 {
			pkt.IntakeBriefs = pkt.IntakeBriefs[:len(pkt.IntakeBriefs)-1]
			return true
		}
		return shrinkBriefBodies(pkt.IntakeBriefs)
	case 4:
		for i := range pkt.Schedule.Compatible {
			if len(pkt.Schedule.Compatible[i].Paths) > 2 {
				pkt.Schedule.Compatible[i].Paths = pkt.Schedule.Compatible[i].Paths[:2]
				return true
			}
		}
		return halveSlice(&pkt.Schedule.Compatible, 0)
	case 5:
		return halveSlice(&pkt.Batch.Events, 1)
	case 6:
		return halveSlice(&pkt.Schedule.Active, 0)
	case 7:
		if len(pkt.Instruction) > 128 {
			pkt.Instruction = truncateUTF8Bytes(pkt.Instruction, len(pkt.Instruction)/2)
			return true
		}
	case 8:
		if len(pkt.IntakeBriefs) == 1 {
			return shrinkSingleBriefHard(&pkt.IntakeBriefs[0])
		}
	}
	return false
}

func halveSlice[T any](s *[]T, floor int) bool {
	if len(*s) <= floor {
		return false
	}
	*s = (*s)[:min(len(*s)-1, max(floor, len(*s)/2))]
	return true
}

func shrinkBriefBodies(briefs []IntakeBrief) (changed bool) {
	for i := range briefs {
		if len(briefs[i].Claims) > 2 {
			briefs[i].Claims, changed = briefs[i].Claims[:2], true
		}
		for j := range briefs[i].Claims {
			if len(briefs[i].Claims[j].Statement) > 256 {
				briefs[i].Claims[j].Statement, changed = truncateUTF8Bytes(briefs[i].Claims[j].Statement, 256), true
			}
		}
		if len(briefs[i].Summary) > 256 {
			briefs[i].Summary, changed = truncateUTF8Bytes(briefs[i].Summary, 256), true
		}
		if len(briefs[i].RiskSignals) > 4 {
			briefs[i].RiskSignals, changed = briefs[i].RiskSignals[:4], true
		}
		for j := range briefs[i].RiskSignals {
			if len(briefs[i].RiskSignals[j]) > 128 {
				briefs[i].RiskSignals[j], changed = truncateUTF8Bytes(briefs[i].RiskSignals[j], 128), true
			}
		}
		if len(briefs[i].Entities) > 4 {
			briefs[i].Entities, changed = briefs[i].Entities[:4], true
		}
		for j := range briefs[i].Entities {
			if len(briefs[i].Entities[j]) > 128 {
				briefs[i].Entities[j], changed = truncateUTF8Bytes(briefs[i].Entities[j], 128), true
			}
		}
		if len(briefs[i].SourceRef) > 256 {
			briefs[i].SourceRef, changed = truncateUTF8Bytes(briefs[i].SourceRef, 256), true
		}
	}
	return changed
}

func shrinkSingleBriefHard(b *IntakeBrief) bool {
	if halveSlice(&b.Claims, 0) {
		return true
	}
	if halveSlice(&b.RiskSignals, 0) {
		return true
	}
	if halveSlice(&b.Entities, 0) {
		return true
	}
	if len(b.Summary) > 32 {
		if next := truncateUTF8Bytes(b.Summary, len(b.Summary)/2); len(next) < len(b.Summary) {
			b.Summary = next
			return true
		}
	}
	if b.Summary != "" {
		b.Summary = ""
		return true
	}
	if len(b.SourceRef) > 32 {
		if next := truncateUTF8Bytes(b.SourceRef, len(b.SourceRef)/2); len(next) < len(b.SourceRef) {
			b.SourceRef = next
			return true
		}
	}
	return false
}

// ChiefLocaleFromEnv resolves the preferred Chief prompt locale from VRN_LANG/LC_ALL/LC_MESSAGES/LANG.
func ChiefLocaleFromEnv() string {
	return ResolveChiefLocaleFromEnv(os.LookupEnv)
}

// ResolveChiefLocaleFromEnv resolves a canonical Chief prompt locale using lookup.
func ResolveChiefLocaleFromEnv(lookup func(string) (string, bool)) string {
	if lookup == nil {
		return "en"
	}
	for _, envName := range []string{"VRN_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		raw, ok := lookup(envName)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		tag := normalizeChiefLocaleTag(trimmed)
		if tag == "c" || tag == "posix" {
			return "en"
		}
		if loc, matched := matchChiefLocale(tag); matched {
			return loc
		}
	}
	return "en"
}

func normalizeChiefLocaleTag(raw string) string {
	s := strings.TrimSpace(raw)
	if cut, _, ok := strings.Cut(s, "@"); ok {
		s = cut
	}
	if cut, _, ok := strings.Cut(s, "."); ok {
		s = cut
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", "-")
}

func matchChiefLocale(tag string) (string, bool) {
	if tag == "" || tag == "c" || tag == "posix" {
		return "", false
	}
	primary, _, _ := strings.Cut(tag, "-")
	switch primary {
	case "en":
		return "en", true
	case "ru":
		return "ru", true
	case "zh":
		return "zh-CN", true
	case "ja", "jp":
		return "ja", true
	case "de":
		return "de", true
	case "es":
		return "es", true
	case "fr":
		return "fr", true
	case "ko":
		return "ko", true
	case "pt":
		return "pt-BR", true
	default:
		return "", false
	}
}

func chiefLanguageDisplayName(locale string) string {
	switch locale {
	case "ru":
		return "Russian"
	case "zh-CN":
		return "Simplified Chinese"
	case "ja":
		return "Japanese"
	case "de":
		return "German"
	case "es":
		return "Spanish"
	case "fr":
		return "French"
	case "ko":
		return "Korean"
	case "pt-BR":
		return "Brazilian Portuguese"
	default:
		return "English"
	}
}

// BuildChiefLanguageGuidance returns the English language-adaptation directive for Chief prompts.
func BuildChiefLanguageGuidance(locale string) string {
	loc, ok := matchChiefLocale(normalizeChiefLocaleTag(locale))
	if !ok || loc == "en" {
		return "Language policy: Reply in English by default; if the operator's instruction is written in another language (e.g., Russian), match the operator's language for human-readable prose (`turn_summary`, `title`, `summary`, `rationale`, `foil`, `journal_note`). Keep all `vrn-actions` JSON keys, `kind`, `risk_level`, and `proposed_action.action` enums strictly in English."
	}
	return fmt.Sprintf(
		"Language policy: Preferred operator locale is %s (%s); reply in %s unless the operator explicitly writes in another language, and match the operator's language for human-readable prose (`turn_summary`, `title`, `summary`, `rationale`, `foil`, `journal_note`). Keep all `vrn-actions` JSON keys, `kind`, `risk_level`, and `proposed_action.action` enums strictly in English.",
		chiefLanguageDisplayName(loc), loc, chiefLanguageDisplayName(loc),
	)
}

// BuildChiefPrompt builds the Chief Coordinator prompt for main Per-Turn Resume or ephemeral intake synthesis.
func BuildChiefPrompt(packetJSON []byte, ephemeralIntake bool) string {
	return BuildChiefPromptForLocale(packetJSON, ephemeralIntake, ChiefLocaleFromEnv())
}

type chiefPromptTemplateData struct {
	LanguageGuidance    string
	CardInstructions    string
	MaxJournalNoteRunes int
	PacketJSON          string
}

func chiefPromptLanguageGuidance(locale string) string {
	guidance := BuildChiefLanguageGuidance(locale)
	if directive := FormatDualLanguageDirective("", locale); directive != "" {
		guidance += "\nUse this communication_language fallback when the operator has not explicitly switched languages:\n" + directive
	}
	return guidance + "\nBefore composing a response, check the project working directory's `.vernier/policy.yaml` for `languages`. " +
		"`languages.document` sets document_language for project documentation, including ADRs and OpenSpec. " +
		"`languages.communication` sets communication_language for replies, all human-readable card and journal fields, and any proposed task titles or plan rows. " +
		"Configured values take precedence over locale fallback for their respective prose. When document_language is unset, follow existing repository documentation conventions. " +
		"With `languages.enforce: warn`, check the applicable language and report any mismatch. With `block`, fix mismatches before responding."
}

// BuildChiefPromptForLocale builds the Chief Coordinator prompt with explicit operator locale guidance.
func BuildChiefPromptForLocale(packetJSON []byte, ephemeralIntake bool, locale string) string {
	return BuildChiefPromptWithRAG(packetJSON, ephemeralIntake, locale, nil)
}

func renderChiefPrompt(packetJSON []byte, ephemeralIntake bool, locale string) string {
	tmplName := PromptTemplateChiefMain
	instructions := mainCardInstructions
	if ephemeralIntake {
		tmplName = PromptTemplateChiefIntake
		instructions = intakeCardInstructions
	}
	instructions += "\nUse intent_drift_advisories as historical evidence for the matching plan request or linked Intake brief. Existing delegation and approval rules apply."
	return renderEmbeddedOrUserPrompt(tmplName, chiefPromptTemplateData{
		LanguageGuidance:    chiefPromptLanguageGuidance(locale),
		CardInstructions:    instructions,
		MaxJournalNoteRunes: MaxChiefJournalNoteRunes,
		PacketJSON:          string(packetJSON),
	})
}

// ParseChiefTurnOutput parses a Chief response containing ```vrn-actions (or strict JSON).
func ParseChiefTurnOutput(raw string) (ChiefTurnOutput, error) {
	text := outputText(raw)
	if text == "" {
		return ChiefTurnOutput{}, errors.New("empty chief output")
	}
	payload, ok := chiefPayload(text, "vrn-actions")
	if !ok {
		return ChiefTurnOutput{}, errors.New("missing ```vrn-actions JSON block in chief output")
	}
	normalized, err := ValidateAndNormalizeChiefTurnOutputJSON([]byte(payload))
	if err != nil {
		return ChiefTurnOutput{}, err
	}
	var out ChiefTurnOutput
	if err := decodeActionsJSON(normalized, &out, false); err != nil {
		return ChiefTurnOutput{}, err
	}
	out.TurnSummary = strings.TrimSpace(out.TurnSummary)
	if out.Silent {
		out.ActionCards = []ActionCardDraft{}
	} else {
		out.ActionCards = nonNilSlice(out.ActionCards)
	}
	if len(out.ActionCards) > MaxChiefCardsPerTurn {
		return ChiefTurnOutput{}, fmt.Errorf("vrn-actions returned %d cards (limit %d)", len(out.ActionCards), MaxChiefCardsPerTurn)
	}
	return out, nil
}

// BuildCompactionSummary deterministically folds active schedule state and public open cards for handoff.
func BuildCompactionSummary(openCards []ChiefOpenCard, sched ChiefScheduleProjection, lastTurnSummary string) string {
	var b strings.Builder
	if s := strings.TrimSpace(lastTurnSummary); s != "" {
		fmt.Fprintf(&b, "Last turn: %s\n", truncateUTF8Bytes(s, 400))
	}
	if n := min(8, len(sched.Active)); n > 0 {
		items := make([]string, 0, n)
		for _, a := range sched.Active[:n] {
			items = append(items, fmt.Sprintf("%s/%s(%s)", a.TaskKey, a.PartKey, a.Status))
		}
		fmt.Fprintf(&b, "Active runs: %s\n", strings.Join(items, ", "))
	}
	if n := min(6, len(sched.Waiting)); n > 0 {
		items := make([]string, 0, n)
		for _, w := range sched.Waiting[:n] {
			items = append(items, fmt.Sprintf("%s/%s: %s", w.TaskKey, w.PartKey, truncateUTF8Bytes(w.Reason, 80)))
		}
		fmt.Fprintf(&b, "Waiting: %s\n", strings.Join(items, "; "))
	}
	if pub := filterPublicOpenCards(openCards); len(pub) > 0 {
		items := make([]string, 0, min(8, len(pub)))
		for _, c := range pub[:min(8, len(pub))] {
			items = append(items, fmt.Sprintf("#%d[%s,%s] %s", c.ID, c.Kind, c.DedupeKey, truncateUTF8Bytes(c.Title, 80)))
		}
		fmt.Fprintf(&b, "Open cards: %s\n", strings.Join(items, "; "))
	}
	return truncateUTF8Bytes(cmpOr(strings.TrimSpace(b.String()), "Chief Coordinator session handoff: no open cards or active runs."), MaxChiefCompactionBytes)
}

package coordinator

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultChiefFastChatTimeout bounds latency for lightweight Fast Chat turns.
	DefaultChiefFastChatTimeout = 45 * time.Second
	// MaxChiefFastChatPacketBytes bounds the compact JSON snapshot sent in Fast Chat mode.
	MaxChiefFastChatPacketBytes = 4096
	// MaxChiefFastChatInstructionRunes bounds operator questions eligible for Fast Chat.
	MaxChiefFastChatInstructionRunes = 400

	maxFastChatActive           = 8
	maxFastChatWaiting          = 5
	maxFastChatOpenCards        = 8
	maxFastChatPendingDecisions = 8
	maxFastChatRecentTurns      = 4
	maxFastChatTurnFieldBytes   = 240
	maxFastChatTitleBytes       = 120
	maxFastChatReasonBytes      = 120
	maxFastChatInstructionBytes = 1600
)

var fastChatActionDirectives = []string{
	// EN orchestration / code-action / state-mutation directives.
	"dispatch",
	"launch wave",
	"start wave",
	"run wave",
	"plan ",
	"create plan",
	"propose",
	"create task",
	"merge",
	"approve",
	"reject",
	"triage",
	"resolve conflict",
	"unblock",
	"refactor",
	"implement",
	"audit code",
	"inspect code",
	"action card",
	// RU orchestration / code-action / state-mutation directives.
	"запусти",
	"волну",
	"спланируй",
	"составь план",
	"создай задач",
	"создай карточк",
	"смерж",
	"влей",
	"прими ",
	"отклони ",
	"разбери конфликт",
	"разблокируй",
	"проанализируй код",
	"проверь код",
	"сделай задачу",
	"почини",
	"внедри",
	"исправь",
}

// ChiefFastChatTurn summarizes one recent Chief chat exchange for Fast Chat continuity.
type ChiefFastChatTurn struct {
	Instruction string `json:"instruction,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// ChiefFastChatInput carries bounded, IFC-safe state needed to answer a Fast Chat question.
type ChiefFastChatInput struct {
	Safety           ChiefSafetyState
	Schedule         ChiefScheduleProjection
	OpenCards        []ChiefOpenCard
	PendingDecisions []ChiefPendingDecision
	RecentTurns      []ChiefFastChatTurn
	Instruction      string
	MaxBytes         int
}

type chiefFastChatSafety struct {
	Mode            string `json:"mode,omitempty"`
	ControlLevel    string `json:"control_level,omitempty"`
	PausedByBreaker bool   `json:"paused_by_breaker"`
	BreakerState    string `json:"breaker_state,omitempty"`
	PauseReason     string `json:"pause_reason,omitempty"`
	DiskFreeMB      int64  `json:"disk_free_mb,omitempty"`
	DiskLow         bool   `json:"disk_low,omitempty"`
	MaxParallel     int    `json:"max_parallel"`
}

type chiefFastChatActive struct {
	TaskKey string `json:"task_key"`
	PartKey string `json:"part_key,omitempty"`
	Status  string `json:"status,omitempty"`
}

type chiefFastChatWaiting struct {
	TaskKey string `json:"task_key"`
	PartKey string `json:"part_key,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type chiefFastChatCard struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	TaskKey string `json:"task_key,omitempty"`
	PartKey string `json:"part_key,omitempty"`
	Title   string `json:"title"`
}

type chiefFastChatDecision struct {
	Gate    string `json:"gate"`
	Kind    string `json:"kind"`
	TaskKey string `json:"task_key,omitempty"`
	PartKey string `json:"part_key,omitempty"`
	Title   string `json:"title,omitempty"`
}

type chiefFastChatPacket struct {
	Safety           chiefFastChatSafety     `json:"safety"`
	Active           []chiefFastChatActive   `json:"active,omitempty"`
	WaitingCount     int                     `json:"waiting_count"`
	Waiting          []chiefFastChatWaiting  `json:"waiting,omitempty"`
	OpenCards        []chiefFastChatCard     `json:"open_cards,omitempty"`
	PendingDecisions []chiefFastChatDecision `json:"pending_decisions,omitempty"`
	RecentTurns      []ChiefFastChatTurn     `json:"recent_turns,omitempty"`
	Instruction      string                  `json:"instruction"`
	Trimmed          bool                    `json:"trimmed,omitempty"`
}

// IsFastChatInstruction reports whether an operator message is a short conversational/Q&A
// request suitable for the lightweight Fast Chat path rather than a full Chief orchestration turn.
func IsFastChatInstruction(instruction string) bool {
	trimmed := strings.TrimSpace(instruction)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > MaxChiefFastChatInstructionRunes {
		return false
	}
	normalized := strings.Join(strings.Fields(strings.ToLower(trimmed)), " ")
	if strings.HasPrefix(normalized, "/task") {
		return false
	}
	for _, directive := range fastChatActionDirectives {
		if strings.Contains(normalized, directive) {
			return false
		}
	}
	return true
}

// BuildChiefFastChatPacket assembles a <= 4 KiB JSON snapshot for Fast Chat mode with strict
// IFC filtering (public open cards only; never raw untrusted bodies or private cards).
func BuildChiefFastChatPacket(in ChiefFastChatInput) ([]byte, error) {
	pkt := chiefFastChatPacket{
		Safety: chiefFastChatSafety{
			Mode:            strings.TrimSpace(in.Safety.Mode),
			ControlLevel:    strings.TrimSpace(in.Safety.ControlLevel),
			PausedByBreaker: in.Safety.PausedByBreaker,
			BreakerState:    strings.TrimSpace(in.Safety.BreakerState),
			PauseReason:     truncateUTF8Bytes(strings.TrimSpace(in.Safety.PauseReason), maxFastChatReasonBytes),
			DiskFreeMB:      in.Safety.DiskFreeMB,
			DiskLow:         in.Safety.DiskLow,
			MaxParallel:     in.Safety.MaxParallel,
		},
		Active:           compactFastChatActive(in.Schedule.Active),
		WaitingCount:     len(in.Schedule.Waiting),
		Waiting:          compactFastChatWaiting(in.Schedule.Waiting),
		OpenCards:        compactFastChatCards(in.OpenCards),
		PendingDecisions: compactFastChatDecisions(in.PendingDecisions),
		RecentTurns:      compactFastChatTurns(in.RecentTurns),
		Instruction:      truncateUTF8Bytes(strings.TrimSpace(in.Instruction), maxFastChatInstructionBytes),
	}
	return marshalBoundedFastChatPacket(&pkt, fastChatPacketLimit(in.MaxBytes))
}

// BuildChiefFastChatPrompt builds the bounded Fast Chat JSON snapshot and a crisp plain-text
// prompt instructing the model to reply directly without calling tools or reading files.
func BuildChiefFastChatPrompt(in ChiefFastChatInput, locale string) ([]byte, string, error) {
	packetJSON, err := BuildChiefFastChatPacket(in)
	if err != nil {
		return nil, "", err
	}
	var b strings.Builder
	b.WriteString("You are the Vernier Chief Coordinator answering an operator question in Fast Chat mode.\n")
	b.WriteString(BuildChiefLanguageGuidance(locale))
	b.WriteString("\n\nRules:\n")
	b.WriteString("- Answer directly in 2-6 concise sentences in the operator's language using ONLY the JSON snapshot below.\n")
	b.WriteString("- Do NOT call any tools, do NOT read files, and do NOT run shell commands.\n")
	b.WriteString("- Return plain text only (no markdown code fences or JSON wrappers).\n")
	b.WriteString("- If the operator needs an action (dispatch wave, create cards, merge, inspect code), briefly say what they can ask or which button/command (`/pending`, `/pause`, `/resume`, `/task`) to use.\n\n")
	b.WriteString("Snapshot JSON:\n")
	b.Write(packetJSON)
	b.WriteByte('\n')
	return packetJSON, b.String(), nil
}

// BuildFastChatZeroToolProfile hardens a resolved Fast Chat profile into a validated
// 0-tool CLI profile (no tool/shell/auto-approve flags, VRN_INTAKE_TOOLS=0), preserving
// safe model/effort selection flags from the base profile when present.
func BuildFastChatZeroToolProfile(profileID string, base RunnerProfile) (RunnerProfile, error) {
	prof := BuildZeroToolProfile(profileID, base)
	prof.Args = prependSafeFastChatFlags(prof.Args, base.Args)
	if err := ValidateZeroToolProfile(prof); err != nil {
		return RunnerProfile{}, err
	}
	return prof, nil
}

// ResolveFastChatProfile selects a faster enabled runner profile within the same provider family
// when available, falling back to currentProfileID (or ResolveProfile defaults), and hardens it
// into a validated 0-tool CLI profile.
func ResolveFastChatProfile(cfg RunnersConfig, currentProfileID string, lookPath func(string) (string, error)) (string, RunnerProfile, bool) {
	candidates := fastChatProfileCandidates(cfg, currentProfileID)
	for _, candidate := range candidates {
		if id, prof, ok := ResolveProfile(cfg, candidate, lookPath); ok {
			if hardened, err := BuildFastChatZeroToolProfile(id, prof); err == nil {
				return id, hardened, true
			}
		}
	}
	id, prof, ok := ResolveProfile(cfg, currentProfileID, lookPath)
	if !ok {
		return "", RunnerProfile{}, false
	}
	hardened, err := BuildFastChatZeroToolProfile(id, prof)
	if err != nil {
		return "", RunnerProfile{}, false
	}
	return id, hardened, true
}

func prependSafeFastChatFlags(dst, src []string) []string {
	var extra []string
	for i := 0; i < len(src); i++ {
		arg := strings.TrimSpace(src[i])
		switch arg {
		case "-m", "--model", "--effort":
			if i+1 < len(src) {
				val := strings.TrimSpace(src[i+1])
				if val != "" && !strings.HasPrefix(val, "-") && !hasFastChatArgFlag(dst, arg) && !hasFastChatArgFlag(extra, arg) {
					extra = append(extra, arg, val)
				}
				i++
			}
		default:
			for _, prefix := range []string{"-m=", "--model=", "--effort="} {
				if strings.HasPrefix(arg, prefix) && len(arg) > len(prefix) {
					flag := strings.TrimSuffix(prefix, "=")
					if !hasFastChatArgFlag(dst, flag) && !hasFastChatArgFlag(extra, flag) {
						extra = append(extra, arg)
					}
					break
				}
			}
		}
	}
	if len(extra) == 0 {
		return dst
	}
	return append(extra, dst...)
}

func hasFastChatArgFlag(args []string, flag string) bool {
	prefix := flag + "="
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func fastChatProfileCandidates(cfg RunnersConfig, currentProfileID string) []string {
	cur := strings.ToLower(strings.TrimSpace(currentProfileID))
	switch {
	case strings.HasPrefix(cur, "agy"):
		return []string{"agy-fast", "agy-low", "agy-flash"}
	case strings.HasPrefix(cur, "claude"):
		return []string{"claude-haiku", "haiku", "claude-fast"}
	case strings.HasPrefix(cur, "codex"):
		return []string{"codex-mini", "codex-fast"}
	default:
		candidates := []string{"agy-fast", "claude-haiku"}
		var extras []string
		for id := range cfg.Profiles {
			if id == "agy-fast" || id == "claude-haiku" {
				continue
			}
			if isFastChatProfileID(id) {
				extras = append(extras, id)
			}
		}
		slices.Sort(extras)
		return append(candidates, extras...)
	}
}

func isFastChatProfileID(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	for _, token := range []string{"fast", "flash", "haiku", "low"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func fastChatPacketLimit(limit int) int {
	if limit <= 0 || limit > MaxChiefFastChatPacketBytes {
		return MaxChiefFastChatPacketBytes
	}
	return limit
}

func compactFastChatActive(items []ChiefActiveRun) []chiefFastChatActive {
	if len(items) == 0 {
		return nil
	}
	n := min(len(items), maxFastChatActive)
	out := make([]chiefFastChatActive, 0, n)
	for _, a := range items[:n] {
		out = append(out, chiefFastChatActive{
			TaskKey: truncateUTF8Bytes(strings.TrimSpace(a.TaskKey), 64),
			PartKey: truncateUTF8Bytes(strings.TrimSpace(a.PartKey), 32),
			Status:  truncateUTF8Bytes(strings.TrimSpace(a.Status), 32),
		})
	}
	return out
}

func compactFastChatWaiting(items []ChiefWaitingPart) []chiefFastChatWaiting {
	if len(items) == 0 {
		return nil
	}
	n := min(len(items), maxFastChatWaiting)
	out := make([]chiefFastChatWaiting, 0, n)
	for _, w := range items[:n] {
		out = append(out, chiefFastChatWaiting{
			TaskKey: truncateUTF8Bytes(strings.TrimSpace(w.TaskKey), 64),
			PartKey: truncateUTF8Bytes(strings.TrimSpace(w.PartKey), 32),
			Reason:  truncateUTF8Bytes(strings.TrimSpace(w.Reason), maxFastChatReasonBytes),
		})
	}
	return out
}

func compactFastChatCards(cards []ChiefOpenCard) []chiefFastChatCard {
	pub := filterPublicOpenCards(cards)
	if len(pub) == 0 {
		return nil
	}
	n := min(len(pub), maxFastChatOpenCards)
	out := make([]chiefFastChatCard, 0, n)
	for _, c := range pub[:n] {
		out = append(out, chiefFastChatCard{
			ID:      c.ID,
			Kind:    truncateUTF8Bytes(strings.TrimSpace(c.Kind), 48),
			TaskKey: truncateUTF8Bytes(strings.TrimSpace(c.TaskKey), 64),
			PartKey: truncateUTF8Bytes(strings.TrimSpace(c.PartKey), 32),
			Title:   truncateUTF8Bytes(strings.TrimSpace(c.Title), maxFastChatTitleBytes),
		})
	}
	return out
}

func compactFastChatDecisions(items []ChiefPendingDecision) []chiefFastChatDecision {
	if len(items) == 0 {
		return nil
	}
	n := min(len(items), maxFastChatPendingDecisions)
	out := make([]chiefFastChatDecision, 0, n)
	for _, d := range items[:n] {
		out = append(out, chiefFastChatDecision{
			Gate:    strings.ToUpper(strings.TrimSpace(d.Gate)),
			Kind:    strings.ToLower(strings.TrimSpace(d.Kind)),
			TaskKey: truncateUTF8Bytes(strings.TrimSpace(d.TaskKey), 64),
			PartKey: truncateUTF8Bytes(strings.TrimSpace(d.PartKey), 32),
			Title:   truncateUTF8Bytes(strings.TrimSpace(d.Title), maxFastChatTitleBytes),
		})
	}
	return out
}

func compactFastChatTurns(turns []ChiefFastChatTurn) []ChiefFastChatTurn {
	if len(turns) == 0 {
		return nil
	}
	nonEmpty := make([]ChiefFastChatTurn, 0, len(turns))
	for _, t := range turns {
		ins := truncateUTF8Bytes(strings.TrimSpace(t.Instruction), maxFastChatTurnFieldBytes)
		sum := truncateUTF8Bytes(strings.TrimSpace(t.Summary), maxFastChatTurnFieldBytes)
		if ins == "" && sum == "" {
			continue
		}
		nonEmpty = append(nonEmpty, ChiefFastChatTurn{Instruction: ins, Summary: sum})
	}
	if len(nonEmpty) > maxFastChatRecentTurns {
		nonEmpty = nonEmpty[len(nonEmpty)-maxFastChatRecentTurns:]
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	return nonEmpty
}

func marshalBoundedFastChatPacket(pkt *chiefFastChatPacket, limit int) ([]byte, error) {
	raw, err := json.Marshal(pkt)
	if err != nil || len(raw) <= limit {
		return raw, err
	}
	pkt.Trimmed = true
	for stage := 0; stage < 6 && len(raw) > limit; stage++ {
		for len(raw) > limit && shrinkFastChatPacketStage(pkt, stage) {
			if raw, err = json.Marshal(pkt); err != nil {
				return nil, err
			}
		}
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("ChiefFastChatPacket exceeds %d byte budget (%d bytes)", limit, len(raw))
	}
	return raw, nil
}

func shrinkFastChatPacketStage(pkt *chiefFastChatPacket, stage int) bool {
	switch stage {
	case 0:
		if len(pkt.RecentTurns) == 0 {
			return false
		}
		pkt.RecentTurns = pkt.RecentTurns[1:]
		return true
	case 1:
		return halveSlice(&pkt.Waiting, 0)
	case 2:
		return halveSlice(&pkt.PendingDecisions, 0)
	case 3:
		return halveSlice(&pkt.OpenCards, 0)
	case 4:
		return halveSlice(&pkt.Active, 0)
	case 5:
		if pkt.Safety.PauseReason != "" {
			pkt.Safety.PauseReason = ""
			return true
		}
		if len(pkt.Instruction) > 128 {
			pkt.Instruction = truncateUTF8Bytes(pkt.Instruction, len(pkt.Instruction)/2)
			return true
		}
	}
	return false
}

package coordinator

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestIsFastChatInstruction(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		want  bool
	}{
		// Conversational / Q&A / status questions -> fast chat.
		{name: "ru capabilities", input: "что ты умеешь?", want: true},
		{name: "ru how to decide", input: "как принять решение?", want: true},
		{name: "ru active work", input: "что сейчас в работе?", want: true},
		{name: "ru why stuck", input: "почему висит VRN-1288?", want: true},
		{name: "en status", input: "status?", want: true},
		{name: "en what is the plan", input: "What is the plan?", want: true},
		{name: "exact rune limit", input: strings.Repeat("а", MaxChiefFastChatInstructionRunes), want: true},

		// Empty / too long -> full turn.
		{name: "empty", input: "", want: false},
		{name: "whitespace only", input: "   \n\t  ", want: false},
		{name: "over rune limit", input: strings.Repeat("а", MaxChiefFastChatInstructionRunes+1), want: false},

		// Explicit /task command -> full turn.
		{name: "slash task", input: "/task add fast chat", want: false},
		{name: "slash task uppercase", input: "  /TASK VRN-1298", want: false},
		{name: "slash task question", input: "/task что сделать с VRN-1298?", want: false},
		{name: "slash task bot mention", input: "/task@vernier_bot status?", want: false},

		// EN orchestration / code / state-mutation directives -> full turn.
		{name: "en dispatch", input: "dispatch VRN-1298 R1", want: false},
		{name: "en launch wave", input: "Please launch wave now", want: false},
		{name: "en start wave multi-space", input: "start   wave for queue", want: false},
		{name: "en run wave", input: "run wave", want: false},
		{name: "en plan task", input: "plan VRN-1298", want: false},
		{name: "en create plan", input: "create plan for this task", want: false},
		{name: "en propose", input: "propose next steps as card", want: false},
		{name: "en create task", input: "create task for flaky test", want: false},
		{name: "en merge", input: "merge VRN-1298 R1", want: false},
		{name: "en approve", input: "approve request 12", want: false},
		{name: "en reject", input: "reject card 7", want: false},
		{name: "en triage", input: "triage new intake items", want: false},
		{name: "en resolve conflict", input: "resolve conflict on main", want: false},
		{name: "en unblock", input: "unblock VRN-1288", want: false},
		{name: "en refactor", input: "refactor chief_prompt.go", want: false},
		{name: "en implement", input: "implement fast chat", want: false},
		{name: "en audit code", input: "audit code in internal/coordinator", want: false},
		{name: "en inspect code", input: "inspect code for leaks", want: false},
		{name: "en action card", input: "emit an action card", want: false},

		// RU orchestration / code / state-mutation directives -> full turn.
		{name: "ru zapusti", input: "Запусти следующую часть", want: false},
		{name: "ru volnu", input: "открой волну задач", want: false},
		{name: "ru splaniruy", input: "спланируй VRN-1298", want: false},
		{name: "ru sostav plan", input: "составь план работ", want: false},
		{name: "ru sozdai zadachu", input: "создай задачу по багу", want: false},
		{name: "ru sozdai kartochku", input: "создай карточку на запуск", want: false},
		{name: "ru smerzh", input: "смержи ветку R1", want: false},
		{name: "ru vlei", input: "влей изменения в main", want: false},
		{name: "ru primi", input: "прими карточку #4", want: false},
		{name: "ru otkloni", input: "отклони заявку #9", want: false},
		{name: "ru razberi konflikt", input: "разбери конфликт в worktree", want: false},
		{name: "ru razblokiruy", input: "разблокируй VRN-1288", want: false},
		{name: "ru proanaliziruy kod", input: "проанализируй код парсера", want: false},
		{name: "ru prover kod", input: "проверь код в пакете", want: false},
		{name: "ru sdelai zadachu", input: "сделай задачу VRN-1298", want: false},
		{name: "ru pochiny", input: "почини падающий тест", want: false},
		{name: "ru vnedri", input: "внедри кеширование", want: false},
		{name: "ru isprav", input: "исправь ошибку линтера", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsFastChatInstruction(tc.input); got != tc.want {
				t.Fatalf("IsFastChatInstruction(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

func largeFastChatTestInput() ChiefFastChatInput {
	active := make([]ChiefActiveRun, 15)
	for i := range active {
		active[i] = ChiefActiveRun{
			TaskKey: fmt.Sprintf("VRN-%d", 100+i),
			PartKey: fmt.Sprintf("R%d", i+1),
			Status:  DispatchRunning,
		}
	}
	waiting := make([]ChiefWaitingPart, 12)
	for i := range waiting {
		waiting[i] = ChiefWaitingPart{
			TaskKey: fmt.Sprintf("VRN-%d", 200+i),
			PartKey: "R1",
			Reason:  strings.Repeat("blocked-by-dependency-", 12),
		}
	}
	cards := []ChiefOpenCard{
		{ID: 1, Kind: CardKindDispatchBatch, TaskKey: "VRN-1", Title: "Public dispatch card", Confidentiality: IntakeConfidentialityPublic},
		{ID: 2, Kind: CardKindEscalationL3, TaskKey: "VRN-2", Title: "TOP_SECRET_PRIVATE_CARD_TITLE", Confidentiality: IntakeConfidentialityPrivate},
		{ID: 3, Kind: CardKindPlanProposal, TaskKey: "VRN-3", Title: "PRIVATE_MIXED_CASE", Confidentiality: " Private "},
	}
	for i := 4; i <= 20; i++ {
		cards = append(cards, ChiefOpenCard{
			ID:              int64(i),
			Kind:            CardKindPlanProposal,
			TaskKey:         fmt.Sprintf("VRN-%d", i),
			Title:           strings.Repeat(fmt.Sprintf("Public card %d ", i), 10),
			Confidentiality: IntakeConfidentialityPublic,
		})
	}
	decisions := make([]ChiefPendingDecision, 15)
	for i := range decisions {
		decisions[i] = ChiefPendingDecision{
			Gate:            "A2",
			Kind:            "plan",
			TaskKey:         fmt.Sprintf("VRN-%d", 300+i),
			PartKey:         "R1",
			Title:           strings.Repeat(fmt.Sprintf("Pending decision %d ", i), 10),
			RecommendReason: "UNTRUSTED_RAW_REASON_MUST_NOT_APPEAR",
			Integrity:       IntakeIntegrityUntrusted,
		}
	}
	turns := make([]ChiefFastChatTurn, 10)
	for i := range turns {
		turns[i] = ChiefFastChatTurn{
			Instruction: strings.Repeat(fmt.Sprintf("q%d ", i), 120),
			Summary:     strings.Repeat(fmt.Sprintf("ans%d ", i), 120),
		}
	}
	return ChiefFastChatInput{
		Safety: ChiefSafetyState{
			Mode:            ModeArmed,
			ControlLevel:    "a2",
			PausedByBreaker: true,
			PauseReason:     "fail-fast triggered",
			MaxParallel:     2,
		},
		Schedule: ChiefScheduleProjection{
			Active:  active,
			Waiting: waiting,
		},
		OpenCards:        cards,
		PendingDecisions: decisions,
		RecentTurns:      turns,
		Instruction:      "что сейчас в работе?",
	}
}

func TestBuildChiefFastChatPacketBoundedAndIFCFiltered(t *testing.T) {
	t.Parallel()

	in := largeFastChatTestInput()
	raw, err := BuildChiefFastChatPacket(in)
	if err != nil {
		t.Fatalf("BuildChiefFastChatPacket() error = %v", err)
	}
	if len(raw) > MaxChiefFastChatPacketBytes {
		t.Fatalf("packet length = %d bytes, exceeds %d", len(raw), MaxChiefFastChatPacketBytes)
	}
	text := string(raw)
	for _, forbidden := range []string{"TOP_SECRET_PRIVATE_CARD_TITLE", "PRIVATE_MIXED_CASE", "UNTRUSTED_RAW_REASON_MUST_NOT_APPEAR"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("IFC leak: packet contains %q:\n%s", forbidden, text)
		}
	}

	var decoded struct {
		Safety struct {
			Mode            string `json:"mode"`
			ControlLevel    string `json:"control_level"`
			PausedByBreaker bool   `json:"paused_by_breaker"`
			MaxParallel     int    `json:"max_parallel"`
		} `json:"safety"`
		Active           []map[string]any `json:"active"`
		WaitingCount     int              `json:"waiting_count"`
		Waiting          []map[string]any `json:"waiting"`
		OpenCards        []map[string]any `json:"open_cards"`
		PendingDecisions []map[string]any `json:"pending_decisions"`
		RecentTurns      []map[string]any `json:"recent_turns"`
		Instruction      string           `json:"instruction"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("invalid packet JSON: %v", err)
	}
	if decoded.Safety.Mode != ModeArmed || decoded.Safety.ControlLevel != "a2" || !decoded.Safety.PausedByBreaker || decoded.Safety.MaxParallel != 2 {
		t.Fatalf("unexpected safety payload: %+v", decoded.Safety)
	}
	if decoded.WaitingCount != len(in.Schedule.Waiting) {
		t.Fatalf("waiting_count = %d, want %d", decoded.WaitingCount, len(in.Schedule.Waiting))
	}
	if len(decoded.Active) > maxFastChatActive || len(decoded.Waiting) > maxFastChatWaiting ||
		len(decoded.OpenCards) > maxFastChatOpenCards || len(decoded.PendingDecisions) > maxFastChatPendingDecisions ||
		len(decoded.RecentTurns) > maxFastChatRecentTurns {
		t.Fatalf("packet exceeded section caps: active=%d waiting=%d cards=%d decisions=%d turns=%d",
			len(decoded.Active), len(decoded.Waiting), len(decoded.OpenCards), len(decoded.PendingDecisions), len(decoded.RecentTurns))
	}
	if decoded.Instruction != "что сейчас в работе?" {
		t.Fatalf("instruction = %q, want %q", decoded.Instruction, "что сейчас в работе?")
	}
}

func TestBuildChiefFastChatPacketShrinksUnderTightBudget(t *testing.T) {
	t.Parallel()

	in := largeFastChatTestInput()
	in.Schedule.Active = in.Schedule.Active[:2]
	in.Schedule.Waiting = in.Schedule.Waiting[:4]
	in.OpenCards = in.OpenCards[:4]
	in.PendingDecisions = in.PendingDecisions[:4]
	in.RecentTurns = in.RecentTurns[:4]
	in.Instruction = "status?"
	in.MaxBytes = 700

	tight, err := BuildChiefFastChatPacket(in)
	if err != nil {
		t.Fatalf("tight BuildChiefFastChatPacket() error = %v", err)
	}
	if len(tight) > 700 {
		t.Fatalf("tight packet = %d bytes, want <= 700", len(tight))
	}
	if !strings.Contains(string(tight), `"trimmed":true`) {
		t.Fatalf("expected trimmed=true on tight packet: %s", string(tight))
	}
}

func TestBuildChiefFastChatPrompt(t *testing.T) {
	t.Parallel()

	pkt, prompt, err := BuildChiefFastChatPrompt(ChiefFastChatInput{
		Safety: ChiefSafetyState{
			Mode:         ModeSuggest,
			ControlLevel: "a1",
			MaxParallel:  2,
		},
		OpenCards: []ChiefOpenCard{
			{ID: 10, Kind: CardKindDispatchBatch, TaskKey: "VRN-1298", Title: "Public card", Confidentiality: IntakeConfidentialityPublic},
			{ID: 11, Kind: CardKindEscalationL3, TaskKey: "VRN-1299", Title: "SECRET_SHOULD_NOT_APPEAR", Confidentiality: IntakeConfidentialityPrivate},
		},
		Instruction: "что сейчас в работе?",
	}, "ru_RU.UTF-8")
	if err != nil {
		t.Fatalf("BuildChiefFastChatPrompt() error = %v", err)
	}
	if len(pkt) == 0 || len(pkt) > MaxChiefFastChatPacketBytes {
		t.Fatalf("unexpected packet length: %d", len(pkt))
	}
	for _, want := range []string{
		"Preferred operator locale is Russian (ru)",
		"2-6 concise sentences",
		"Do NOT call any tools",
		"do NOT read files",
		"do NOT run shell commands",
		"Return plain text only",
		"/pending",
		"/pause",
		"/resume",
		"/task",
		string(pkt),
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{".vernier/policy.yaml", "SECRET_SHOULD_NOT_APPEAR"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("prompt must not contain %q:\n%s", forbidden, prompt)
		}
	}
}

func TestResolveFastChatProfile(t *testing.T) {
	t.Parallel()

	disabled := false
	lookOK := func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
	lookNone := func(string) (string, error) { return "", errors.New("not found") }

	t.Run("agy family picks agy-fast for agy-medium", func(t *testing.T) {
		t.Parallel()
		cfg := RunnersConfig{
			Profiles: map[string]RunnerProfile{
				"agy-medium":   {Binary: "agy"},
				"agy-fast":     {Binary: "agy", Args: []string{"--model", "flash"}},
				"claude-haiku": {Binary: "claude"},
			},
		}
		id, prof, ok := ResolveFastChatProfile(cfg, "agy-medium", lookOK)
		if !ok || id != "agy-fast" || prof.Binary != "agy" {
			t.Fatalf("ResolveFastChatProfile(agy-medium) = (%q, %+v, %v), want agy-fast", id, prof, ok)
		}
		if err := ValidateZeroToolProfile(prof); err != nil {
			t.Fatalf("agy-fast failed ValidateZeroToolProfile: %v", err)
		}
	})

	t.Run("agy family skips disabled agy-fast and picks agy-low", func(t *testing.T) {
		t.Parallel()
		cfg := RunnersConfig{
			Profiles: map[string]RunnerProfile{
				"agy-medium": {Binary: "agy"},
				"agy-fast":   {Binary: "agy", Enabled: &disabled},
				"agy-low":    {Binary: "agy"},
			},
		}
		id, _, ok := ResolveFastChatProfile(cfg, "agy-medium", lookOK)
		if !ok || id != "agy-low" {
			t.Fatalf("ResolveFastChatProfile(agy-medium) = (%q, %v), want agy-low", id, ok)
		}
	})

	t.Run("claude family picks claude-haiku for claude", func(t *testing.T) {
		t.Parallel()
		cfg := RunnersConfig{
			Profiles: map[string]RunnerProfile{
				"claude-haiku": {Binary: "claude", Args: []string{"--model", "haiku"}},
				"agy-fast":     {Binary: "agy"},
			},
		}
		id, prof, ok := ResolveFastChatProfile(cfg, "claude", lookOK)
		if !ok || id != "claude-haiku" || prof.Binary != "claude" {
			t.Fatalf("ResolveFastChatProfile(claude) = (%q, %+v, %v), want claude-haiku", id, prof, ok)
		}
		if err := ValidateZeroToolProfile(prof); err != nil {
			t.Fatalf("claude-haiku failed ValidateZeroToolProfile: %v", err)
		}
	})

	t.Run("codex family picks codex-mini", func(t *testing.T) {
		t.Parallel()
		cfg := RunnersConfig{
			Profiles: map[string]RunnerProfile{
				"codex-mini": {Binary: "codex"},
			},
		}
		id, _, ok := ResolveFastChatProfile(cfg, "codex", lookOK)
		if !ok || id != "codex-mini" {
			t.Fatalf("ResolveFastChatProfile(codex) = (%q, %v), want codex-mini", id, ok)
		}
	})

	t.Run("unknown family picks deterministic custom fast profile", func(t *testing.T) {
		t.Parallel()
		cfg := RunnersConfig{
			Profiles: map[string]RunnerProfile{
				"custom-main":   {Binary: "custom"},
				"zeta-low":      {Binary: "zeta"},
				"alpha-flash":   {Binary: "alpha"},
				"regular-other": {Binary: "other"},
			},
		}
		id, _, ok := ResolveFastChatProfile(cfg, "custom-main", lookOK)
		if !ok || id != "alpha-flash" {
			t.Fatalf("ResolveFastChatProfile(custom-main) = (%q, %v), want alpha-flash", id, ok)
		}
	})

	t.Run("falls back to currentProfileID when no fast profile exists", func(t *testing.T) {
		t.Parallel()
		cfg := RunnersConfig{
			Profiles: map[string]RunnerProfile{
				"agy-medium":   {Binary: "agy"},
				"claude-haiku": {Binary: "claude"},
			},
		}
		id, prof, ok := ResolveFastChatProfile(cfg, "agy-medium", lookNone)
		if !ok || id != "agy-medium" || prof.Binary != "agy" {
			t.Fatalf("ResolveFastChatProfile(agy-medium fallback) = (%q, %+v, %v), want agy-medium", id, prof, ok)
		}
		if err := ValidateZeroToolProfile(prof); err != nil {
			t.Fatalf("agy-medium fallback failed ValidateZeroToolProfile: %v", err)
		}
	})
}

func TestResolveFastChatProfileZeroToolHardening(t *testing.T) {
	t.Parallel()

	for _, id := range FastBuiltinPresetOrder() {
		base, ok := LookupFastBuiltinPreset(id)
		if !ok {
			t.Fatalf("missing fast builtin %q", id)
		}
		hardened, err := BuildFastChatZeroToolProfile(id, base)
		if err != nil {
			t.Fatalf("BuildFastChatZeroToolProfile(%q) error = %v", id, err)
		}
		if err := ValidateZeroToolProfile(hardened); err != nil {
			t.Fatalf("ValidateZeroToolProfile(%q) error = %v", id, err)
		}
		joined := strings.Join(hardened.Args, " ")
		if strings.Contains(joined, "--dangerously-skip-permissions") || strings.Contains(joined, "workspace-write") {
			t.Fatalf("hardened %q still contains dangerous args: %v", id, hardened.Args)
		}
	}
	if _, err := BuildFastChatZeroToolProfile("broken", RunnerProfile{}); err == nil {
		t.Fatal("expected fail-closed error for empty binary profile")
	}
}

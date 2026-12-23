package coordinator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildDispatchPromptIncludesTaskMetadataAndCommands(t *testing.T) {
	t.Parallel()
	prompt, err := BuildDispatchPrompt(PromptInput{
		TaskKey:     "VRN-347",
		TaskTitle:   "P1 · Supervisor",
		PartKey:     "R1",
		PlanVersion: 2,
		WorkRunID:   368,
		DeskRev:     1420,
		Holder:      "codex-vrn-347-r1",
		Branch:      "coord/vrn-347-r1",
		BaseRef:     "main",
		WorktreePath: "/repo/.worktrees/coord-vrn-347-r1",
		Criterion:    "Обогатить Turn-1 Dispatch Prompt реальным критерием и командами",
		ReturnReason: "Добавить проверку границ C4",
		DiffComments: []DiffCommentContext{
			{FilePath: "internal/coordinator/runner.go", LineNumber: 42, CommitSHA: "abcdef1234567", Author: "Вы", Body: "Проверить лимит строк"},
		},
		AllowedPaths: []string{"internal/coordinator/runner.go", "internal/desk/coordinator_supervisor.go", "internal/desk/new_helper.go"},
		FileBudgets: []FileLineBudget{
			{Path: "internal/coordinator/runner.go", Lines: 220, MaxFile: 600, MaxFunc: 120},
			{Path: "internal/desk/coordinator_supervisor.go", Lines: 576, MaxFile: 600, MaxFunc: 120},
			{Path: "internal/desk/new_helper.go", New: true, MaxFile: 600, MaxFunc: 120},
		},
		Components: []ComponentBoundary{
			{
				ID:              "coordinator",
				Name:            "Движок Агента-Координатора",
				Container:       "server",
				MatchedPaths:    []string{"internal/coordinator/runner.go"},
				AllowedOutgoing: []string{"coordinator -> executor"},
			},
			{
				ID:              "desk",
				Name:            "HTTP и обработка команд",
				Container:       "server",
				MatchedPaths:    []string{"internal/desk/coordinator_supervisor.go", "internal/desk/new_helper.go"},
				AllowedOutgoing: []string{"desk -> coordinator", "desk -> spec-catalog"},
			},
		},
		RequiredChecks: []string{"Watchdog marks stalled", "Claude hook supported"},
	})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{
		"VRN-347", "R1", "plan v2", "Run ID: 368", "Desk Rev: 1420",
		"Part criterion:",
		"Обогатить Turn-1 Dispatch Prompt реальным критерием и командами",
		"Return feedback (address before submitting):",
		"Reason: Добавить проверку границ C4",
		"internal/coordinator/runner.go:42 [abcdef1] (Вы): Проверить лимит строк",
		"| File | Lines | Budget (600/120) |",
		"| internal/coordinator/runner.go | 220 | 380 remaining (of 600) |",
		"| internal/desk/coordinator_supervisor.go | 576 | 24 remaining (of 600; tight) |",
		"| internal/desk/new_helper.go | new | 600 remaining (of 600) |",
		"C4 architecture boundaries (openspec/architecture.yaml):",
		"coordinator (server) — Движок Агента-Координатора",
		"Allowed outgoing: coordinator -> executor",
		"desk (server) — HTTP и обработка команд",
		"Allowed outgoing: desk -> coordinator; desk -> spec-catalog",
		"Watchdog marks stalled",
		"Claude hook supported",
		"vrn agent context VRN-347 --part R1 --tier l0",
		"PreToolUse",
		"vrn agent check-write VRN-347 -run 368 -part R1 -path internal/coordinator/runner.go -path internal/desk/coordinator_supervisor.go -path internal/desk/new_helper.go",
		"go test -race ./internal/coordinator ./internal/desk && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`vrn agent evaluate -ref HEAD -scenario 'Watchdog marks stalled' -cmd 'go test -race ./internal/coordinator ./internal/desk'`,
		`vrn agent evaluate -ref HEAD -scenario 'Claude hook supported' -cmd 'go test -race ./internal/coordinator ./internal/desk'`,
		`jq -sc '[.[].scenario_evidence]'`,
		`NEXT=$(vrn agent next VRN-347) && REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)') && ` +
			`printf '%s' "$EV" | vrn agent submit VRN-347 -rev "$REV" -part R1 -run 368 -sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`,
		"Do not read SKILL.md or references/*",
		"no -v on pass",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"go test -race -v", "<PKG>", "<REQUIRED_CHECK>", "<REV>", "-rev 1420"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("prompt must not contain %q:\n%s", forbidden, prompt)
		}
	}
}

func TestBuildDispatchPromptWithoutRunIDOrPaths(t *testing.T) {
	t.Parallel()
	prompt, err := BuildDispatchPrompt(PromptInput{
		TaskKey: "VRN-396",
		PartKey: "R1",
	})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{
		"vrn agent context VRN-396 --part R1 --tier l0",
		"vrn agent check-write VRN-396 -part R1 -path <PATH1> -path <PATH2>",
		"go test -race ./... && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`EV=$(vrn agent evaluate -ref HEAD -scenario 'VRN-396 R1 verification' -cmd 'go test -race ./...' | jq -c '[.scenario_evidence]')`,
		`NEXT=$(vrn agent next VRN-396) && REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)') && ` +
			`printf '%s' "$EV" | vrn agent submit VRN-396 -rev "$REV" -part R1 -sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"<PKG>", "<REQUIRED_CHECK>", "<REV>"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("prompt must not contain %q:\n%s", forbidden, prompt)
		}
	}
}

func TestBuildDispatchPromptOverBudgetFileShowsRatchetWarning(t *testing.T) {
	t.Parallel()
	prompt, err := BuildDispatchPrompt(PromptInput{
		TaskKey: "VRN-404",
		PartKey: "R2",
		FileBudgets: []FileLineBudget{
			{Path: "internal/desk/large.go", Lines: 640, MaxFile: 600, MaxFunc: 120},
		},
		RequiredChecks: []string{"Single check with 'quote'"},
	})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{
		"| internal/desk/large.go | 640 | over 600 by +40 (ratchet: do not grow) |",
		`'Single check with '\''quote'\'''`,
		`| jq -c '[.scenario_evidence]'`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBuildDispatchPromptSanitizesAndRedactsSecrets(t *testing.T) {
	t.Parallel()
	opSecret := "op-super-secret-token-99999"
	prompt, err := BuildDispatchPromptWithRedactions(PromptInput{
		TaskKey:      "VRN-347\x00\n",
		TaskTitle:    "Title\x07 with control\nchars",
		PartKey:      "R1",
		ExtraContext: "Do not use " + opSecret + " or VRN_OPERATOR_TOKEN=leak123",
	}, opSecret)
	if err != nil {
		t.Fatalf("BuildDispatchPromptWithRedactions: %v", err)
	}
	if strings.Contains(prompt, opSecret) || strings.Contains(prompt, "leak123") {
		t.Fatalf("prompt leaked secret material:\n%s", prompt)
	}
	if strings.Contains(prompt, "\x00") || strings.Contains(prompt, "\x07") {
		t.Fatalf("prompt retained control characters:\n%q", prompt)
	}
	if !strings.Contains(prompt, "[REDACTED]") {
		t.Fatalf("expected redaction marker in prompt:\n%s", prompt)
	}
}

func TestBuildDispatchPromptRejectsMissingKeys(t *testing.T) {
	t.Parallel()
	if _, err := BuildDispatchPrompt(PromptInput{PartKey: "R1"}); err == nil {
		t.Fatal("expected error for empty task_key")
	}
	if _, err := BuildDispatchPrompt(PromptInput{TaskKey: "VRN-1"}); err == nil {
		t.Fatal("expected error for empty part_key")
	}
}

func TestBuildResumePromptWithAndWithoutProviderSession(t *testing.T) {
	t.Parallel()
	const wantSubmit = `NEXT=$(vrn agent next VRN-375) && REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)') && ` +
		`printf '%s' "$EV" | vrn agent submit VRN-375 -rev "$REV" -part R1 -run 405 -sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`
	opSecret := "op-resume-secret-token-77777"
	base := PromptInput{
		TaskKey:        "VRN-375",
		TaskTitle:      "P1 · Resume Dispatch",
		PartKey:        "R1",
		PlanVersion:    1,
		WorkRunID:      405,
		DeskRev:        991,
		Holder:         "agy-vrn-375-r1",
		Branch:         "coord/vrn-375-r1-agy-abc123",
		BaseRef:        "main",
		WorktreePath:   "/repo/.worktrees/coord-vrn-375-r1-agy-abc123",
		Criterion:      "Поддержать resume с полным Turn-1 контекстом",
		AllowedPaths:   []string{"internal/coordinator/runner.go"},
		FileBudgets:    []FileLineBudget{{Path: "internal/coordinator/runner.go", Lines: 310, MaxFile: 600, MaxFunc: 120}},
		RequiredChecks: []string{"BuildResumeCommandArgs works"},
	}

	nativePrompt, err := BuildResumePromptWithRedactions(ResumePromptInput{
		PromptInput:          base,
		HasProviderSession:   true,
		InterruptedByRestart: true,
		PreviousStatus:       DispatchStopped,
		PreviousError:        "restarted with " + opSecret,
		GitStatusSummary:     " M internal/coordinator/runner.go",
		OperatorNote:         "finish tests",
	}, opSecret)
	if err != nil {
		t.Fatalf("BuildResumePrompt native: %v", err)
	}
	for _, want := range []string{
		"Resume Task: VRN-375 (R1, plan v1)",
		"Desk Rev: 991",
		"vrn-desk restart",
		"-run 405",
		"coord/vrn-375-r1-agy-abc123",
		"M internal/coordinator/runner.go",
		"finish tests",
		"[REDACTED]",
		"| internal/coordinator/runner.go | 310 | 290 remaining (of 600) |",
		"vrn agent context VRN-375 --part R1 --tier l0",
		"PreToolUse",
		"vrn agent check-write VRN-375 -run 405 -part R1 -path internal/coordinator/runner.go",
		"go test -race ./internal/coordinator && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`EV=$(vrn agent evaluate -ref HEAD -scenario 'BuildResumeCommandArgs works' -cmd 'go test -race ./internal/coordinator' | jq -c '[.scenario_evidence]')`,
		wantSubmit,
		"Do not re-read SKILL.md or references/*",
	} {
		if !strings.Contains(nativePrompt, want) {
			t.Fatalf("native resume prompt missing %q:\n%s", want, nativePrompt)
		}
	}
	for _, forbidden := range []string{opSecret, "<PKG>", "<REQUIRED_CHECK>", "<REV>", "-rev 991"} {
		if strings.Contains(nativePrompt, forbidden) {
			t.Fatalf("native resume prompt must not contain %q:\n%s", forbidden, nativePrompt)
		}
	}

	fallbackPrompt, err := BuildResumePrompt(ResumePromptInput{
		PromptInput:        base,
		HasProviderSession: false,
		PreviousStatus:     DispatchFailed,
		PreviousError:      "exit status 1",
		GitStatusSummary:   " M internal/coordinator/runner.go",
	})
	if err != nil {
		t.Fatalf("BuildResumePrompt fallback: %v", err)
	}
	for _, want := range []string{
		"Task: VRN-375 (R1, plan v1)",
		"Desk Rev: 991",
		"Part criterion:",
		"Поддержать resume с полным Turn-1 контекстом",
		"| internal/coordinator/runner.go | 310 | 290 remaining (of 600) |",
		"BuildResumeCommandArgs works",
		"Resume notice:",
		"exit status 1",
		"vrn agent context VRN-375 --part R1 --tier l0",
		"vrn agent check-write VRN-375 -run 405 -part R1 -path internal/coordinator/runner.go",
		`EV=$(vrn agent evaluate -ref HEAD -scenario 'BuildResumeCommandArgs works' -cmd 'go test -race ./internal/coordinator' | jq -c '[.scenario_evidence]')`,
		wantSubmit,
		"Do not read SKILL.md or references/*",
	} {
		if !strings.Contains(fallbackPrompt, want) {
			t.Fatalf("fallback resume prompt missing %q:\n%s", want, fallbackPrompt)
		}
	}
	for _, forbidden := range []string{"<PKG>", "<REQUIRED_CHECK>", "<REV>", "-rev 991"} {
		if strings.Contains(fallbackPrompt, forbidden) {
			t.Fatalf("fallback resume prompt must not contain %q:\n%s", forbidden, fallbackPrompt)
		}
	}

	if _, err := BuildResumePrompt(ResumePromptInput{PromptInput: PromptInput{PartKey: "R1"}}); err == nil {
		t.Fatal("expected error for empty task_key")
	}
}

func TestBuildDispatchPromptDetectsPolyglotToolchainAndBaseRef(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		marker    string
		baseRef   string
		paths     []string
		testCmd   string
		wantCmd   string
		wantBase  string
		forbidGo  bool
	}{
		{name: "gradle wrapper", marker: "gradlew", baseRef: "main", paths: []string{"src/main/java/App.java"}, wantCmd: "./gradlew test", wantBase: "-base main", forbidGo: true},
		{name: "maven pom", marker: "pom.xml", baseRef: "develop", paths: []string{"src/main/java/App.java"}, wantCmd: "mvn test", wantBase: "-base develop", forbidGo: true},
		{name: "bun lock", marker: "bun.lock", baseRef: "main", paths: []string{"src/app.ts"}, wantCmd: "bun test", wantBase: "-base main", forbidGo: true},
		{name: "swift package", marker: "Package.swift", baseRef: "main", paths: []string{"Sources/App.swift"}, wantCmd: "swift test", wantBase: "-base main", forbidGo: true},
		{name: "explicit test cmd", marker: "gradlew", baseRef: "release", testCmd: "./gradlew --offline :svc:test", wantCmd: "./gradlew --offline :svc:test", wantBase: "-base release", forbidGo: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.marker != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.marker), []byte("marker\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			prompt, err := BuildDispatchPrompt(PromptInput{
				TaskKey:      "VRN-405",
				PartKey:      "R1",
				BaseRef:      tc.baseRef,
				WorktreePath: dir,
				AllowedPaths: tc.paths,
				TestCmd:      tc.testCmd,
			})
			if err != nil {
				t.Fatalf("BuildDispatchPrompt: %v", err)
			}
			if !strings.Contains(prompt, tc.wantCmd) || !strings.Contains(prompt, "vrn agent arch check -erosion "+tc.wantBase) {
				t.Fatalf("prompt missing %q or %q:\n%s", tc.wantCmd, tc.wantBase, prompt)
			}
			if tc.forbidGo && strings.Contains(prompt, "go test -race") {
				t.Fatalf("non-Go prompt must not hardcode go test -race:\n%s", prompt)
			}
		})
	}
}

func TestBuildDispatchAndResumePromptIncludeOperatorLanguagePolicy(t *testing.T) {
	t.Setenv("VRN_LANG", "ja")
	dispatchPrompt, err := BuildDispatchPrompt(PromptInput{
		TaskKey: "VRN-744",
		PartKey: "R1",
		Locale:  "ru",
	})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	if !strings.Contains(dispatchPrompt, "Preferred operator locale is Russian (ru)") ||
		!strings.Contains(dispatchPrompt, "strictly in Russian") {
		t.Fatalf("dispatch prompt missing explicit Russian language policy:\n%s", dispatchPrompt)
	}

	envPrompt, err := BuildDispatchPrompt(PromptInput{
		TaskKey: "VRN-744",
		PartKey: "R1",
	})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt env fallback: %v", err)
	}
	if !strings.Contains(envPrompt, "Preferred operator locale is Japanese (ja)") {
		t.Fatalf("dispatch prompt did not fall back to VRN_LANG=ja:\n%s", envPrompt)
	}

	resumePrompt, err := BuildResumePrompt(ResumePromptInput{
		PromptInput: PromptInput{
			TaskKey: "VRN-744",
			PartKey: "R1",
			Locale:  "ru",
		},
		HasProviderSession: true,
	})
	if err != nil {
		t.Fatalf("BuildResumePrompt: %v", err)
	}
	if !strings.Contains(resumePrompt, "Preferred operator locale is Russian (ru)") {
		t.Fatalf("resume prompt missing operator language policy:\n%s", resumePrompt)
	}
	for _, tc := range []struct {
		name   string
		prompt string
	}{
		{name: "dispatch", prompt: dispatchPrompt},
		{name: "resume", prompt: resumePrompt},
	} {
		if !strings.Contains(tc.prompt, "Operator-reply subscription:") ||
			!strings.Contains(tc.prompt, "vrn agent wait -request") ||
			!strings.Contains(tc.prompt, "vrn agent watch -consumer") {
			t.Fatalf("%s prompt missing mandatory operator-reply subscription rule:\n%s", tc.name, tc.prompt)
		}
	}
}

func TestBuildDispatchPromptWaveConventionBlockPrefix(t *testing.T) {
	t.Parallel()
	base := PromptInput{
		TaskKey:      "VRN-827",
		TaskTitle:    "Wave convention prefix",
		PartKey:      "R1",
		PlanVersion:  1,
		WorkRunID:    101,
		DeskRev:      500,
		Holder:       "worker-1",
		Branch:       "wave/w1",
		BaseRef:      "main",
		WorktreePath: "/repo/.worktrees/wave-w1",
		AllowedPaths: []string{"internal/a/foo.go"},
	}

	withoutBlock, err := BuildDispatchPromptWithRedactions(base)
	if err != nil {
		t.Fatalf("BuildDispatchPromptWithRedactions empty: %v", err)
	}
	whitespaceOnly := base
	whitespaceOnly.WaveConventionBlock = "  \n\t \n"
	withWhitespace, err := BuildDispatchPromptWithRedactions(whitespaceOnly)
	if err != nil {
		t.Fatalf("BuildDispatchPromptWithRedactions whitespace: %v", err)
	}
	if withWhitespace != withoutBlock {
		t.Fatalf("whitespace-only WaveConventionBlock must produce byte-identical prompt")
	}

	const conv = "## Wave Shared Convention Block\n- Task: VRN-827\n- Part: R1\n- Workers: 2\n\n### Cross-Worker Isolation Rules\n- No cross-worker path intrusion."
	w1 := base
	w1.WaveConventionBlock = conv + "\n"
	w2 := base
	w2.WorkRunID = 102
	w2.Holder = "worker-2"
	w2.Branch = "wave/w2"
	w2.WorktreePath = "/repo/.worktrees/wave-w2"
	w2.AllowedPaths = []string{"internal/b/bar.go"}
	w2.WaveConventionBlock = conv

	p1, err := BuildDispatchPromptWithRedactions(w1)
	if err != nil {
		t.Fatalf("BuildDispatchPromptWithRedactions w1: %v", err)
	}
	p2, err := BuildDispatchPromptWithRedactions(w2)
	if err != nil {
		t.Fatalf("BuildDispatchPromptWithRedactions w2: %v", err)
	}

	wantPrefix := conv + "\n\nTask: VRN-827"
	if !strings.HasPrefix(p1, wantPrefix) {
		t.Fatalf("w1 prompt must start with stable convention prefix before Task header:\n%s", p1)
	}
	if !strings.HasPrefix(p2, wantPrefix) {
		t.Fatalf("w2 prompt must start with identical convention prefix before Task header:\n%s", p2)
	}
	if p1[len(conv)+2:] != withoutBlock {
		t.Fatalf("body after convention prefix must match base prompt verbatim")
	}
}

func TestEmbeddedWorkerAndIntakePromptTemplatesRender(t *testing.T) {
	isolateUserPromptsHome(t)
	logBuf := captureStandardLog(t)

	mapOut, err := RenderPromptTemplate(PromptTemplateIntakeMap, intakeMapTemplateData{
		ChunkIndex: 0, ChunkNumber: 1, TotalChunks: 3, StartOffset: 0, EndOffset: 42,
		Payload: "Subject: Test\n\nBody text",
	})
	if err != nil {
		t.Fatalf("render %s: %v", PromptTemplateIntakeMap, err)
	}
	for _, want := range []string{"Contour 1 Quarantined Intake Spoke (0 tools).", `"chunk_index":0`, `"quote_span":{"start":0,"end":42}`, "Chunk 1/3 (offsets 0..42):", "Subject: Test\n\nBody text"} {
		if !strings.Contains(mapOut, want) {
			t.Fatalf("intake_map missing %q:\n%s", want, mapOut)
		}
	}

	reduceOut := buildIntakeReducePrompt(
		IntakeInput{SourceKind: IntakeSourceEML, SourceRef: "letter:99"},
		IntakeBrief{
			SourceBlobSHA256: strings.Repeat("c", 64), SourceKind: IntakeSourceEML, SourceRef: "letter:99",
			Integrity: IntakeIntegrityUntrusted, Confidentiality: IntakeConfidentialityPrivate,
			Intent: "clarification", Summary: "short summary", Claims: []IntakeClaim{}, RiskSignals: []string{}, Entities: []string{}, ChunkCount: 2,
		},
	)
	for _, want := range []string{"Contour 1 Quarantined Intake Spoke Reduce phase (0 tools).", "Condense eml (letter:99) into ONE JSON ReducePayload", `"summary":"short summary"`} {
		if !strings.Contains(reduceOut, want) {
			t.Fatalf("intake_reduce missing %q:\n%s", want, reduceOut)
		}
	}

	dispatchOut, err := BuildDispatchPrompt(PromptInput{TaskKey: "VRN-960", PartKey: "R2"})
	if err != nil {
		t.Fatalf("BuildDispatchPrompt: %v", err)
	}
	for _, want := range []string{"Task: VRN-960 (R2, plan v1)", "Workflow commands:", "Safety & efficiency rules:"} {
		if !strings.Contains(dispatchOut, want) {
			t.Fatalf("dispatch missing %q:\n%s", want, dispatchOut)
		}
	}

	resumeOut, err := BuildResumePrompt(ResumePromptInput{
		PromptInput: PromptInput{TaskKey: "VRN-960", PartKey: "R2", DeskRev: 777}, HasProviderSession: true,
	})
	if err != nil {
		t.Fatalf("BuildResumePrompt: %v", err)
	}
	for _, want := range []string{"Resume Task: VRN-960 (R2, plan v1)", "Desk Rev: 777", "Resume notice:", "Updated workflow commands:"} {
		if !strings.Contains(resumeOut, want) {
			t.Fatalf("resume missing %q:\n%s", want, resumeOut)
		}
	}
	if logBuf.Len() != 0 {
		t.Fatalf("absent overrides must not log warnings, got: %s", logBuf.String())
	}
}

func TestUserPromptOverridesForDispatchResumeAndIntakeRedactSecrets(t *testing.T) {
	promptsDir := isolateUserPromptsHome(t)
	if err := os.MkdirAll(promptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const opSecret = "op-override-secret-token-424242"

	overrides := map[string]string{
		PromptTemplateDispatch:  "CUSTOM DISPATCH OVERRIDE {{.TaskKey}}/{{.PartKey}}\nEnv: VRN_OPERATOR_TOKEN=inline-leak-1\nExtra: {{.ExtraContext}}\n",
		PromptTemplateResume:    "CUSTOM RESUME OVERRIDE {{.TaskKey}} rev={{.DeskRev}}\nEnv: VRN_CONNECTOR_TOKEN=conn-leak-2\n{{.ResumeBlock}}",
		PromptTemplateIntakeMap: "CUSTOM INTAKE MAP #{{.ChunkNumber}}/{{.TotalChunks}}\nEnv: VRN_OPERATOR_TOKEN=intake-leak-3\nPayload:\n{{.Payload}}\n",
	}
	for name, body := range overrides {
		if err := os.WriteFile(filepath.Join(promptsDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	gotDispatch, err := BuildDispatchPromptWithRedactions(PromptInput{TaskKey: "VRN-960", PartKey: "R2", ExtraContext: "secret=" + opSecret}, opSecret)
	if err != nil {
		t.Fatalf("BuildDispatchPromptWithRedactions override: %v", err)
	}
	if !strings.HasPrefix(gotDispatch, "CUSTOM DISPATCH OVERRIDE VRN-960/R2\n") ||
		strings.Contains(gotDispatch, opSecret) || strings.Contains(gotDispatch, "inline-leak-1") ||
		!strings.Contains(gotDispatch, "VRN_OPERATOR_TOKEN=[REDACTED]") || !strings.Contains(gotDispatch, "secret=[REDACTED]") {
		t.Fatalf("unexpected overridden dispatch prompt:\n%s", gotDispatch)
	}

	gotResume, err := BuildResumePromptWithRedactions(ResumePromptInput{
		PromptInput: PromptInput{TaskKey: "VRN-960", PartKey: "R2", DeskRev: 99}, HasProviderSession: true, PreviousError: "failed with " + opSecret,
	}, opSecret)
	if err != nil {
		t.Fatalf("BuildResumePromptWithRedactions override: %v", err)
	}
	if !strings.HasPrefix(gotResume, "CUSTOM RESUME OVERRIDE VRN-960 rev=99\n") ||
		strings.Contains(gotResume, opSecret) || strings.Contains(gotResume, "conn-leak-2") ||
		!strings.Contains(gotResume, "VRN_CONNECTOR_TOKEN=[REDACTED]") || !strings.Contains(gotResume, "failed with [REDACTED]") {
		t.Fatalf("unexpected overridden resume prompt:\n%s", gotResume)
	}

	gotIntake := buildIntakeMapPrompt(IntakeChunk{
		Index: 1, Total: 4, StartOffset: 10, EndOffset: 50,
		Payload: "line with VRN_CONNECTOR_TOKEN=payload-leak-4",
	})
	if !strings.HasPrefix(gotIntake, "CUSTOM INTAKE MAP #2/4\n") ||
		strings.Contains(gotIntake, "intake-leak-3") || strings.Contains(gotIntake, "payload-leak-4") ||
		!strings.Contains(gotIntake, "VRN_OPERATOR_TOKEN=[REDACTED]") || !strings.Contains(gotIntake, "VRN_CONNECTOR_TOKEN=[REDACTED]") {
		t.Fatalf("unexpected overridden intake_map prompt:\n%s", gotIntake)
	}
}

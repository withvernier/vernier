package coordinator

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func buildTestDiffSummary(comments []DiffCommentContext) string {
	lines := make([]string, 0, len(comments))
	for _, c := range comments {
		anchor := fmt.Sprintf("`%s:%d`", c.FilePath, c.LineNumber)
		if len(c.CommitSHA) >= 7 {
			anchor += fmt.Sprintf(" (`%s`)", c.CommitSHA[:7])
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", anchor, c.Body))
	}
	return strings.Join(lines, "\n")
}

func makeCyrillicDiffComments(n int, commitSHA string) []DiffCommentContext {
	body := strings.TrimSpace(strings.Repeat("заметка ", 250)) // 1999 runes, 3749 UTF-8 bytes
	out := make([]DiffCommentContext, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, DiffCommentContext{
			FilePath:   "src/demo.go",
			LineNumber: i + 1,
			CommitSHA:  commitSHA,
			Body:       body,
		})
	}
	return out
}

func TestFinalizePromptTruncatesOnUTF8RuneBoundaries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
	}{
		{name: "cyrillic 2-byte", input: strings.Repeat("Я", MaxDispatchPromptBytes)},
		{name: "cjk 3-byte", input: "a" + strings.Repeat("漢", MaxDispatchPromptBytes/2)},
		{name: "emoji 4-byte", input: "ab" + strings.Repeat("😀", MaxDispatchPromptBytes/2)},
		{name: "invalid utf8 bytes", input: "ok\xff\xfe" + strings.Repeat("б", MaxDispatchPromptBytes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := finalizePrompt(tc.input, nil)
			if len(got) > MaxDispatchPromptBytes {
				t.Fatalf("len=%d exceeds %d", len(got), MaxDispatchPromptBytes)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("finalizePrompt returned invalid UTF-8 (len=%d)", len(got))
			}
			if len(got) == 0 {
				t.Fatal("expected non-empty truncated output")
			}
		})
	}
}

func TestBuildDispatchPromptDiffCommentsBudgetAndDeduplication(t *testing.T) {
	t.Parallel()
	base := PromptInput{
		TaskKey:      "APP-101",
		PartKey:      "R1",
		AllowedPaths: []string{"src/demo.go"},
		TestCmd:      "go test ./...",
		WorkRunID:    123,
		DeskRev:      2,
		Locale:       "ru",
	}

	for _, n := range []int{0, 1, 7, 8, 9, 20} {
		comments := makeCyrillicDiffComments(n, "")
		var withoutSummaryPrompt string
		for _, withSummary := range []bool{false, true} {
			in := base
			in.DiffComments = comments
			if withSummary && n > 0 {
				in.ReturnReason = buildTestDiffSummary(comments)
			}
			prompt, err := BuildDispatchPrompt(in)
			if err != nil {
				t.Fatalf("n=%d summary=%v: BuildDispatchPrompt: %v", n, withSummary, err)
			}
			if len(prompt) > MaxDispatchPromptBytes {
				t.Fatalf("n=%d summary=%v: len=%d exceeds %d", n, withSummary, len(prompt), MaxDispatchPromptBytes)
			}
			if !utf8.ValidString(prompt) {
				t.Fatalf("n=%d summary=%v: prompt is not valid UTF-8", n, withSummary)
			}
			for _, mandatory := range []string{
				"Allowed paths",
				"- src/demo.go",
				"Workflow commands:",
				"vrn agent check-write APP-101 -run 123 -part R1 -path src/demo.go",
				"vrn agent evaluate -ref HEAD",
				`NEXT=$(vrn agent next APP-101) && REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)')`,
				`vrn agent submit APP-101 -rev "$REV" -part R1 -run 123`,
				"Before working with third-party libraries or specifications, check the local knowledge base with `vrn agent rag search` and `vrn agent rag read`.",
				"Before reading large code files in full, use `vrn agent code outline`, `vrn agent code refs`, and `vrn agent code impact` for AST navigation.",
			} {
				if !strings.Contains(prompt, mandatory) {
					t.Fatalf("n=%d summary=%v: prompt missing mandatory fragment %q", n, withSummary, mandatory)
				}
			}
			if withSummary && n > 0 {
				if strings.Contains(prompt, "Reason:") {
					t.Fatalf("n=%d: auto-summary must not duplicate diff comments in Reason", n)
				}
				if prompt != withoutSummaryPrompt {
					t.Fatalf("n=%d: auto-summary prompt (len=%d) should match no-summary prompt (len=%d)", n, len(prompt), len(withoutSummaryPrompt))
				}
			} else {
				withoutSummaryPrompt = prompt
			}

			shown := 0
			for i := 1; i <= n; i++ {
				if strings.Contains(prompt, fmt.Sprintf("- src/demo.go:%d: ", i)) {
					shown++
				}
			}
			if n >= 9 {
				if shown >= n {
					t.Fatalf("n=%d summary=%v: expected truncation when %d comments exceed budget", n, withSummary, n)
				}
				wantOmitted := fmt.Sprintf("- ... +%d more diff comments", n-shown)
				if !strings.Contains(prompt, wantOmitted) {
					t.Fatalf("n=%d summary=%v: missing omitted count notice %q", n, withSummary, wantOmitted)
				}
			}
		}
	}
}

func TestBuildDispatchPromptPreservesCustomReturnReasonAndDedupsSHASummary(t *testing.T) {
	t.Parallel()
	base := PromptInput{
		TaskKey:      "APP-102",
		PartKey:      "R1",
		AllowedPaths: []string{"src/demo.go"},
		WorkRunID:    55,
		DeskRev:      9,
	}

	// Custom human return reason must be preserved alongside diff comments.
	customIn := base
	customIn.ReturnReason = "Исправить валидацию и добавить тесты"
	customIn.DiffComments = makeCyrillicDiffComments(9, "abcdef1234567")
	customPrompt, err := BuildDispatchPrompt(customIn)
	if err != nil {
		t.Fatalf("BuildDispatchPrompt custom reason: %v", err)
	}
	if len(customPrompt) > MaxDispatchPromptBytes || !utf8.ValidString(customPrompt) {
		t.Fatalf("invalid custom prompt: len=%d validUTF8=%v", len(customPrompt), utf8.ValidString(customPrompt))
	}
	for _, want := range []string{
		"Reason: Исправить валидацию и добавить тесты",
		"Allowed paths",
		"vrn agent check-write APP-102",
		"vrn agent submit APP-102",
		"more diff comments",
	} {
		if !strings.Contains(customPrompt, want) {
			t.Fatalf("custom reason prompt missing %q", want)
		}
	}

	// Auto-summary generated with commit SHA must be deduplicated even if DiffCommentContext omits CommitSHA.
	commentsWithSHA := makeCyrillicDiffComments(2, "abcdef1234567")
	commentsNoSHA := makeCyrillicDiffComments(2, "")
	shaIn := base
	shaIn.ReturnReason = buildTestDiffSummary(commentsWithSHA)
	shaIn.DiffComments = commentsNoSHA
	shaPrompt, err := BuildDispatchPrompt(shaIn)
	if err != nil {
		t.Fatalf("BuildDispatchPrompt sha summary: %v", err)
	}
	if strings.Contains(shaPrompt, "Reason:") {
		t.Fatalf("expected SHA auto-summary to be deduplicated:\n%s", shaPrompt)
	}
}

func TestBuildResumePromptPreservesOperatorNoteInBothModes(t *testing.T) {
	t.Parallel()
	base := PromptInput{
		TaskKey:      "APP-101",
		PartKey:      "R1",
		AllowedPaths: []string{"src/demo.go"},
		TestCmd:      "go test ./...",
		WorkRunID:    123,
		DeskRev:      2,
		Locale:       "ru",
	}
	gitStatus := strings.TrimSpace(strings.Repeat("M test.go\n", 200)) // 1999 chars

	for _, hasSession := range []bool{false, true} {
		for _, errSize := range []int{0, 2000, 3800, 4100} {
			t.Run(fmt.Sprintf("session=%v_err=%d", hasSession, errSize), func(t *testing.T) {
				prompt, err := BuildResumePrompt(ResumePromptInput{
					PromptInput:        base,
					HasProviderSession: hasSession,
					PreviousStatus:     DispatchFailed,
					PreviousError:      strings.Repeat("a", errSize),
					GitStatusSummary:   gitStatus,
					OperatorNote:       "OPERATOR_MARKER",
				})
				if err != nil {
					t.Fatalf("BuildResumePrompt: %v", err)
				}
				if len(prompt) > MaxDispatchPromptBytes {
					t.Fatalf("len=%d exceeds %d", len(prompt), MaxDispatchPromptBytes)
				}
				if !utf8.ValidString(prompt) {
					t.Fatal("resume prompt is not valid UTF-8")
				}
				for _, want := range []string{
					"Operator instruction:\nOPERATOR_MARKER",
					"vrn agent check-write APP-101 -run 123 -part R1 -path src/demo.go",
					`NEXT=$(vrn agent next APP-101) && REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)')`,
					`vrn agent submit APP-101 -rev "$REV" -part R1 -run 123`,
				} {
					if !strings.Contains(prompt, want) {
						t.Fatalf("session=%v err=%d: missing %q", hasSession, errSize, want)
					}
				}
			})
		}
	}
}

func TestBuildResumePromptCombinedDiffCommentsAndOperatorNoteBudget(t *testing.T) {
	t.Parallel()
	comments := makeCyrillicDiffComments(20, "")
	base := PromptInput{
		TaskKey:      "APP-103",
		PartKey:      "R1",
		AllowedPaths: []string{"src/demo.go"},
		TestCmd:      "go test ./...",
		WorkRunID:    321,
		DeskRev:      7,
		Locale:       "ru",
		ReturnReason: buildTestDiffSummary(comments),
		DiffComments: comments,
	}
	gitStatus := strings.TrimSpace(strings.Repeat("M test.go\n", 200))

	for _, hasSession := range []bool{false, true} {
		prompt, err := BuildResumePrompt(ResumePromptInput{
			PromptInput:        base,
			HasProviderSession: hasSession,
			PreviousStatus:     DispatchFailed,
			PreviousError:      strings.Repeat("ошибка ", 400),
			GitStatusSummary:   gitStatus,
			OperatorNote:       "OPERATOR_MARKER: сначала поправь тест",
		})
		if err != nil {
			t.Fatalf("session=%v: BuildResumePrompt: %v", hasSession, err)
		}
		if len(prompt) > MaxDispatchPromptBytes {
			t.Fatalf("session=%v: len=%d exceeds %d", hasSession, len(prompt), MaxDispatchPromptBytes)
		}
		if !utf8.ValidString(prompt) {
			t.Fatalf("session=%v: invalid UTF-8", hasSession)
		}
		if strings.Contains(prompt, "Reason:") {
			t.Fatalf("session=%v: auto-summary must not duplicate comments", hasSession)
		}
		for _, want := range []string{
			"OPERATOR_MARKER: сначала поправь тест",
			"more diff comments",
			"vrn agent check-write APP-103 -run 321 -part R1 -path src/demo.go",
			`NEXT=$(vrn agent next APP-103) && REV=$(printf '%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)')`,
			`vrn agent submit APP-103 -rev "$REV" -part R1 -run 321`,
		} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("session=%v: missing %q", hasSession, want)
			}
		}
	}
}

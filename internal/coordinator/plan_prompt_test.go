package coordinator

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIsPlanDispatch(t *testing.T) {
	t.Parallel()
	if PlanDispatchPartKey != "PLAN" || !IsPlanDispatch("PLAN") {
		t.Fatal("PLAN must be the planning dispatch key")
	}
	for _, key := range []string{"", "R1", "plan", " PLAN "} {
		if IsPlanDispatch(key) {
			t.Errorf("IsPlanDispatch(%q) = true", key)
		}
	}
}

func TestBuildPlanPromptIncludesPlanningWorkflow(t *testing.T) {
	t.Parallel()
	prompt, err := BuildPlanPrompt(PlanPromptInput{
		TaskKey:      " APP-42 ",
		TaskTitle:    "Export reports",
		DeskRev:      42,
		ExtraContext: "Include CSV.\nPreserve row order.",
		Locale:       "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Plan task APP-42 in state `needs_plan`",
		"Task title: Export reports",
		"Dispatch desk revision: 42",
		"Include CSV.\nPreserve row order.",
		"strictly read-only",
		"Do not write, edit, or delete files",
		"run `git commit`, or call `vrn agent start`",
		"vrn agent show APP-42",
		"vrn agent context APP-42`",
		"non-overlapping write scopes",
		"exact repository-relative file paths with `-path`",
		"<=600 lines and functions at <=120 lines",
		"targeted `-check` scenarios for the affected modules",
		"Use the current desk revision",
		"vrn agent plan APP-42 -rev <REV> -row '<criterion>' -path '<file>' -check '<scenario>'",
		"If the requirements are ambiguous",
		"vrn agent ask APP-42 -rev <REV>",
		"Preferred operator locale is English (en)",
		"vrn agent wait -request <ID>",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func TestBuildPlanPromptRejectsInvalidTaskKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"", " \x00\n", "VRN-1; touch file"} {
		prompt, err := BuildPlanPrompt(PlanPromptInput{TaskKey: key})
		if err == nil || prompt != "" {
			t.Errorf("BuildPlanPrompt accepted invalid task key %q", key)
		}
	}
}

func TestBuildPlanPromptSanitizesAndRedactsSecrets(t *testing.T) {
	t.Parallel()
	const secret = "explicit-secret-literal"
	prompt, err := BuildPlanPromptWithRedactions(PlanPromptInput{
		TaskKey:      "VRN-42\x00\n",
		TaskTitle:    "Title\x07\n" + secret,
		ExtraContext: "Reference " + secret + "\r\nVRN_OPERATOR_TOKEN=inline-secret\nKeep this line.",
	}, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{secret, "inline-secret", "\x00", "\x07", "\r"} {
		if strings.Contains(prompt, forbidden) {
			t.Error("prompt contains secret material or a control character")
		}
	}
	for _, want := range []string{
		"vrn agent show VRN-42",
		"Task title: Title [REDACTED]",
		"Reference [REDACTED]\nVRN_OPERATOR_TOKEN=[REDACTED]\nKeep this line.",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func TestBuildPlanPromptBoundsExtraContext(t *testing.T) {
	t.Parallel()
	prompt, err := BuildPlanPrompt(PlanPromptInput{
		TaskKey:      "VRN-42",
		ExtraContext: strings.Repeat("界", MaxDispatchPromptBytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(prompt) > MaxDispatchPromptBytes || !utf8.ValidString(prompt) {
		t.Fatalf("expected bounded UTF-8 prompt, got %d bytes", len(prompt))
	}
	if !strings.Contains(prompt, "vrn agent plan VRN-42") || !strings.Contains(prompt, "vrn agent ask VRN-42") {
		t.Fatal("large context displaced planning instructions")
	}
}

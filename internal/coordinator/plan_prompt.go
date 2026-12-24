package coordinator

import (
	"fmt"
	"regexp"
	"strings"
)

// PlanDispatchPartKey identifies a planning dispatch before implementation parts exist.
const PlanDispatchPartKey = "PLAN"

// IsPlanDispatch reports whether partKey is the reserved planning dispatch key.
func IsPlanDispatch(partKey string) bool {
	return partKey == PlanDispatchPartKey
}

// PlanPromptInput carries task metadata for a read-only planning dispatch.
type PlanPromptInput struct {
	DocumentLanguage      string
	CommunicationLanguage string
	LanguageEnforcement   string

	TaskKey      string
	TaskTitle    string
	DeskRev      int64
	ExtraContext string
	RAGContext   []RAGContextSnippet
	Locale       string
}

const taskLanguageSource = "- For settings missing from this prompt, consult the `languages` object from `vrn agent context`. " +
	"`document_language` governs project documentation, including ADRs and OpenSpec. " +
	"`communication_language` governs operator-facing prose, including task titles, plan rows, questions, progress updates, and submit reports. " +
	"Configured languages take precedence over locale fallback. Follow repository conventions for documentation when its language is unset. " +
	"With `enforce: warn`, check the applicable language and report any mismatch. With `enforce: block`, fix mismatches before proceeding.\n"

func workerLanguageGuidance(locale, documentLanguage, communicationLanguage, enforcement string) string {
	guidance := FormatDualLanguageDirective(documentLanguage, communicationLanguage)
	if guidance != "" {
		guidance += "\n"
	}
	if _, configured := matchChiefLocale(normalizeChiefLocaleTag(communicationLanguage)); !configured {
		guidance += buildWorkerLanguageRule(locale)
	}
	switch enforcement {
	case "warn", "block", "off":
		guidance += fmt.Sprintf("- Repository language enforcement is set to `%s`.\n", enforcement)
	}
	return guidance + taskLanguageSource
}

// A task key comes from a project prefix and a positive int64 task number.
var planPromptTaskKey = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,18}$`)

// BuildPlanPrompt builds a sanitized agent instruction prompt for task planning.
func BuildPlanPrompt(in PlanPromptInput) (string, error) {
	return BuildPlanPromptWithRedactions(in)
}

// BuildPlanPromptWithRedactions builds a sanitized prompt and strips supplied secret literals.
func BuildPlanPromptWithRedactions(in PlanPromptInput, secretLiterals ...string) (string, error) {
	taskKey := sanitizeInline(in.TaskKey)
	if taskKey == "" {
		return "", fmt.Errorf("prompt requires non-empty task_key")
	}
	if !planPromptTaskKey.MatchString(taskKey) {
		return "", fmt.Errorf("planning prompt requires a valid task_key")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Plan task %s in state `needs_plan`.\n\n", taskKey)
	b.WriteString("Keep repository research strictly read-only. Do not write, edit, or delete files, modify the Git index or refs, " +
		"create a worktree, run `git commit`, or call `vrn agent start`. Do not run builds or tests during planning.\n\n")
	fmt.Fprintf(&b, "1. Read the task with `vrn agent show %[1]s` and `vrn agent context %[1]s`. "+
		"Review the requirements, source material, and current state. If planning is no longer needed, stop. "+
		"Inspect the relevant code, tests, and architecture with read-only commands.\n", taskKey)
	fmt.Fprintf(&b, "2. Split the work into independently verifiable parts with non-overlapping write scopes. "+
		"For each `-row`, describe the acceptance criterion and list exact repository-relative file paths with `-path`. "+
		"Keep changed files at <=%d lines and functions at <=%d lines. "+
		"Add targeted `-check` scenarios for the affected modules and use `-depends` when one part needs another.\n",
		defaultMaxFileLines, defaultMaxFuncLines)
	fmt.Fprintf(&b, "3. Use the current desk revision from `vrn agent show %[1]s` in place of `<REV>`. "+
		"Send the plan for approval with `vrn agent plan %[1]s -rev <REV> -row '<criterion>' -path '<file>' -check '<scenario>'`, "+
		"repeating the row and its flags for each part. If the requirements are ambiguous, send a focused question via "+
		"`vrn agent ask %[1]s -rev <REV> -title '<title>' -body '<question>' -option '<option A>' -option '<option B>'` instead. "+
		"Keep the repository read-only after sending the plan or question.\n\n", taskKey)
	b.WriteString(workerLanguageGuidance(in.Locale, in.DocumentLanguage, in.CommunicationLanguage, in.LanguageEnforcement))
	b.WriteString(workerSubscriptionRule)

	if title := sanitizeInline(in.TaskTitle); title != "" {
		fmt.Fprintf(&b, "\nTask title: %s\n", title)
	}
	if in.DeskRev > 0 {
		fmt.Fprintf(&b, "Dispatch desk revision: %d\n", in.DeskRev)
	}
	if context := sanitizeMultiline(in.ExtraContext); context != "" {
		fmt.Fprintf(&b, "\nAdditional task context (reference material):\n%s\n", context)
	}
	return finalizePromptWithRAG(b.String(), in.RAGContext, secretLiterals), nil
}

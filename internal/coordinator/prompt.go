package coordinator

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// MaxDispatchPromptBytes caps rendered prompt size to keep stdin delivery bounded.
	MaxDispatchPromptBytes  = 32 * 1024
	maxExtraContextRunes    = 4000
	maxCriterionRunes       = 2000
	maxDiffCommentsInPrompt = 20
	defaultMaxFileLines     = 600
	defaultMaxFuncLines     = 120
)

// FileLineBudget reports the current line count of an allowed file against erosion limits.
type FileLineBudget struct {
	Path    string
	Lines   int
	New     bool
	MaxFile int
	MaxFunc int
}

// DiffCommentContext carries an inline review remark attached to a returned part.
type DiffCommentContext struct {
	FilePath   string
	LineNumber int
	CommitSHA  string
	Body       string
	Author     string
}

// ComponentBoundary summarizes an owning C4 component and its allowed outgoing dependencies.
type ComponentBoundary struct {
	ID              string
	Name            string
	Container       string
	MatchedPaths    []string
	AllowedOutgoing []string
}

// PromptInput carries structured task metadata used to build a safe dispatch prompt.
type PromptInput struct {
	DocumentLanguage      string
	CommunicationLanguage string
	LanguageEnforcement   string

	WaveConventionBlock string
	TaskKey             string
	TaskTitle           string
	PartKey             string
	PlanVersion         int64
	WorkRunID           int64
	DeskRev             int64
	Holder              string
	Branch              string
	BaseRef             string
	WorktreePath        string
	Criterion           string
	ReturnReason        string
	DiffComments        []DiffCommentContext
	AllowedPaths        []string
	FileBudgets         []FileLineBudget
	Components          []ComponentBoundary
	GoPackages          []string
	TestCmd             string
	RequiredChecks      []string
	ExtraContext        string
	ThreadLetters       []ThreadLetterContext
	RAGContext          []RAGContextSnippet
	Locale              string
}

const workerSubscriptionRule = "- Operator-reply subscription: after every `proposal`, `plan`, `ask`, `critical`, `submit`, and on `merge_due`, always subscribe in the background via `vrn agent wait -request <ID>` / `vrn agent wait -letter <ID>` or `vrn agent watch -consumer <NAME> -timeout 10m` (ack cursor, no polling) so you continue immediately when the operator responds.\n"

func buildWorkerLanguageRule(locale string) string {
	effective := strings.TrimSpace(locale)
	if effective == "" {
		effective = ChiefLocaleFromEnv()
	}
	if loc, ok := matchChiefLocale(normalizeChiefLocaleTag(effective)); ok {
		lang := chiefLanguageDisplayName(loc)
		return fmt.Sprintf("- Language policy: Preferred operator locale is %s (%s). As a fallback, write operator-facing prose (replies, proposals, task titles, plan rows, questions, progress messages, friction summaries, and submit descriptions) strictly in %s unless the operator writes in another language. Keep code identifiers, file paths, CLI flags, and JSON keys unchanged.\n", lang, loc, lang)
	}
	return "- Language policy: As a fallback, write operator-facing prose in the operator's selected language (VRN_LANG or task/conversation language). Keep code identifiers, file paths, CLI flags, and JSON keys unchanged.\n"
}

type intakeMapTemplateData struct {
	ChunkIndex  int
	ChunkNumber int
	TotalChunks int
	StartOffset int
	EndOffset   int
	Payload     string
}

type intakeReduceTemplateData struct {
	SourceKind     string
	SourceRef      string
	MaxBriefBytes  int
	AggregatedJSON string
}

type dispatchPromptTemplateData struct {
	WaveConventionBlock string
	TaskKey             string
	PartKey             string
	PlanVersion         int64
	HeaderSection       string
	CriterionSection    string
	ReturnSection       string
	AllowedPathsSection string
	ComponentsSection   string
	RequiredChecks      string
	ContextStep         string
	CheckWriteCmd       string
	TestCmdStyleHint    string
	LocalVerifyChainCmd string
	EvaluateCmd         string
	SubmitCmd           string
	FrictionSection     string
	LanguageRule        string
	SubscriptionRule    string
	TestOutputRule      string
	ExtraContext        string
}

type resumePromptTemplateData struct {
	TaskKey             string
	PartKey             string
	PlanVersion         int64
	DeskRev             int64
	ResumeBlock         string
	ReturnSection       string
	AllowedPathsSection string
	CheckWriteCmd       string
	TestCmdStyleHint    string
	LocalVerifyChainCmd string
	EvaluateCmd         string
	SubmitCmd           string
	LanguageRule        string
	SubscriptionRule    string
}

func renderPromptSection(fn func(*strings.Builder)) string {
	var b strings.Builder
	fn(&b)
	return b.String()
}

// BuildDispatchPrompt builds a sanitized agent instruction prompt for one dispatched part.
func BuildDispatchPrompt(in PromptInput) (string, error) {
	return BuildDispatchPromptWithRedactions(in)
}

// BuildDispatchPromptWithRedactions builds a sanitized prompt and strips any supplied secret literals.
func BuildDispatchPromptWithRedactions(in PromptInput, secretLiterals ...string) (string, error) {
	taskKey := sanitizeInline(in.TaskKey)
	partKey := sanitizeInline(in.PartKey)
	if taskKey == "" {
		return "", fmt.Errorf("prompt requires non-empty task_key")
	}
	if partKey == "" {
		return "", fmt.Errorf("prompt requires non-empty part_key")
	}

	testCmd := resolveProjectTestCmd(in)
	localTestCmd, evalTestCmd := optimizeHeavyGoCommands(in, testCmd)
	baseRef := resolvePromptBaseRef(in.BaseRef)
	ctxStep := "Read compact task context"
	if sanitizeInline(in.Criterion) != "" {
		ctxStep = "Context is pre-computed above; refresh only if needed"
	}
	testOutputRule := "- Keep test output concise and chain verification commands with `&&`."
	if strings.HasPrefix(testCmd, "go test") {
		testOutputRule = "- Keep `go test -race` quiet (omit `-v` unless debugging a failure) and chain checks with `&&`."
	}

	data := dispatchPromptTemplateData{
		WaveConventionBlock: sanitizeMultiline(in.WaveConventionBlock),
		TaskKey:             taskKey,
		PartKey:             partKey,
		PlanVersion:         max(in.PlanVersion, 1),
		HeaderSection:       renderPromptSection(func(b *strings.Builder) { writePromptHeader(b, in, taskKey, partKey) }),
		CriterionSection:    renderPromptSection(func(b *strings.Builder) { writePromptCriterion(b, in.Criterion) }),
		AllowedPathsSection: renderPromptSection(func(b *strings.Builder) { writePromptAllowedPaths(b, in.AllowedPaths, in.FileBudgets) }),
		ComponentsSection:   renderPromptSection(func(b *strings.Builder) { writePromptComponents(b, in.Components) }),
		RequiredChecks:      renderPromptSection(func(b *strings.Builder) { writePromptRequiredChecks(b, in.RequiredChecks) }),
		ContextStep:         ctxStep,
		CheckWriteCmd:       formatBatchCheckWriteCmd(taskKey, partKey, in.WorkRunID, in.AllowedPaths),
		TestCmdStyleHint:    testCmdStyleHint(localTestCmd),
		LocalVerifyChainCmd: formatLocalVerifyChainCmd(localTestCmd, baseRef, in.WorktreePath),
		EvaluateCmd:         formatEvaluateScenarioCmd(taskKey, partKey, in.RequiredChecks, evalTestCmd),
		SubmitCmd:           formatSubmitWithEvidenceCmd(taskKey, partKey, in.WorkRunID, in.DeskRev),
		FrictionSection:     renderPromptSection(func(b *strings.Builder) { writePromptFrictionSection(b, taskKey) }),
		LanguageRule:        strings.TrimSuffix(workerLanguageGuidance(in.Locale, in.DocumentLanguage, in.CommunicationLanguage, in.LanguageEnforcement), "\n"),
		SubscriptionRule:    strings.TrimSuffix(workerSubscriptionRule, "\n"),
		TestOutputRule:      testOutputRule,
		ExtraContext:        truncateRunes(sanitizeMultiline(in.ExtraContext), maxExtraContextRunes),
	}
	rendered := renderEmbeddedOrUserPrompt(PromptTemplateDispatch, data)
	if strings.TrimSpace(in.ReturnReason) != "" || len(in.DiffComments) > 0 {
		baseBytes := len(redactPromptSecrets(rendered, secretLiterals))
		data.ReturnSection = renderPromptReturnFeedback(in.ReturnReason, in.DiffComments, MaxDispatchPromptBytes-baseBytes, secretLiterals)
		if data.ReturnSection != "" {
			rendered = renderEmbeddedOrUserPrompt(PromptTemplateDispatch, data)
		}
	}
	return finalizePromptWithTail(rendered, in.ThreadLetters, in.RAGContext, secretLiterals), nil
}

// ResumePromptInput carries context needed to resume an interrupted or failed dispatch in its worktree.
type ResumePromptInput struct {
	PromptInput
	HasProviderSession   bool
	PreviousStatus       string
	PreviousError        string
	InterruptedByRestart bool
	GitStatusSummary     string
	OperatorNote         string
}

// BuildResumePrompt builds a sanitized prompt for resuming a dispatch in its preserved worktree.
func BuildResumePrompt(in ResumePromptInput) (string, error) {
	return BuildResumePromptWithRedactions(in)
}

func buildResumeNoticeBlock(in ResumePromptInput, maxRunes int) string {
	var opBlock strings.Builder
	if note := sanitizeMultiline(in.OperatorNote); note != "" {
		opBlock.WriteString("Operator instruction:\n")
		opBlock.WriteString(note)
		opBlock.WriteString("\n\n")
	}

	var hdr strings.Builder
	hdr.WriteString("Resume notice:\n")
	if in.InterruptedByRestart {
		hdr.WriteString("- Previous worker process was interrupted by a vrn-desk restart.\n")
	} else if st := sanitizeInline(in.PreviousStatus); st != "" {
		fmt.Fprintf(&hdr, "- Previous dispatch ended with status: %s.\n", st)
	} else {
		hdr.WriteString("- Continuing previously interrupted or failed work in the preserved worktree.\n")
	}
	if in.WorkRunID > 0 {
		fmt.Fprintf(&hdr, "- Active Run ID for this resumed session: %d (use -run %d for check-write and submit).\n", in.WorkRunID, in.WorkRunID)
	}
	if wt := sanitizeInline(in.WorktreePath); wt != "" {
		fmt.Fprintf(&hdr, "- Preserved worktree: %s\n", wt)
	}
	if branch := sanitizeInline(in.Branch); branch != "" {
		fmt.Fprintf(&hdr, "- Preserved branch: %s\n", branch)
	}
	hdr.WriteString("- Inspect `git status`, `git diff`, and `git log` first; preserve valid work already done and finish remaining steps.\n")

	prevErr := sanitizeInline(in.PreviousError)
	gs := sanitizeMultiline(in.GitStatusSummary)
	used := utf8.RuneCountInString(opBlock.String()) + utf8.RuneCountInString(hdr.String())
	errBudget, gsBudget := allocateResumeDiagnosticBudgets(max(maxRunes-used, 0), prevErr, gs)

	var out strings.Builder
	out.WriteString(opBlock.String())
	out.WriteString(hdr.String())
	if prevErr != "" && errBudget > 0 {
		fmt.Fprintf(&out, "- Previous error: %s\n", truncateRunesWithin(prevErr, errBudget))
	}
	if gs != "" && gsBudget > 0 {
		out.WriteString("\nCurrent worktree git status:\n")
		out.WriteString(truncateRunesWithin(gs, gsBudget))
		out.WriteString("\n")
	}
	return out.String()
}

func allocateResumeDiagnosticBudgets(diagBudget int, prevErr, gitStatus string) (int, int) {
	const (
		errOverhead = len("- Previous error: \n")
		gsOverhead  = len("\nCurrent worktree git status:\n\n")
		maxGSRunes  = maxExtraContextRunes / 2
	)
	hasErr, hasGS := prevErr != "", gitStatus != ""
	switch {
	case hasErr && !hasGS:
		return max(diagBudget-errOverhead, 0), 0
	case !hasErr && hasGS:
		return 0, min(maxGSRunes, max(diagBudget-gsOverhead, 0))
	case !hasErr && !hasGS:
		return 0, 0
	}
	avail := max(diagBudget-errOverhead-gsOverhead, 0)
	if avail == 0 {
		return 0, 0
	}
	errLen := utf8.RuneCountInString(prevErr)
	gsLen := min(maxGSRunes, utf8.RuneCountInString(gitStatus))
	half := avail / 2
	if errLen <= half {
		return errLen, min(maxGSRunes, avail-errLen)
	}
	if gsLen <= half {
		return avail - gsLen, gsLen
	}
	return half, min(maxGSRunes, avail-half)
}

// BuildResumePromptWithRedactions builds a sanitized resume prompt and strips any supplied secret literals.
func BuildResumePromptWithRedactions(in ResumePromptInput, secretLiterals ...string) (string, error) {
	taskKey := sanitizeInline(in.TaskKey)
	partKey := sanitizeInline(in.PartKey)
	if taskKey == "" {
		return "", fmt.Errorf("resume prompt requires non-empty task_key")
	}
	if partKey == "" {
		return "", fmt.Errorf("resume prompt requires non-empty part_key")
	}

	resumeBlock := buildResumeNoticeBlock(in, maxExtraContextRunes)
	if in.HasProviderSession {
		allowedPathsSection := ""
		if len(in.FileBudgets) > 0 {
			allowedPathsSection = renderPromptSection(func(b *strings.Builder) { writePromptAllowedPaths(b, in.AllowedPaths, in.FileBudgets) })
		}
		testCmd, baseRef := resolveProjectTestCmd(in.PromptInput), resolvePromptBaseRef(in.BaseRef)
		localTestCmd, evalTestCmd := optimizeHeavyGoCommands(in.PromptInput, testCmd)
		data := resumePromptTemplateData{
			TaskKey:             taskKey,
			PartKey:             partKey,
			PlanVersion:         max(in.PlanVersion, 1),
			DeskRev:             in.DeskRev,
			ResumeBlock:         resumeBlock,
			AllowedPathsSection: allowedPathsSection,
			CheckWriteCmd:       formatBatchCheckWriteCmd(taskKey, partKey, in.WorkRunID, in.AllowedPaths),
			TestCmdStyleHint:    testCmdStyleHint(localTestCmd),
			LocalVerifyChainCmd: formatLocalVerifyChainCmd(localTestCmd, baseRef, in.WorktreePath),
			EvaluateCmd:         formatEvaluateScenarioCmd(taskKey, partKey, in.RequiredChecks, evalTestCmd),
			SubmitCmd:           formatSubmitWithEvidenceCmd(taskKey, partKey, in.WorkRunID, in.DeskRev),
			LanguageRule:        strings.TrimSuffix(workerLanguageGuidance(in.Locale, in.DocumentLanguage, in.CommunicationLanguage, in.LanguageEnforcement), "\n"),
			SubscriptionRule:    strings.TrimSuffix(workerSubscriptionRule, "\n"),
		}
		rendered := renderEmbeddedOrUserPrompt(PromptTemplateResume, data)
		if strings.TrimSpace(in.ReturnReason) != "" || len(in.DiffComments) > 0 {
			baseBytes := len(redactPromptSecrets(rendered, secretLiterals))
			data.ReturnSection = renderPromptReturnFeedback(in.ReturnReason, in.DiffComments, MaxDispatchPromptBytes-baseBytes, secretLiterals)
			if data.ReturnSection != "" {
				rendered = renderEmbeddedOrUserPrompt(PromptTemplateResume, data)
			}
		}
		return finalizePromptWithTail(rendered, in.ThreadLetters, in.RAGContext, secretLiterals), nil
	}

	fallbackIn := in.PromptInput
	extra := resumeBlock
	if existing := sanitizeMultiline(fallbackIn.ExtraContext); existing != "" {
		extra = extra + "\n" + existing
	}
	fallbackIn.ExtraContext = extra
	return BuildDispatchPromptWithRedactions(fallbackIn, secretLiterals...)
}

func writePromptHeader(b *strings.Builder, in PromptInput, taskKey, partKey string) {
	fmt.Fprintf(b, "Task: %s (%s, plan v%d)\n", taskKey, partKey, max(in.PlanVersion, 1))
	if title := sanitizeInline(in.TaskTitle); title != "" {
		fmt.Fprintf(b, "Title: %s\n", title)
	}
	for _, n := range []struct {
		k string
		v int64
	}{{"Run ID", in.WorkRunID}, {"Desk Rev", in.DeskRev}} {
		if n.v > 0 {
			fmt.Fprintf(b, "%s: %d\n", n.k, n.v)
		}
	}
	for _, f := range []struct{ k, v string }{{"Holder", in.Holder}, {"Worktree", in.WorktreePath}, {"Branch", in.Branch}, {"Base Ref", in.BaseRef}} {
		if v := sanitizeInline(f.v); v != "" {
			fmt.Fprintf(b, "%s: %s\n", f.k, v)
		}
	}
}

func writePromptCriterion(b *strings.Builder, rawCriterion string) {
	if criterion := truncateRunes(sanitizeMultiline(rawCriterion), maxCriterionRunes); criterion != "" {
		b.WriteString("\nPart criterion:\n" + criterion + "\n")
	}
}

type formattedDiffComment struct {
	prefix string
	body   string
}

func collectFormattedDiffComments(comments []DiffCommentContext, secretLiterals []string) []formattedDiffComment {
	items := make([]formattedDiffComment, 0, len(comments))
	for _, dc := range comments {
		fp := sanitizeInline(dc.FilePath)
		body := sanitizeInline(dc.Body)
		if fp == "" && body == "" {
			continue
		}
		loc := fp
		if dc.LineNumber > 0 {
			loc = fmt.Sprintf("%s:%d", fp, dc.LineNumber)
		}
		meta := ""
		if sha := sanitizeInline(dc.CommitSHA); sha != "" {
			if len(sha) > 7 {
				sha = sha[:7]
			}
			meta += " [" + sha + "]"
		}
		if author := sanitizeInline(dc.Author); author != "" {
			meta += " (" + author + ")"
		}
		items = append(items, formattedDiffComment{
			prefix: redactPromptSecrets(fmt.Sprintf("- %s%s: ", loc, meta), secretLiterals),
			body:   redactPromptSecrets(body, secretLiterals),
		})
	}
	return items
}

func renderPromptReturnFeedback(rawReason string, comments []DiffCommentContext, budgetBytes int, secretLiterals []string) string {
	items := collectFormattedDiffComments(comments, secretLiterals)
	cleanReason := sanitizeMultiline(rawReason)
	reason := ""
	if len(items) == 0 || !isDiffCommentsAutoSummary(cleanReason, comments) {
		reason = redactPromptSecrets(truncateRunes(cleanReason, maxCriterionRunes/2), secretLiterals)
	}
	if reason == "" && len(items) == 0 {
		return ""
	}
	const returnHeader = "\nReturn feedback (address before submitting):\n"
	if budgetBytes <= len(returnHeader) {
		return ""
	}
	var b strings.Builder
	b.WriteString(returnHeader)
	remaining := budgetBytes - len(returnHeader)

	omissionReserve := 0
	if len(items) > 0 {
		omissionReserve = len(fmt.Sprintf("- ... +%d more diff comments\n", len(items)))
	}
	if reason != "" {
		const reasonPrefix = "Reason: "
		reasonMax := remaining - omissionReserve
		if len(items) == 0 {
			reasonMax = remaining
		}
		if avail := reasonMax - len(reasonPrefix) - 1; avail > 0 {
			line := reasonPrefix + truncateUTF8BytesWithEllipsis(reason, avail) + "\n"
			b.WriteString(line)
			remaining -= len(line)
		}
	}

	total := len(items)
	limit := min(total, maxDiffCommentsInPrompt)
	shown := 0
	for i := 0; i < limit; i++ {
		line := items[i].prefix + items[i].body + "\n"
		needForOmission := 0
		if moreAfter := total - (i + 1); moreAfter > 0 {
			needForOmission = len(fmt.Sprintf("- ... +%d more diff comments\n", moreAfter))
		}
		if len(line)+needForOmission <= remaining {
			b.WriteString(line)
			remaining -= len(line)
			shown++
			continue
		}
		if shown == 0 {
			if avail := remaining - needForOmission - len(items[i].prefix) - 1; avail >= 4 {
				truncLine := items[i].prefix + truncateUTF8BytesWithEllipsis(items[i].body, avail) + "\n"
				b.WriteString(truncLine)
				remaining -= len(truncLine)
				shown++
			}
		}
		break
	}
	if omitted := total - shown; omitted > 0 {
		omissionLine := fmt.Sprintf("- ... +%d more diff comments\n", omitted)
		if len(omissionLine) <= remaining {
			b.WriteString(omissionLine)
		}
	}
	if b.Len() == len(returnHeader) {
		return ""
	}
	return b.String()
}

func writePromptAllowedPaths(b *strings.Builder, allowedPaths []string, budgets []FileLineBudget) {
	if len(budgets) > 0 {
		maxFile, maxFunc := budgets[0].MaxFile, budgets[0].MaxFunc
		if maxFile <= 0 {
			maxFile = defaultMaxFileLines
		}
		if maxFunc <= 0 {
			maxFunc = defaultMaxFuncLines
		}
		fmt.Fprintf(b, "\nAllowed paths & erosion line budget (max %d lines/file, max %d lines/func — do not edit outside these paths):\n", maxFile, maxFunc)
		fmt.Fprintf(b, "| File | Lines | Budget (%d/%d) |\n| --- | ---: | --- |\n", maxFile, maxFunc)
		for _, fb := range budgets {
			p := sanitizeInline(fb.Path)
			if p == "" {
				continue
			}
			limit := fb.MaxFile
			if limit <= 0 {
				limit = maxFile
			}
			rem := limit - fb.Lines
			switch {
			case fb.New:
				fmt.Fprintf(b, "| %s | new | %d remaining (of %d) |\n", p, limit, limit)
			case rem < 0:
				fmt.Fprintf(b, "| %s | %d | over %d by +%d (ratchet: do not grow) |\n", p, fb.Lines, limit, -rem)
			case rem <= 50:
				fmt.Fprintf(b, "| %s | %d | %d remaining (of %d; tight) |\n", p, fb.Lines, rem, limit)
			default:
				fmt.Fprintf(b, "| %s | %d | %d remaining (of %d) |\n", p, fb.Lines, rem, limit)
			}
		}
		return
	}
	b.WriteString("\nAllowed paths (strict scope — do not edit outside these paths):\n")
	if len(allowedPaths) == 0 {
		b.WriteString("- (inspect approved plan via vrn agent context)\n")
		return
	}
	for _, p := range allowedPaths {
		if clean := sanitizeInline(p); clean != "" {
			fmt.Fprintf(b, "- %s\n", clean)
		}
	}
}

func writePromptComponents(b *strings.Builder, components []ComponentBoundary) {
	if len(components) == 0 {
		return
	}
	b.WriteString("\nC4 architecture boundaries (openspec/architecture.yaml):\n")
	for _, comp := range components {
		id := sanitizeInline(comp.ID)
		if id == "" {
			continue
		}
		header := id
		if cont := sanitizeInline(comp.Container); cont != "" {
			header += " (" + cont + ")"
		}
		if name := sanitizeInline(comp.Name); name != "" {
			header += " — " + name
		}
		fmt.Fprintf(b, "- %s\n", header)
		if matched := sanitizeSlice(comp.MatchedPaths); len(matched) > 0 {
			fmt.Fprintf(b, "  Paths: %s\n", strings.Join(matched, ", "))
		}
		if outgoing := sanitizeSlice(comp.AllowedOutgoing); len(outgoing) > 0 {
			fmt.Fprintf(b, "  Allowed outgoing: %s\n", strings.Join(outgoing, "; "))
		} else {
			b.WriteString("  Allowed outgoing: none declared (do not add new cross-component imports)\n")
		}
	}
}

func writePromptRequiredChecks(b *strings.Builder, checks []string) {
	if clean := sanitizeSlice(checks); len(clean) > 0 {
		b.WriteString("\nRequired checks (must be verified and reported as evidence on submit):\n")
		for _, chk := range clean {
			fmt.Fprintf(b, "- %s\n", chk)
		}
	}
}

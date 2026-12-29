package coord

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

func BuildEnrichedPromptInput(
	ctx context.Context, rawState json.RawMessage, q *dbgen.Queries, d coordinator.Dispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef string,
	retrievers ...RAGRetriever,
) coordinator.PromptInput {
	partCtx := loadPromptPartContext(ctx, rawState, q, taskID, d.PartKey)
	languages := loadPromptLanguages(wtPath)
	var waveConventionBlock string
	if workRunID > 0 && q != nil {
		if cb, err := q.WorkRunGetConventionBlock(ctx, workRunID); err == nil {
			waveConventionBlock = strings.TrimSpace(cb)
		}
	}
	var ragContext []coordinator.RAGContextSnippet
	if retriever := firstNonNilRAGRetriever(retrievers); retriever != nil {
		ragQuery := BuildPromptRAGQuery(d.TaskTitle, partCtx.Criterion, d.Paths)
		ragContext = CollectPromptRAGSnippets(ctx, retriever, ragQuery, DefaultPromptRAGMaxBytes)
	}
	return coordinator.PromptInput{
		DocumentLanguage:      languages.Document,
		CommunicationLanguage: languages.Communication,
		LanguageEnforcement:   strings.ToLower(strings.TrimSpace(languages.Enforce)),

		WaveConventionBlock: waveConventionBlock,
		TaskKey:             d.TaskKey,
		TaskTitle:           d.TaskTitle,
		PartKey:             d.PartKey,
		PlanVersion:         d.PlanVersion,
		WorkRunID:           workRunID,
		DeskRev:             partCtx.DeskRev,
		Holder:              holder,
		Branch:              branch,
		BaseRef:             baseRef,
		WorktreePath:        wtPath,
		Criterion:           partCtx.Criterion,
		ReturnReason:        partCtx.ReturnReason,
		DiffComments:        partCtx.DiffComments,
		AllowedPaths:        d.Paths,
		FileBudgets:         CollectPromptFileBudgets(wtPath, d.Paths),
		Components:          CollectPromptComponentBoundaries(wtPath, d.Paths),
		GoPackages:          filterPromptGoPackages(CollectPromptGoPackages(wtPath, d.Paths)),
		RequiredChecks:      partCtx.RequiredChecks,
		ThreadLetters:       ExtractPromptThreadLetters(ctx, rawState, taskID, d.PlanVersion),
		RAGContext:          ragContext,
	}
}

type promptLanguages struct {
	Document      string `yaml:"document"`
	Communication string `yaml:"communication"`
	Enforce       string `yaml:"enforce"`
}

func loadPromptLanguages(wtPath string) promptLanguages {
	root, err := os.OpenRoot(wtPath)
	if err != nil {
		return promptLanguages{}
	}
	defer root.Close()
	const path = ".vernier/policy.yaml"
	const maxBytes = 1 << 20
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return promptLanguages{}
	}
	f, err := root.Open(path)
	if err != nil {
		return promptLanguages{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return promptLanguages{}
	}
	var policy struct {
		Languages promptLanguages `yaml:"languages"`
	}
	if err := yaml.Unmarshal(raw, &policy); err != nil {
		return promptLanguages{}
	}
	return policy.Languages
}

func filterPromptGoPackages(pkgs []string) []string {
	if len(pkgs) == 0 {
		return nil
	}
	out := make([]string, 0, len(pkgs))
	for _, pkg := range pkgs {
		trimmed := strings.TrimSpace(pkg)
		if trimmed == "" || trimmed == "./..." || trimmed == "..." {
			continue
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func loadPromptPartContext(
	ctx context.Context, rawState json.RawMessage, q *dbgen.Queries, taskID, partKey string,
) PromptPartContext {
	out := ExtractPromptPartContext(rawState, taskID, partKey)
	if q != nil {
		if out.DeskRev <= 0 {
			if rev, err := q.GetDeskRev(ctx); err == nil && rev > 0 {
				out.DeskRev = rev
			}
		}
		if len(out.RequiredChecks) == 0 && strings.TrimSpace(taskID) != "" && strings.TrimSpace(partKey) != "" {
			if row, err := q.WorkGetApprovedPartForSubmit(ctx, dbgen.WorkGetApprovedPartForSubmitParams{
				TaskID: taskID, Part: partKey,
			}); err == nil {
				out.RequiredChecks = row.RequiredChecks
			}
		}
	}
	return out
}

type promptThreadState struct {
	Tasks   []promptThreadTask   `json:"tasks"`
	Letters []promptThreadLetter `json:"letters"`
}

type promptThreadTask struct {
	ID      string                     `json:"id"`
	Plan    int64                      `json:"plan"`
	Request int64                      `json:"request"`
	Verdict string                     `json:"verdict"`
	History []promptThreadHistoryEntry `json:"history"`
}

type promptThreadHistoryEntry struct {
	ID       int64  `json:"id"`
	Plan     int64  `json:"plan"`
	Key      string `json:"key"`
	Decision string `json:"decision"`
	At       string `json:"at"`
	When     string `json:"when"`
}

type promptThreadLetter struct {
	ID         int64                   `json:"id"`
	Sender     string                  `json:"sender"`
	Title      string                  `json:"title"`
	Body       string                  `json:"body"`
	Private    bool                    `json:"private"`
	Status     string                  `json:"status"`
	CreatedAt  string                  `json:"created_at"`
	Imported   bool                    `json:"imported"`
	Task       string                  `json:"task"`
	Answer     string                  `json:"answer"`
	AnsweredAt string                  `json:"answered_at"`
	Criterion  *promptThreadCriterion  `json:"criterion"`
	Provenance *promptThreadProvenance `json:"provenance"`
}

type promptThreadCriterion struct {
	Part string `json:"part"`
}

type promptThreadProvenance struct {
	Channel         string `json:"channel"`
	SenderKind      string `json:"sender_kind"`
	Integrity       string `json:"integrity"`
	Confidentiality string `json:"confidentiality"`
}

type rankedThreadLetter struct {
	sortAt time.Time
	letter promptThreadLetter
}

// ExtractPromptThreadLetters returns sanitized public task thread letters
// created (or answered) after the active plan was approved, ordered chronologically.
func ExtractPromptThreadLetters(
	ctx context.Context, rawState json.RawMessage, taskID string, planVersion int64,
) []coordinator.ThreadLetterContext {
	wantTask := strings.TrimSpace(taskID)
	if wantTask == "" || len(rawState) == 0 {
		return nil
	}
	var snap promptThreadState
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return nil
	}
	planApprovedAt := findApprovedPlanTimestamp(snap.Tasks, wantTask, planVersion)
	if planApprovedAt.IsZero() {
		return nil
	}
	var matched []rankedThreadLetter
	for _, letter := range snap.Letters {
		sortAt, ok := qualifyPromptThreadLetter(letter, wantTask, planApprovedAt)
		if !ok {
			continue
		}
		matched = append(matched, rankedThreadLetter{sortAt: sortAt, letter: letter})
	}
	if len(matched) == 0 {
		return nil
	}
	slices.SortStableFunc(matched, func(a, b rankedThreadLetter) int {
		if !a.sortAt.Equal(b.sortAt) {
			if a.sortAt.Before(b.sortAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.letter.ID, b.letter.ID)
	})
	out := make([]coordinator.ThreadLetterContext, 0, len(matched))
	for _, item := range matched {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if ctxEntry, ok := sanitizePromptThreadLetter(ctx, item.letter, item.sortAt); ok {
			out = append(out, ctxEntry)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func findApprovedPlanTimestamp(tasks []promptThreadTask, taskID string, planVersion int64) time.Time {
	var task *promptThreadTask
	for i := range tasks {
		if strings.TrimSpace(tasks[i].ID) == taskID {
			task = &tasks[i]
			break
		}
	}
	if task == nil {
		return time.Time{}
	}
	targetPlan := planVersion
	if targetPlan <= 0 {
		targetPlan = task.Plan
	}
	var approvedAt time.Time
	var bestID int64
	for _, h := range task.History {
		if strings.TrimSpace(h.Key) != "" || !strings.EqualFold(strings.TrimSpace(h.Decision), "approve") {
			continue
		}
		matchesRequest := task.Request > 0 && h.ID == task.Request && (targetPlan == 0 || h.Plan == targetPlan)
		matchesPlan := targetPlan > 0 && h.Plan == targetPlan
		if !matchesRequest && !matchesPlan {
			continue
		}
		ts := parsePromptTimestamp(h.When)
		if ts.IsZero() {
			ts = parsePromptTimestamp(h.At)
		}
		if ts.IsZero() {
			continue
		}
		if approvedAt.IsZero() || h.ID > bestID {
			approvedAt = ts
			bestID = h.ID
		}
	}
	return approvedAt
}

func qualifyPromptThreadLetter(l promptThreadLetter, taskID string, planApprovedAt time.Time) (time.Time, bool) {
	if strings.TrimSpace(l.Task) != taskID || l.Private || l.Imported {
		return time.Time{}, false
	}
	if strings.EqualFold(strings.TrimSpace(l.Status), "dismissed") {
		return time.Time{}, false
	}
	if l.Provenance != nil {
		if !strings.EqualFold(strings.TrimSpace(l.Provenance.Confidentiality), "public") {
			return time.Time{}, false
		}
		if !strings.EqualFold(strings.TrimSpace(l.Provenance.Integrity), "trusted") {
			return time.Time{}, false
		}
		if strings.EqualFold(strings.TrimSpace(l.Provenance.Channel), "system") {
			return time.Time{}, false
		}
	}
	createdAt := parsePromptTimestamp(l.CreatedAt)
	answeredAt := parsePromptTimestamp(l.AnsweredAt)
	hasAnswerAfter := strings.TrimSpace(l.Answer) != "" && !answeredAt.IsZero() && answeredAt.After(planApprovedAt)
	createdAfter := !createdAt.IsZero() && createdAt.After(planApprovedAt)
	if !createdAfter && !hasAnswerAfter {
		return time.Time{}, false
	}
	if hasAnswerAfter && (createdAt.IsZero() || answeredAt.After(createdAt)) {
		return answeredAt, true
	}
	return createdAt, true
}

func sanitizePromptThreadLetter(
	ctx context.Context, l promptThreadLetter, sortAt time.Time,
) (coordinator.ThreadLetterContext, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	title := sanitizePromptThreadField(ctx, l.Title)
	body := sanitizePromptThreadField(ctx, l.Body)
	answer := sanitizePromptThreadField(ctx, l.Answer)
	if title == "" && body == "" && answer == "" {
		return coordinator.ThreadLetterContext{}, false
	}
	var uri string
	if l.ID > 0 {
		uri = fmt.Sprintf("vernier://self/this/-/letters/%d", l.ID)
	}
	var partKey string
	if l.Criterion != nil {
		partKey = sanitizePromptThreadField(ctx, l.Criterion.Part)
	}
	return coordinator.ThreadLetterContext{
		ID:        l.ID,
		URI:       uri,
		Sender:    sanitizePromptThreadField(ctx, l.Sender),
		Title:     title,
		Body:      body,
		Answer:    answer,
		CreatedAt: sortAt.UTC().Format(time.RFC3339),
		PartKey:   partKey,
	}, true
}

func sanitizePromptThreadField(ctx context.Context, raw string) string {
	cleaned, _ := security.StripIngressUnicode(strings.TrimSpace(raw))
	if cleaned == "" {
		return ""
	}
	redacted, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(redacted)
}

func parsePromptTimestamp(raw string) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts
	}
	return time.Time{}
}

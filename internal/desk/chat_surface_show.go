package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	chatShowMaxPathsPerPart     = 10
	chatShowMaxChecksPerPart    = 8
	chatShowMaxRunsShown        = 8
	chatShowSummaryDescRunes    = 400
	chatShowSummaryCritRunes    = 220
	chatShowMaxSingleLineRunes  = 180
	chatShowSecretRedactedLabel = "[REDACTED: secret filtered]"
)

type (
	chatShowTaskDetail struct {
		ID           string         `json:"id"`
		Title        string         `json:"title"`
		Kind         string         `json:"kind"`
		Parent       string         `json:"parent"`
		Number       int            `json:"number"`
		Repo         string         `json:"repo"`
		Branch       string         `json:"branch"`
		State        string         `json:"state"`
		ClosedStatus string         `json:"closed_status"`
		ClosedReason string         `json:"closed_reason"`
		SupersededBy string         `json:"superseded_by"`
		Plan         int            `json:"plan"`
		Verdict      string         `json:"verdict"`
		Runs         []chatShowRun  `json:"runs"`
		Parts        []chatShowPart `json:"parts"`
	}
	chatShowRun struct {
		ID            int64                 `json:"id"`
		Part          string                `json:"part"`
		Plan          int                   `json:"plan"`
		Branch        string                `json:"branch"`
		Holder        string                `json:"holder"`
		SessionMode   string                `json:"session_mode"`
		Tainted       bool                  `json:"tainted"`
		HoldActive    bool                  `json:"hold_active"`
		HoldReason    string                `json:"hold_reason"`
		TestGuard     *chatShowTestGuard    `json:"test_guard"`
		CheckOutcomes []chatShowCheckResult `json:"check_outcomes"`
	}
	chatShowPart struct {
		Key            string                `json:"key"`
		Text           string                `json:"text"`
		Paths          []string              `json:"paths"`
		Depends        []string              `json:"depends"`
		RequiredChecks []string              `json:"required_checks"`
		State          string                `json:"state"`
		Request        int64                 `json:"request"`
		Body           string                `json:"body"`
		Reason         string                `json:"reason"`
		ChecksDue      []string              `json:"checks_due"`
		TestGuard      *chatShowTestGuard    `json:"test_guard"`
		CheckOutcomes  []chatShowCheckResult `json:"check_outcomes"`
		Critical       *chatShowCritical     `json:"critical"`
	}
	chatShowTestGuard struct {
		Passed bool `json:"passed"`
	}
	chatShowCheckResult struct {
		CheckKey string `json:"check_key"`
		Passed   bool   `json:"passed"`
		ExitCode int    `json:"exit_code"`
	}
	chatShowCritical struct {
		Letter int64  `json:"letter"`
		Status string `json:"status"`
	}
	chatShowStateLetters struct {
		Letters []chatShowLetter `json:"letters"`
	}
	chatShowLetter struct {
		ID      int64  `json:"id"`
		Task    string `json:"task"`
		Title   string `json:"title"`
		Body    string `json:"body"`
		Private bool   `json:"private"`
		Status  string `json:"status"`
	}
)

func buildChatTaskDetailsMessage(ctx context.Context, f appChatSurfaceFacade, taskKey string, redaction pluginapi.NotifyRedactionMode) (plugindesk.ChatSemanticMessage, error) {
	q, err := chatDeskQueries(f.app)
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	key, ok := plugindesk.NormalizeWatchTaskKey(taskKey)
	if !ok {
		return plugindesk.ChatSemanticMessage{}, errors.New("некорректный ключ задачи: ожидается формат TASK-N")
	}
	num, ok := parseChatCloseTaskNumber(key)
	if !ok {
		return plugindesk.ChatSemanticMessage{}, errors.New("некорректный номер задачи")
	}
	opCtx := runtime.ChatOperatorContext(ctx)
	row, err := q.MailGetTaskDetailJSON(opCtx, dbgen.MailGetTaskDetailJSONParams{TaskNumber: int32(num)})
	if errors.Is(err, pgx.ErrNoRows) {
		return plugindesk.ChatSemanticMessage{}, fmt.Errorf("задача %s не найдена", key)
	}
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	var detail chatShowTaskDetail
	if err := json.Unmarshal(row.Task, &detail); err != nil {
		return plugindesk.ChatSemanticMessage{}, fmt.Errorf("не удалось прочитать детали задачи %s", key)
	}
	projectName := resolveChatShowProjectName(f.app, detail.Repo)
	var publicDesc string
	if redaction != pluginapi.NotifyRedactionMetadataOnly {
		publicDesc = loadPublicTaskDescription(opCtx, q, detail.ID)
	}
	md := formatChatTaskDetailsMarkdown(opCtx, key, projectName, detail, publicDesc, redaction)
	return chatMD(md), nil
}

func resolveChatShowProjectName(a *App, taskRepo string) string {
	if a == nil {
		return cmp.Or(strings.TrimSpace(taskRepo), "Vernier")
	}
	repoKey := cmp.Or(strings.TrimSpace(taskRepo), strings.TrimSpace(a.project))
	if repo, ok := a.repos[repoKey]; ok && strings.TrimSpace(repo.Path) != "" {
		return projectDisplayName(repoKey, repo)
	}
	return cmp.Or(repoKey, "Vernier")
}

// loadPublicTaskDescription reads the earliest public (non-private under 2D IFC) letter body for the task.
func loadPublicTaskDescription(ctx context.Context, q *dbgen.Queries, taskID string) string {
	if strings.TrimSpace(taskID) == "" {
		return ""
	}
	rawState, err := q.GetDeskStateJSON(ctx)
	if err != nil || len(rawState) == 0 {
		return ""
	}
	var snap chatShowStateLetters
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return ""
	}
	var chosen *chatShowLetter
	for i := range snap.Letters {
		l := &snap.Letters[i]
		if l.Task != taskID || l.Private {
			continue
		}
		if strings.TrimSpace(l.Body) == "" {
			continue
		}
		if !isLetterPublicIFC(ctx, q, l.ID) {
			continue
		}
		if chosen == nil || l.ID < chosen.ID {
			chosen = l
		}
	}
	if chosen == nil {
		return ""
	}
	return strings.TrimSpace(chosen.Body)
}

func isLetterPublicIFC(ctx context.Context, q *dbgen.Queries, letterID int64) bool {
	if letterID <= 0 {
		return false
	}
	prov, err := q.ClaimGetOriginMessageProvenance(ctx, letterID)
	if err != nil {
		// No provenance row means legacy/local letter; l.Private was already checked above.
		return errors.Is(err, pgx.ErrNoRows)
	}
	conf := strings.TrimSpace(prov.Confidentiality)
	return conf == "" || strings.EqualFold(conf, "public")
}

func formatChatTaskDetailsMarkdown(
	ctx context.Context,
	taskKey, projectName string,
	detail chatShowTaskDetail,
	publicDesc string,
	redaction pluginapi.NotifyRedactionMode,
) string {
	metaOnly := redaction == pluginapi.NotifyRedactionMetadataOnly
	proj := scrubChatShowInline(ctx, projectName, 64)
	if proj == "" {
		proj = "Vernier"
	}

	var sections []string
	sections = append(sections, formatChatShowHeader(ctx, taskKey, proj, detail, metaOnly))
	if metaOnly {
		sections = append(sections, "_Тексты описаний и критериев скрыты политикой `metadata_only`._")
	} else if publicDesc != "" {
		if safeDesc := scrubChatShowMultiline(ctx, publicDesc, chatShowSummaryDescRunes); safeDesc != "" {
			sections = append(sections, "**Описание:**\n"+safeDesc)
		}
	}
	if partsSec := formatChatShowParts(ctx, detail.Parts, redaction); partsSec != "" {
		sections = append(sections, partsSec)
	}
	if runsSec := formatChatShowRuns(ctx, detail.Runs, metaOnly); runsSec != "" {
		sections = append(sections, runsSec)
	}
	return strings.Join(sections, "\n\n")
}

func formatChatShowHeader(ctx context.Context, taskKey, proj string, detail chatShowTaskDetail, metaOnly bool) string {
	hdr := fmt.Sprintf("**📋 [%s] %s**", proj, taskKey)
	if !metaOnly {
		if title := scrubChatShowInline(ctx, detail.Title, chatShowMaxSingleLineRunes); title != "" {
			hdr += " — " + title
		}
	}
	lines := []string{hdr}
	lines = append(lines, fmt.Sprintf("• Проект: %s · Статус: **%s**", chatShowCode(proj), chatShowTaskStateLabel(detail)))
	if detail.Kind == "group" {
		lines = append(lines, "• Тип: `group`")
	}
	if detail.Plan > 0 {
		planLine := fmt.Sprintf("• План: `v%d`", detail.Plan)
		if v := strings.TrimSpace(detail.Verdict); v != "" {
			planLine += fmt.Sprintf(" (%s)", scrubChatShowInline(ctx, v, 32))
		}
		if b := scrubChatShowInline(ctx, detail.Branch, 64); b != "" {
			planLine += " · Ветка: " + chatShowCode(b)
		}
		lines = append(lines, planLine)
	} else if b := scrubChatShowInline(ctx, detail.Branch, 64); b != "" {
		lines = append(lines, "• Ветка: "+chatShowCode(b))
	}
	if sup := scrubChatShowInline(ctx, detail.SupersededBy, 64); sup != "" {
		lines = append(lines, "• Заменена на: "+chatShowCode(sup))
	}
	if !metaOnly && strings.TrimSpace(detail.ClosedReason) != "" {
		if reason := scrubChatShowInline(ctx, detail.ClosedReason, chatShowMaxSingleLineRunes); reason != "" {
			lines = append(lines, "• Причина закрытия: "+reason)
		}
	}
	return strings.Join(lines, "\n")
}

func formatChatShowParts(ctx context.Context, parts []chatShowPart, redaction pluginapi.NotifyRedactionMode) string {
	if len(parts) == 0 {
		return ""
	}
	metaOnly := redaction == pluginapi.NotifyRedactionMetadataOnly
	lines := []string{fmt.Sprintf("**Части плана (%d):**", len(parts))}
	for _, p := range parts {
		partKey := scrubChatShowInline(ctx, p.Key, 16)
		if partKey == "" {
			continue
		}
		head := fmt.Sprintf("• %s — %s", chatShowCode(partKey), chatShowPartStateLabel(p.State))
		if len(p.Depends) > 0 {
			head += " · зависит от: " + chatShowCodeList(ctx, p.Depends, 6)
		}
		if p.Critical != nil && p.Critical.Letter > 0 {
			head += fmt.Sprintf(" · ⚠️ critical #%d (%s)", p.Critical.Letter, scrubChatShowInline(ctx, p.Critical.Status, 24))
		}
		lines = append(lines, head)
		if !metaOnly && strings.TrimSpace(p.Text) != "" {
			if crit := scrubChatShowInline(ctx, p.Text, chatShowSummaryCritRunes); crit != "" {
				lines = append(lines, "  Критерий: "+crit)
			}
		}
		if len(p.Paths) > 0 {
			lines = append(lines, "  Пути: "+chatShowCodeList(ctx, p.Paths, chatShowMaxPathsPerPart))
		}
		if checks := formatChatShowPartChecks(ctx, p); checks != "" {
			lines = append(lines, "  Проверки: "+checks)
		}
		if !metaOnly && strings.EqualFold(strings.TrimSpace(p.State), "returned") && strings.TrimSpace(p.Reason) != "" {
			if r := scrubChatShowInline(ctx, p.Reason, chatShowMaxSingleLineRunes); r != "" {
				lines = append(lines, "  Возврат: "+r)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func formatChatShowPartChecks(ctx context.Context, p chatShowPart) string {
	var items []string
	if p.TestGuard != nil {
		icon := "❌"
		if p.TestGuard.Passed {
			icon = "✅"
		}
		items = append(items, icon+" `test-guard`")
	}
	outcomeByKey := make(map[string]chatShowCheckResult, len(p.CheckOutcomes))
	for _, o := range p.CheckOutcomes {
		if k := strings.TrimSpace(o.CheckKey); k != "" {
			outcomeByKey[k] = o
		}
	}
	seen := make(map[string]struct{}, len(p.RequiredChecks)+len(p.ChecksDue))
	for _, req := range p.RequiredChecks {
		req = strings.TrimSpace(req)
		if req == "" {
			continue
		}
		seen[req] = struct{}{}
		icon := "⏳"
		if o, ok := outcomeByKey[req]; ok {
			if o.Passed {
				icon = "✅"
			} else {
				icon = "❌"
			}
		} else if !slices.Contains(p.ChecksDue, req) && strings.EqualFold(strings.TrimSpace(p.State), "accepted") {
			icon = "✅"
		}
		items = append(items, icon+" "+chatShowCode(scrubChatShowInline(ctx, req, 96)))
	}
	for _, o := range p.CheckOutcomes {
		k := strings.TrimSpace(o.CheckKey)
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		icon := "❌"
		if o.Passed {
			icon = "✅"
		}
		items = append(items, icon+" "+chatShowCode(scrubChatShowInline(ctx, k, 96)))
	}
	if len(items) == 0 {
		return ""
	}
	if len(items) > chatShowMaxChecksPerPart {
		extra := len(items) - chatShowMaxChecksPerPart
		items = append(items[:chatShowMaxChecksPerPart], fmt.Sprintf("+%d ещё", extra))
	}
	return strings.Join(items, "; ")
}

func formatChatShowRuns(ctx context.Context, runs []chatShowRun, metaOnly bool) string {
	if len(runs) == 0 {
		return ""
	}
	shown := runs[:min(len(runs), chatShowMaxRunsShown)]
	lines := []string{fmt.Sprintf("**Активные запуски (%d):**", len(runs))}
	for _, r := range shown {
		line := fmt.Sprintf("• `#%d` %s", r.ID, chatShowCode(cmp.Or(scrubChatShowInline(ctx, r.Part, 16), "?")))
		if h := scrubChatShowInline(ctx, r.Holder, 48); h != "" {
			line += " · " + chatShowCode(h)
		}
		if b := scrubChatShowInline(ctx, r.Branch, 64); b != "" {
			line += " · " + chatShowCode(b)
		}
		if r.HoldActive {
			line += " · ⏸ hold"
			if !metaOnly && strings.TrimSpace(r.HoldReason) != "" {
				line += " (" + scrubChatShowInline(ctx, r.HoldReason, 80) + ")"
			}
		}
		if r.Tainted {
			line += " · ⚠️ tainted"
		}
		lines = append(lines, line)
	}
	if len(runs) > len(shown) {
		lines = append(lines, fmt.Sprintf("• …и ещё %d", len(runs)-len(shown)))
	}
	return strings.Join(lines, "\n")
}

func chatShowTaskStateLabel(d chatShowTaskDetail) string {
	st := strings.ToLower(strings.TrimSpace(cmp.Or(d.ClosedStatus, d.State)))
	switch st {
	case "needs_plan":
		return "нужен план (`needs_plan`)"
	case "plan_review":
		return "план на ревью (`plan_review`)"
	case "plan_return":
		return "план на доработке (`plan_return`)"
	case "results_due":
		return "в работе (`results_due`)"
	case "merge_due":
		return "ожидает слияния (`merge_due`)"
	case "done":
		return "выполнена (`done`)"
	case "cancelled":
		return "отменена (`cancelled`)"
	case "superseded":
		return "заменена (`superseded`)"
	default:
		if st == "" {
			return "открыта"
		}
		return chatShowCode(st)
	}
}

func chatShowPartStateLabel(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "accepted":
		return "✅ accepted"
	case "review":
		return "🔎 review"
	case "returned":
		return "↩️ returned"
	case "stale":
		return "♻️ stale"
	case "resubmit":
		return "🔁 resubmit"
	case "missing", "":
		return "⏳ missing"
	default:
		return chatShowCode(state)
	}
}

func chatShowCodeList(ctx context.Context, items []string, limit int) string {
	out := make([]string, 0, min(len(items), limit))
	for _, it := range items {
		clean := scrubChatShowInline(ctx, it, 96)
		if clean == "" {
			continue
		}
		if len(out) < limit {
			out = append(out, chatShowCode(clean))
		}
	}
	if len(items) > limit && limit > 0 {
		out = append(out, fmt.Sprintf("+%d ещё", len(items)-limit))
	}
	return strings.Join(out, ", ")
}

func chatShowCode(raw string) string {
	return "`" + strings.ReplaceAll(strings.TrimSpace(raw), "`", "'") + "`"
}

func scrubChatShowInline(ctx context.Context, raw string, maxRunes int) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	clean = strings.Join(strings.Fields(clean), " ")
	if clean == "" {
		return ""
	}
	if hasSecret, _, err := security.HasSecrets(ctx, clean); err != nil || hasSecret {
		return chatShowSecretRedactedLabel
	}
	if maxRunes > 0 && utf8.RuneCountInString(clean) > maxRunes {
		return strings.TrimSpace(string([]rune(clean)[:maxRunes-1])) + "…"
	}
	return clean
}

func scrubChatShowMultiline(ctx context.Context, raw string, maxRunes int) string {
	clean := scrubDeveloperLogSecrets(ctx, raw)
	if clean == "" {
		return ""
	}
	if maxRunes > 0 && utf8.RuneCountInString(clean) > maxRunes {
		return strings.TrimSpace(string([]rune(clean)[:maxRunes-1])) + "…"
	}
	return clean
}

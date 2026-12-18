package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

type harnessImprovementPayload = coordinator.HarnessImprovementPayload[Criteria]

func isHarnessImprovementExecutable(kind string, proposedAction json.RawMessage) bool {
	if !strings.EqualFold(strings.TrimSpace(kind), coordinator.CardKindHarnessImprovement) {
		return false
	}
	trimmed := strings.TrimSpace(string(proposedAction))
	if trimmed == "" || trimmed == "{}" {
		return true
	}
	var req harnessImprovementPayload
	return json.Unmarshal(proposedAction, &req) == nil
}

func enrichActionCardViewWithFriction(v CoordinatorActionCardView) CoordinatorActionCardView {
	v = enrichActionCardView(v)
	if strings.EqualFold(strings.TrimSpace(v.Kind), coordinator.CardKindHarnessImprovement) {
		v.Executable = isHarnessImprovementExecutable(v.Kind, v.ProposedAction)
	}
	return v
}

func (e *deskChiefEngine) executeCardWithFriction(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage,
) ([]CoordinatorDispatch, string, error) {
	if strings.EqualFold(strings.TrimSpace(card.Kind), coordinator.CardKindHarnessImprovement) {
		return e.routeHarnessImprovementContour3(ctx, q, card, payload)
	}
	return e.executeCardContour3(ctx, q, card, payload)
}

func (e *deskChiefEngine) routeHarnessImprovementContour3(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage,
) ([]CoordinatorDispatch, string, error) {
	var req harnessImprovementPayload
	if len(strings.TrimSpace(string(payload))) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, "", problem("Некорректный JSON в proposed_action для harness_improvement")
		}
	}
	title := firstNonEmptyTrimmed(req.Title, card.Title)
	body := firstNonEmptyTrimmed(req.Body, card.Summary)
	if title == "" || body == "" {
		return nil, "", problem("Для harness_improvement (L1) укажите title и body")
	}
	var meta []string
	if cat := strings.TrimSpace(req.Category); cat != "" && !strings.Contains(body, cat) {
		meta = append(meta, "Категория трения: "+cat)
	}
	if target := strings.TrimSpace(req.Target); target != "" && !strings.Contains(body, target) {
		meta = append(meta, "Цель улучшения: "+target)
	}
	if len(req.FrictionIDs) > 0 {
		idParts := make([]string, 0, len(req.FrictionIDs))
		for _, id := range req.FrictionIDs {
			if id > 0 {
				idParts = append(idParts, "#"+strconv.FormatInt(id, 10))
			}
		}
		if len(idParts) > 0 {
			meta = append(meta, "Отчёты трения: "+strings.Join(idParts, ", "))
		}
	}
	if len(meta) > 0 {
		body = body + "\n\n" + strings.Join(meta, "\n")
	}
	body = ensureStandaloneProposalBody(title, body, "coordinator-friction")
	res, err := e.applyDeskCmd(ctx, q, Command{
		Action: "receive",
		Title:  clampRuneLen(title, 160),
		Body:   body,
		Rows:   req.Rows,
		Sender: "Вы",
	})
	if err != nil {
		return nil, "", err
	}
	if len(req.FrictionIDs) > 0 {
		cardID := card.ID
		rErr := q.FrictionMarkResolvedByCard(ctx, dbgen.FrictionMarkResolvedByCardParams{
			ResolvedCardID: &cardID,
			Ids:            req.FrictionIDs,
		})
		logNonFatalErrf(rErr, "chief.mark_friction_resolved(card=%d)", card.ID)
	}
	return nil, fmt.Sprintf("создано L1-предложение #%d по улучшению harness (требуется утверждение оператора)", res.Letter), nil
}

func (e *deskChiefEngine) loadFrictionContextForPacket(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefFrictionGroup {
	if q == nil {
		return nil
	}
	rows, err := q.FrictionListOpenForPacket(ctx, 64)
	if err != nil || len(rows) == 0 {
		return nil
	}
	return groupOpenFrictionForPacket(rows)
}

func groupOpenFrictionForPacket(rows []dbgen.AgentFrictionReport) []coordinator.ChiefFrictionGroup {
	type groupKey struct {
		category string
		skillSHA string
	}
	byKey := make(map[groupKey]*coordinator.ChiefFrictionGroup)
	for _, r := range rows {
		cat := strings.ToLower(strings.TrimSpace(r.Category))
		if cat == "" || cat == "none" {
			continue
		}
		sha := shortSkillSHA(r.SkillSha)
		k := groupKey{category: cat, skillSHA: sha}
		g, ok := byKey[k]
		if !ok {
			g = &coordinator.ChiefFrictionGroup{Category: cat, SkillSHA: sha}
			byKey[k] = g
		}
		g.TotalCount++
		if strings.EqualFold(r.Severity, "high") {
			g.HighCount++
		}
		switch r.CorroborationStatus {
		case FrictionCorroborated:
			g.CorroboratedCount++
		case FrictionContradicted:
			g.ContradictedCount++
		default:
			g.UncorroboratedCount++
		}
		if len(g.ReportIDs) < 8 {
			g.ReportIDs = append(g.ReportIDs, r.ID)
		}
		if tk := strings.TrimSpace(r.TaskKey); tk != "" && !slices.Contains(g.TaskKeys, tk) && len(g.TaskKeys) < 4 {
			g.TaskKeys = append(g.TaskKeys, tk)
		}
		if s := strings.TrimSpace(r.Summary); s != "" && !slices.Contains(g.SampleSummaries, s) && len(g.SampleSummaries) < 3 {
			g.SampleSummaries = append(g.SampleSummaries, s)
		}
		if s := strings.TrimSpace(r.Suggestion); s != "" && !slices.Contains(g.SampleSuggestions, s) && len(g.SampleSuggestions) < 2 {
			g.SampleSuggestions = append(g.SampleSuggestions, s)
		}
		if s := strings.TrimSpace(r.CommandHint); s != "" && !slices.Contains(g.CommandHints, s) && len(g.CommandHints) < 2 {
			g.CommandHints = append(g.CommandHints, s)
		}
	}
	out := make([]coordinator.ChiefFrictionGroup, 0, len(byKey))
	for _, g := range byKey {
		g.ActionRecommended = (g.TotalCount >= 2 || g.HighCount >= 1) && g.ContradictedCount < g.TotalCount
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b coordinator.ChiefFrictionGroup) int {
		if a.ActionRecommended != b.ActionRecommended {
			if a.ActionRecommended {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(b.HighCount, a.HighCount),
			cmp.Compare(b.CorroboratedCount, a.CorroboratedCount),
			cmp.Compare(b.TotalCount, a.TotalCount),
			cmp.Compare(a.Category, b.Category),
			cmp.Compare(a.SkillSHA, b.SkillSHA),
		)
	})
	return out
}

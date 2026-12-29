package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/pkg/pluginapi"
)

const (
	chatActionPrefixProposal    = "p:"
	chatCmdDecideProposal       = "decide_proposal"
	chatMaxPendingActionTargets = 5
)

// ChatProposalFacade is an optional extension of DeskChatFacade providing
// remote take/dismiss decisions on pending public proposal letters.
type ChatProposalFacade interface {
	DecideProposal(ctx context.Context, letterID, rev int64, action string) (string, error)
}

type chatPendingPartition struct {
	cards   []ChatActionCard
	a3      []ChatPendingItem
	a4      []ChatPendingItem
	a2      []ChatPendingItem
	props   []ChatPendingItem
	a1      []ChatPendingItem
	totalA1 int
	total   int
}

func (b *ChatBridge) handlePendingCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	cards, cErr := b.facade.ListPendingCards(ctx)
	items, iErr := b.facade.ListPending(ctx)
	cUnsup, iUnsup := errors.Is(cErr, ErrChatActionUnsupported), errors.Is(iErr, ErrChatActionUnsupported)
	if (cErr != nil && !cUnsup) || (iErr != nil && !iUnsup) {
		return cmp.Or(cErr, iErr)
	} else if cUnsup && iUnsup {
		return errors.New("список ожидающих решений недоступен")
	}
	part := partitionChatPending(cards, items, chatMaxPendingA1Items)
	qOpts := b.collectPendingQuestionOptions(ctx, part.a1)
	var btns [][]pluginapi.ChatButton
	if part.total > 0 && b.canRemoteDecide(pluginapi.ChatChannelScope(cmd.ChatType)) {
		var merges ChatMergeList
		if len(part.a4) > 0 {
			if list, err := b.facade.ListMerges(ctx); err == nil {
				merges = list
			}
		}
		btns = buildChatPendingButtons(ctx, b, part, merges)
	}
	chatSetMD(ctx, formatChatPendingPartitionMarkdown(part, qOpts, b.redactionMode), btns)
	return nil
}

// RenderChatPendingMarkdown formats the /pending queue including public cards,
// A3 blockers, A4 merges, A2 reviews, incoming public proposals, and A1 questions.
// Private cards and private pending items are dropped fail-closed.
func RenderChatPendingMarkdown(cards []ChatActionCard, items []ChatPendingItem, redaction pluginapi.NotifyRedactionMode) string {
	return formatChatPendingPartitionMarkdown(partitionChatPending(cards, items, chatMaxPendingA1Items), nil, redaction)
}

func partitionChatPending(cards []ChatActionCard, items []ChatPendingItem, maxA1 int) chatPendingPartition {
	maxA1 = cmp.Or(max(maxA1, 0), chatMaxPendingA1Items)
	var p chatPendingPartition
	for _, c := range cards {
		if c.ID > 0 && !chatIsConfidentialityPrivate(c.Confidentiality) {
			p.cards = append(p.cards, c)
		}
	}
	for _, it := range items {
		if chatIsConfidentialityPrivate(it.Confidentiality) {
			continue
		}
		if chatIsProposalPendingItem(it) {
			p.props = append(p.props, it)
			continue
		}
		switch cmp.Or(strings.ToUpper(strings.TrimSpace(it.GateLevel)), "A2") {
		case "A4":
			p.a4 = append(p.a4, it)
		case "A3":
			p.a3 = append(p.a3, it)
		case "A1":
			p.a1 = append(p.a1, it)
		default:
			p.a2 = append(p.a2, it)
		}
	}
	p.totalA1 = len(p.a1)
	slices.SortStableFunc(p.a1, func(a, b ChatPendingItem) int {
		return cmp.Compare(chatPendingItemLetterID(b), chatPendingItemLetterID(a))
	})
	p.a1 = p.a1[:min(len(p.a1), maxA1)]
	p.total = len(p.cards) + len(p.a3) + len(p.a4) + len(p.a2) + len(p.props) + p.totalA1
	return p
}

func chatIsProposalPendingItem(it ChatPendingItem) bool {
	return strings.EqualFold(strings.TrimSpace(it.Kind), "proposal") ||
		strings.EqualFold(strings.TrimSpace(it.GateLevel), "PROPOSAL")
}

func chatPendingItemLetterID(it ChatPendingItem) int64 {
	if id, err := strconv.ParseInt(strings.TrimSpace(it.QuestionID), 10, 64); err == nil && id > 0 {
		return id
	}
	if it.ReviewID > 0 {
		return it.ReviewID
	}
	return 0
}

func chatPendingItemReviewID(it ChatPendingItem) int64 {
	if it.ReviewID > 0 {
		return it.ReviewID
	}
	if id, err := strconv.ParseInt(strings.TrimSpace(it.QuestionID), 10, 64); err == nil && id > 0 {
		return id
	}
	return 0
}

func formatChatPendingPartitionMarkdown(p chatPendingPartition, questionOpts map[string][]string, redaction pluginapi.NotifyRedactionMode) string {
	if p.total == 0 {
		return "Очередь решений пуста."
	}
	sec := []string{fmt.Sprintf("**Ожидают решения (%d)**", p.total)}
	if len(p.cards) > 0 {
		lines := make([]string, 0, len(p.cards))
		for _, c := range p.cards {
			line := fmt.Sprintf("• **Карточка #%d**", c.ID)
			if ref := chatFormatTaskRef(c.TaskKey, c.Part); ref != "" {
				line += " · " + mdCode(ref)
			}
			if redaction != pluginapi.NotifyRedactionMetadataOnly {
				if t := chatSanitizeSingleLine(cmp.Or(c.Title, c.Summary), 120); t != "" {
					line += " — " + t
				}
			}
			lines = append(lines, line)
		}
		sec = append(sec, "**⚡ Карточки Координатора**\n"+strings.Join(lines, "\n"))
	}
	for _, g := range []struct {
		t string
		v []ChatPendingItem
	}{{"🚨 Блокеры (A3)", p.a3}, {"🔀 Слияния (A4)", p.a4}, {"📋 Приёмка (A2)", p.a2}} {
		if len(g.v) > 0 {
			sec = append(sec, formatChatPendingSectionMD(g.t, g.v, redaction))
		}
	}
	if len(p.props) > 0 {
		sec = append(sec, formatChatPendingProposalsMD(p.props, redaction))
	}
	if len(p.a1) > 0 {
		hdr := map[bool]string{
			true:  fmt.Sprintf("💬 Вопросы (A1, показаны %d из %d)", len(p.a1), p.totalA1),
			false: "💬 Вопросы (A1)",
		}[p.totalA1 > len(p.a1)]
		sec = append(sec, formatChatPendingQuestionsMD(hdr, p.a1, questionOpts, redaction), chatA1ReplyHint)
	}
	return strings.Join(sec, "\n\n")
}

func formatChatPendingQuestionsMD(title string, items []ChatPendingItem, questionOpts map[string][]string, redaction pluginapi.NotifyRedactionMode) string {
	lines := make([]string, 1, len(items)+1)
	lines[0] = "**" + title + "**"
	for _, it := range items {
		line := "• " + mdCode(cmp.Or(chatFormatTaskRef(it.TaskKey, it.Part), "Vernier"))
		qid := chatSanitizeSingleLine(it.QuestionID, 32)
		if it.ReviewID > 0 {
			line += fmt.Sprintf(" · review #%d", it.ReviewID)
		} else if qid != "" {
			line += " · #" + qid
		}
		if redaction != pluginapi.NotifyRedactionMetadataOnly {
			if t := chatSanitizeSingleLine(cmp.Or(it.Title, it.Summary), 120); t != "" {
				line += " — " + t
			}
		}
		lines = append(lines, line)
		if redaction != pluginapi.NotifyRedactionMetadataOnly && qid != "" {
			for i, opt := range questionOpts[qid] {
				if clean := chatSanitizeSingleLine(opt, chatMaxQuestionOptionRunes); clean != "" {
					lines = append(lines, fmt.Sprintf("  %d. %s", i+1, clean))
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

func formatChatPendingProposalsMD(items []ChatPendingItem, redaction pluginapi.NotifyRedactionMode) string {
	lines := make([]string, 1, len(items)+1)
	lines[0] = "**📥 Предложения**"
	for _, it := range items {
		id := chatPendingItemLetterID(it)
		line := "• "
		if id > 0 {
			line += fmt.Sprintf("**Предложение #%d**", id)
			if ref := chatFormatTaskRef(it.TaskKey, it.Part); ref != "" {
				line += " · " + mdCode(ref)
			}
		} else {
			line += mdCode(cmp.Or(chatFormatTaskRef(it.TaskKey, it.Part), "Предложение"))
		}
		if redaction != pluginapi.NotifyRedactionMetadataOnly {
			if t := chatSanitizeSingleLine(cmp.Or(it.Title, it.Summary), 120); t != "" {
				line += " — " + t
			}
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// BuildChatProposalButtons builds compact Take/Dismiss buttons (p:<id>:<rev>:take|dismiss)
// for a pending public proposal letter.
func BuildChatProposalButtons(letterID, rev int64) []pluginapi.ChatButton {
	if letterID <= 0 || rev <= 0 {
		return nil
	}
	take := fmt.Sprintf("%s%d:%d:take", chatActionPrefixProposal, letterID, rev)
	dis := fmt.Sprintf("%s%d:%d:dismiss", chatActionPrefixProposal, letterID, rev)
	if len(take) > pluginapi.DefaultMaxChatActionDataBytes || len(dis) > pluginapi.DefaultMaxChatActionDataBytes {
		return nil
	}
	return []pluginapi.ChatButton{
		chatBtn(fmt.Sprintf("📥 #%d В работу", letterID), take, pluginapi.ChatButtonStylePrimary),
		chatBtn(fmt.Sprintf("❌ #%d Откл.", letterID), dis, pluginapi.ChatButtonStyleDanger),
	}
}

func buildChatPendingButtons(ctx context.Context, b *ChatBridge, p chatPendingPartition, merges ChatMergeList) [][]pluginapi.ChatButton {
	var rows [][]pluginapi.ChatButton
	active := 0
	canAdd := func(addRows int) bool {
		return active < chatMaxPendingActionTargets && len(rows)+addRows <= pluginapi.MaxChatButtonRows
	}
	for _, c := range p.cards {
		if !canAdd(1) {
			break
		}
		if row := buildCompactCardPendingRow(c); len(row) > 0 {
			rows = append(rows, row)
			active++
		}
	}
	for _, list := range [][]ChatPendingItem{p.a3, p.a2} {
		for _, it := range list {
			if !canAdd(1) {
				break
			}
			if row := buildCompactReviewPendingRow(it); len(row) > 0 {
				rows = append(rows, row)
				active++
			}
		}
	}
	for _, it := range p.props {
		if !canAdd(1) {
			break
		}
		if row := BuildChatProposalButtons(chatPendingItemLetterID(it), it.Rev); len(row) > 0 {
			rows = append(rows, row)
			active++
		}
	}
	rows, active = appendPendingMergeButtons(rows, active, p.a4, merges)
	for _, it := range p.a1 {
		if !canAdd(1) {
			break
		}
		qRows := b.buildCompactQuestionPendingRows(ctx, it, pluginapi.MaxChatButtonRows-len(rows))
		if len(qRows) > 0 {
			rows = append(rows, qRows...)
			active++
		}
	}
	return rows
}

func buildCompactCardPendingRow(c ChatActionCard) []pluginapi.ChatButton {
	if c.ID <= 0 {
		return nil
	}
	app := fmt.Sprintf("%s%d:approve", chatActionPrefixCard, c.ID)
	dis := fmt.Sprintf("%s%d:dismiss", chatActionPrefixCard, c.ID)
	if len(app) > pluginapi.DefaultMaxChatActionDataBytes || len(dis) > pluginapi.DefaultMaxChatActionDataBytes {
		return nil
	}
	ref := fmt.Sprintf("⚡ #%d", c.ID)
	if tk := chatSanitizeSingleLine(c.TaskKey, 14); tk != "" {
		ref += " " + tk
	}
	return []pluginapi.ChatButton{
		chatBtn(ref+" Принять", app, pluginapi.ChatButtonStylePrimary),
		chatBtn(fmt.Sprintf("❌ #%d", c.ID), dis, pluginapi.ChatButtonStyleDanger),
	}
}

func buildCompactReviewPendingRow(it ChatPendingItem) []pluginapi.ChatButton {
	rid := chatPendingItemReviewID(it)
	if rid <= 0 || it.Rev <= 0 {
		return nil
	}
	app := fmt.Sprintf("%s%d:%d:%s", chatActionPrefixDecision, rid, it.Rev, pluginapi.ChatDecisionApprove)
	ret := fmt.Sprintf("%s%d:%d:%s", chatActionPrefixDecision, rid, it.Rev, pluginapi.ChatDecisionReturn)
	if len(app) > pluginapi.DefaultMaxChatActionDataBytes || len(ret) > pluginapi.DefaultMaxChatActionDataBytes {
		return nil
	}
	icon := map[bool]string{true: "🚨", false: "✅"}[strings.EqualFold(strings.TrimSpace(it.GateLevel), "A3")]
	lbl := fmt.Sprintf("%s #%d", icon, rid)
	if ref := chatSanitizeSingleLine(chatFormatTaskRef(it.TaskKey, it.Part), 16); ref != "" {
		lbl = fmt.Sprintf("%s %s (#%d)", icon, ref, rid)
	}
	return []pluginapi.ChatButton{
		chatBtn(lbl+" Принять", app, pluginapi.ChatButtonStylePrimary),
		chatBtn(fmt.Sprintf("↩️ #%d", rid), ret, pluginapi.ChatButtonStyleDanger),
	}
}

func appendPendingMergeButtons(rows [][]pluginapi.ChatButton, active int, a4 []ChatPendingItem, merges ChatMergeList) ([][]pluginapi.ChatButton, int) {
	if active >= chatMaxPendingActionTargets || len(rows) >= pluginapi.MaxChatButtonRows {
		return rows, active
	}
	ready := merges.Ready
	defaultRev := merges.Rev
	if len(ready) == 0 && len(a4) > 0 {
		for _, it := range a4 {
			if key, ok := chatNormalizeTaskKey(it.TaskKey); ok {
				ready = append(ready, ChatMergeItem{TaskKey: key, Rev: it.Rev, CanMerge: true})
				defaultRev = cmp.Or(defaultRev, it.Rev)
			}
		}
	}
	if len(ready) == 0 {
		return rows, active
	}
	// Preserve classic BuildChatMergeButtons layout when A4 merges are the only actions on /pending.
	if len(rows) == 0 {
		rem := min(chatMaxPendingActionTargets-active, pluginapi.MaxChatButtonRows-1)
		capped := ready[:min(len(ready), max(rem, 1))]
		mRows := BuildChatMergeButtons(capped, defaultRev)
		if len(mRows) > 1 {
			active += len(mRows) - 1
		}
		return mRows, active
	}
	seen, added := map[string]struct{}{}, 0
	reserveBatch := len(ready) > 1
	for _, it := range ready {
		key, ok := chatNormalizeTaskKey(it.TaskKey)
		limitRows := pluginapi.MaxChatButtonRows
		if reserveBatch && added >= 1 {
			limitRows--
		}
		if !it.CanMerge || !ok || active >= chatMaxPendingActionTargets || len(rows) >= limitRows {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		data := chatActionPrefixMerge + key
		if effRev := cmp.Or(it.Rev, defaultRev); effRev > 0 {
			if cand := data + ":" + strconv.FormatInt(effRev, 10); len(cand) <= pluginapi.DefaultMaxChatActionDataBytes {
				data = cand
			}
		}
		if len(data) <= pluginapi.DefaultMaxChatActionDataBytes {
			rows = append(rows, []pluginapi.ChatButton{chatBtn("🔀 Слить "+key, data, pluginapi.ChatButtonStylePrimary)})
			active++
			added++
		}
	}
	if added > 1 && len(rows) < pluginapi.MaxChatButtonRows {
		rows = append(rows, []pluginapi.ChatButton{chatBtn(fmt.Sprintf("🔀 Слить все (%d)", added), chatActionPrefixMerge+"all", pluginapi.ChatButtonStylePrimary)})
	}
	return rows, active
}

func (b *ChatBridge) collectPendingQuestionOptions(ctx context.Context, items []ChatPendingItem) map[string][]string {
	if b == nil || b.redactionMode == pluginapi.NotifyRedactionMetadataOnly || len(items) == 0 {
		return nil
	}
	out := make(map[string][]string, len(items))
	for _, it := range items {
		if opts := b.resolvePendingQuestionOptions(ctx, it.QuestionID); len(opts) > 0 {
			out[strings.TrimSpace(it.QuestionID)] = opts
		}
	}
	return out
}

func (b *ChatBridge) resolvePendingQuestionOptions(ctx context.Context, rawQID string) []string {
	qid := strings.TrimSpace(rawQID)
	if b == nil || b.redactionMode == pluginapi.NotifyRedactionMetadataOnly || !chatNumericIDRe.MatchString(qid) {
		return nil
	}
	b.mu.Lock()
	opts := slices.Clone(b.questionOpts[qid])
	b.mu.Unlock()
	if len(opts) == 0 && b.facade != nil {
		if raw, err := b.facade.GetQuestionOptions(ctx, qid); err == nil {
			opts, _ = chatSanitizeQuestionOptions(raw, 0)
			if len(opts) > 0 {
				b.cacheSanitizedQuestionOptions(qid, opts)
			}
		}
	}
	return opts
}

func (b *ChatBridge) buildCompactQuestionPendingRows(ctx context.Context, it ChatPendingItem, maxRows int) [][]pluginapi.ChatButton {
	qid := strings.TrimSpace(it.QuestionID)
	if maxRows <= 0 {
		return nil
	}
	opts := b.resolvePendingQuestionOptions(ctx, qid)
	if len(opts) == 0 {
		return nil
	}
	btns := make([]pluginapi.ChatButton, 0, min(len(opts), 4))
	for i, opt := range opts[:min(len(opts), 4)] {
		data := fmt.Sprintf("%s%s:%d", chatActionPrefixQuestion, qid, i+1)
		if len(data) > pluginapi.DefaultMaxChatActionDataBytes {
			continue
		}
		lbl := fmt.Sprintf("💬 #%s %d. %s", qid, i+1, chatSanitizeSingleLine(opt, 18))
		btns = append(btns, chatBtn(lbl, data, pluginapi.ChatButtonStyleSecondary))
	}
	if len(btns) == 0 {
		return nil
	}
	if len(btns) <= 2 || maxRows == 1 {
		return [][]pluginapi.ChatButton{btns[:min(len(btns), pluginapi.MaxChatButtonsPerRow)]}
	}
	return [][]pluginapi.ChatButton{btns[:2], btns[2:]}
}

func (b *ChatBridge) cacheSanitizedQuestionOptions(qid string, opts []string) {
	if b == nil || len(opts) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.questionOpts[qid]; !exists {
		if len(b.questionOrder) >= chatMaxQuestionOptsCache {
			delete(b.questionOpts, b.questionOrder[0])
			b.questionOrder = b.questionOrder[1:]
		}
		b.questionOrder = append(b.questionOrder, qid)
	}
	b.questionOpts[qid] = slices.Clone(opts)
}

func (b *ChatBridge) handleDecideProposalCommand(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return "", err
	}
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	letterID, rev, act, err := chatParseProposalAction(ev, cmd)
	if err != nil {
		return "", err
	}
	propFacade, ok := b.facade.(ChatProposalFacade)
	if !ok {
		return "", ErrChatActionUnsupported
	}
	reply, err := propFacade.DecideProposal(ctx, letterID, rev, act)
	if err != nil {
		return "", err
	}
	return cmp.Or(strings.TrimSpace(reply), map[bool]string{
		true:  fmt.Sprintf("✅ Предложение #%d принято в работу.", letterID),
		false: fmt.Sprintf("❌ Предложение #%d отклонено.", letterID),
	}[act == "take"]), nil
}

func chatParseProposalAction(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (int64, int64, string, error) {
	if rest, ok := strings.CutPrefix(strings.TrimSpace(ev.ActionData), chatActionPrefixProposal); ok {
		if parts := strings.Split(rest, ":"); len(parts) == 3 {
			lid, lErr := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
			rev, rErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
			act := strings.ToLower(strings.TrimSpace(parts[2]))
			if lErr == nil && rErr == nil && lid > 0 && rev > 0 && (act == "take" || act == "dismiss") {
				return lid, rev, act, nil
			}
		}
	}
	lid := cmd.ReviewID
	if parsed, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(cmp.Or(ev.ReviewID, ev.QuestionID)), chatActionPrefixProposal), 10, 64); err == nil && parsed > 0 {
		lid = parsed
	}
	rev := cmp.Or(ev.Rev, cmd.Rev)
	act := strings.ToLower(strings.TrimSpace(cmp.Or(ev.Decision, cmd.Text)))
	if lid <= 0 || rev <= 0 || (act != "take" && act != "dismiss") {
		return 0, 0, "", errors.New("chat bridge: decide_proposal requires positive letter_id, rev, and take|dismiss")
	}
	return lid, rev, act, nil
}

func chatProposalDecisionKey(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) string {
	if cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == chatCmdDecideProposal {
		if lid, _, _, err := chatParseProposalAction(ev, cmd); err == nil && lid > 0 {
			return fmt.Sprintf("%s%d", chatActionPrefixProposal, lid)
		}
	}
	return ""
}

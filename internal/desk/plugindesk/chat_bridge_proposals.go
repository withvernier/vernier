package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"vernier/pkg/pluginapi"
)

const (
	chatProposalActionTake    = "take"
	chatProposalActionDismiss = "dismiss"
)

// DecideProposal is the default unsupported stub on UnimplementedDeskChatFacade.
func (UnimplementedDeskChatFacade) DecideProposal(context.Context, int64, int64, string) (string, error) {
	return "", ErrChatActionUnsupported
}

func (b *ChatBridge) handleDecideProposal(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return "", err
	}
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	letterID, rev, act, err := parseChatProposalAction(ev, cmd)
	if err != nil {
		return "", err
	}
	reply, err := b.facade.DecideProposal(ctx, letterID, rev, act)
	if err != nil {
		return "", err
	}
	return cmp.Or(strings.TrimSpace(reply), formatChatProposalDefaultReply(letterID, act)), nil
}

func formatChatProposalDefaultReply(letterID int64, action string) string {
	if action == chatProposalActionTake {
		return fmt.Sprintf("✅ Предложение #%d принято в работу.", letterID)
	}
	return fmt.Sprintf("❌ Предложение #%d отклонено.", letterID)
}

func parseChatProposalAction(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (int64, int64, string, error) {
	if rawAction := strings.TrimSpace(ev.ActionData); rawAction != "" {
		return parseChatProposalCallbackData(rawAction)
	}
	lid := cmd.ReviewID
	if rawID := strings.TrimSpace(cmp.Or(ev.ReviewID, ev.QuestionID)); rawID != "" {
		if parsed, err := strconv.ParseInt(strings.TrimPrefix(rawID, chatActionPrefixProposal), 10, 64); err == nil && parsed > 0 {
			lid = parsed
		}
	}
	rev := cmp.Or(ev.Rev, cmd.Rev)
	act := strings.ToLower(strings.TrimSpace(cmp.Or(ev.Decision, cmd.Text)))
	if lid <= 0 || rev <= 0 || !isValidChatProposalAction(act) {
		return 0, 0, "", errors.New("chat bridge: decide_proposal requires positive letter_id, rev, and take|dismiss")
	}
	return lid, rev, act, nil
}

func parseChatProposalCallbackData(raw string) (int64, int64, string, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(raw), chatActionPrefixProposal)
	if !ok {
		return 0, 0, "", errors.New("chat bridge: invalid proposal callback payload")
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return 0, 0, "", errors.New("chat bridge: invalid proposal callback payload")
	}
	lid, lErr := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	rev, rErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	act := strings.ToLower(strings.TrimSpace(parts[2]))
	if lErr != nil || rErr != nil || lid <= 0 || rev <= 0 || !isValidChatProposalAction(act) {
		return 0, 0, "", errors.New("chat bridge: decide_proposal requires positive letter_id, rev, and take|dismiss")
	}
	return lid, rev, act, nil
}

func isValidChatProposalAction(action string) bool {
	return action == chatProposalActionTake || action == chatProposalActionDismiss
}

func proposalDecisionKey(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) string {
	if cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == chatCmdDecideProposal {
		if lid, _, _, err := parseChatProposalAction(ev, cmd); err == nil && lid > 0 {
			return fmt.Sprintf("%s%d", chatActionPrefixProposal, lid)
		}
	}
	return ""
}

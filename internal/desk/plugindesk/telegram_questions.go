package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramAnswerQuestionCmd      = "answer_question"
	telegramQuestionCallbackKind   = "question_callback"
	telegramQuestionCallbackPrefix = "q:"
	questionRecommendedAttrKey     = "recommended_idx"
	maxQuestionNotifyOptions       = 8
	maxQuestionOptionRunes         = 120
	maxQuestionOptionsCache        = 512
)

var questionIDNumericRe = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

// TelegramQuestionDeskActions is an optional extension of TelegramDeskActions
// allowing TelegramBridge to resolve question options from Desk storage when
// they are not present in the in-memory notification cache (e.g. after restart).
type TelegramQuestionDeskActions interface {
	GetQuestionOptions(ctx context.Context, questionID string) ([]string, error)
}

type questionOptionsCache struct {
	mu    sync.Mutex
	limit int
	items map[string][]string
	order []string
}

func newQuestionOptionsCache(limit int) *questionOptionsCache {
	if limit <= 0 {
		limit = maxQuestionOptionsCache
	}
	return &questionOptionsCache{
		limit: limit,
		items: make(map[string][]string),
	}
}

func (c *questionOptionsCache) set(questionID string, options []string) {
	if c == nil || questionID == "" || len(options) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[questionID]; !exists {
		if len(c.order) >= c.limit {
			delete(c.items, c.order[0])
			c.order = c.order[1:]
		}
		c.order = append(c.order, questionID)
	}
	c.items[questionID] = slices.Clone(options)
}

func (c *questionOptionsCache) get(questionID string) ([]string, bool) {
	if c == nil || questionID == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	opts, ok := c.items[questionID]
	if !ok {
		return nil, false
	}
	return slices.Clone(opts), true
}

func (c *questionOptionsCache) delete(questionID string) {
	if c == nil || questionID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[questionID]; !exists {
		return
	}
	delete(c.items, questionID)
	c.order = slices.DeleteFunc(c.order, func(id string) bool { return id == questionID })
}

// sanitizeQuestionOptions cleans up to maxQuestionNotifyOptions single-line options
// and remaps the 1-based recommended index (0 means no recommendation).
func sanitizeQuestionOptions(raw []string, recommended int) ([]string, int) {
	if len(raw) == 0 {
		return nil, 0
	}
	opts := make([]string, 0, min(len(raw), maxQuestionNotifyOptions))
	mappedRec := 0
	for i, item := range raw {
		if len(opts) >= maxQuestionNotifyOptions {
			break
		}
		clean := sanitizeDeskSingleLine(item, maxQuestionOptionRunes)
		if clean == "" {
			continue
		}
		opts = append(opts, clean)
		if recommended == i+1 {
			mappedRec = len(opts)
		}
	}
	if len(opts) == 0 {
		return nil, 0
	}
	return opts, mappedRec
}

func attachQuestionOptionsAttrs(attrs map[string]string, rawOptions []string, recommended int) {
	if attrs == nil {
		return
	}
	opts, rec := sanitizeQuestionOptions(rawOptions, recommended)
	for i, opt := range opts {
		attrs[fmt.Sprintf("option_%d", i+1)] = opt
	}
	if rec > 0 {
		attrs[questionRecommendedAttrKey] = strconv.Itoa(rec)
	}
}

func extractQuestionOptionsFromAttributes(attrs map[string]string) ([]string, int) {
	if len(attrs) == 0 {
		return nil, 0
	}
	var opts []string
	for i := 1; i <= maxQuestionNotifyOptions; i++ {
		val := sanitizeDeskSingleLine(attrs[fmt.Sprintf("option_%d", i)], maxQuestionOptionRunes)
		if val == "" {
			continue
		}
		opts = append(opts, val)
	}
	if len(opts) == 0 {
		return nil, 0
	}
	rec, err := strconv.Atoi(strings.TrimSpace(attrs[questionRecommendedAttrKey]))
	if err != nil || rec < 1 || rec > len(opts) {
		rec = 0
	}
	return opts, rec
}

func isQuestionCallbackData(raw string) bool {
	_, _, ok := parseQuestionCallback(raw)
	return ok
}

// parseQuestionCallback parses callback data of the form q:<question_id>:<idx>,
// where question_id is a positive integer and idx is a 1-based option index (1..8).
func parseQuestionCallback(raw string) (string, int, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, telegramQuestionCallbackPrefix) {
		return "", 0, false
	}
	parts := strings.Split(strings.TrimPrefix(trimmed, telegramQuestionCallbackPrefix), ":")
	if len(parts) != 2 || !questionIDNumericRe.MatchString(parts[0]) {
		return "", 0, false
	}
	idx, err := strconv.Atoi(parts[1])
	if err != nil || idx < 1 || idx > maxQuestionNotifyOptions {
		return "", 0, false
	}
	return parts[0], idx, true
}

func isQuestionCallbackEvent(ev TelegramInboundEvent) bool {
	if strings.EqualFold(strings.TrimSpace(ev.Kind), telegramQuestionCallbackKind) ||
		strings.EqualFold(strings.TrimSpace(ev.Command), telegramAnswerQuestionCmd) {
		return true
	}
	return isQuestionCallbackData(ev.Action) || isQuestionCallbackData(ev.Text)
}

func questionCallbackDecisionKey(ev TelegramInboundEvent) string {
	if !isQuestionCallbackEvent(ev) {
		return ""
	}
	if qid, _, ok := parseQuestionCallback(ev.Action); ok {
		return telegramQuestionCallbackPrefix + qid
	}
	if qid, _, ok := parseQuestionCallback(ev.Text); ok {
		return telegramQuestionCallbackPrefix + qid
	}
	if qid := strings.TrimSpace(ev.QuestionID); questionIDNumericRe.MatchString(qid) {
		return telegramQuestionCallbackPrefix + qid
	}
	return ""
}

func (b *TelegramBridge) cacheQuestionOptionsFromEvent(ev pluginapi.NotifyEvent) {
	if b == nil || b.questionOpts == nil || b.redactionMode == pluginapi.NotifyRedactionMetadataOnly {
		return
	}
	qid := strings.TrimSpace(ev.Attributes["question_id"])
	if !questionIDNumericRe.MatchString(qid) {
		return
	}
	opts, _ := extractQuestionOptionsFromAttributes(ev.Attributes)
	if len(opts) > 0 {
		b.questionOpts.set(qid, opts)
	}
}

func (b *TelegramBridge) lookupQuestionOptions(ctx context.Context, questionID string) ([]string, bool, error) {
	if b.questionOpts != nil {
		if opts, ok := b.questionOpts.get(questionID); ok {
			return opts, true, nil
		}
	}
	if provider, ok := b.actions.(TelegramQuestionDeskActions); ok {
		opts, err := provider.GetQuestionOptions(ctx, questionID)
		if err != nil {
			return nil, false, err
		}
		clean, _ := sanitizeQuestionOptions(opts, 0)
		if len(clean) > 0 {
			return clean, true, nil
		}
	}
	return nil, false, nil
}

func (b *TelegramBridge) handleAnswerQuestionCallback(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	chatType := strings.ToLower(strings.TrimSpace(cmd.ChatType))
	if !b.policy.AllowRemoteDecisions || len(b.policy.AllowedUsers) != 1 || chatType != "private" {
		return "", fmt.Errorf("%w: question option callbacks require allow_remote_decisions=true, single allowed user, and private chat", plugins.ErrIngressDecisionForbidden)
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	questionID, idx, err := extractQuestionCallbackTarget(ev, cmd)
	if err != nil {
		return "", err
	}
	answer, err := b.resolveQuestionOptionAnswer(ctx, questionID, idx, ev.Text)
	if err != nil {
		return "", err
	}
	taskKey := strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey))
	reply, err := b.actions.AnswerQuestion(ctx, taskKey, questionID, answer)
	if err != nil {
		return "", err
	}
	if b.questionOpts != nil {
		b.questionOpts.delete(questionID)
	}
	if text := strings.TrimSpace(reply); text != "" {
		return text, nil
	}
	return fmt.Sprintf("✅ Ответ на вопрос #%s записан: %s", questionID, answer), nil
}

func extractQuestionCallbackTarget(ev TelegramInboundEvent, cmd pluginapi.IngressCommand) (string, int, error) {
	explicitQID := strings.TrimSpace(cmp.Or(ev.QuestionID, cmd.QuestionID))
	for _, raw := range []string{ev.Action, ev.Text, cmd.Text} {
		if qid, idx, ok := parseQuestionCallback(raw); ok {
			if explicitQID != "" && explicitQID != qid {
				return "", 0, errors.New("telegram bridge: mismatched question_id in callback payload")
			}
			return qid, idx, nil
		}
	}
	if questionIDNumericRe.MatchString(explicitQID) {
		if idx, err := strconv.Atoi(strings.TrimSpace(ev.Action)); err == nil && idx >= 1 && idx <= maxQuestionNotifyOptions {
			return explicitQID, idx, nil
		}
	}
	return "", 0, errors.New("telegram bridge: invalid question option callback payload")
}

func (b *TelegramBridge) resolveQuestionOptionAnswer(ctx context.Context, questionID string, idx int, fallbackText string) (string, error) {
	opts, found, err := b.lookupQuestionOptions(ctx, questionID)
	if err != nil {
		return "", err
	}
	if found {
		if idx < 1 || idx > len(opts) {
			return "", fmt.Errorf("telegram bridge: option index %d out of range for question #%s", idx, questionID)
		}
		return opts[idx-1], nil
	}
	cleanFallback := sanitizeDeskSingleLine(fallbackText, maxQuestionOptionRunes)
	if cleanFallback != "" && !isQuestionCallbackData(cleanFallback) && cleanFallback != strconv.Itoa(idx) {
		return cleanFallback, nil
	}
	return "", fmt.Errorf("telegram bridge: option #%d for question #%s not found", idx, questionID)
}

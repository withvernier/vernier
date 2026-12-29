package telegram

import "strings"

const maxReplyQuoteRunes = 240

// enrichPrivateReplyContext builds a compact quote header and extracts TaskKey
// for non-question swipe-replies in private chats so the coordinator chat
// receives the quoted message context and task correlation.
func (r *InboundRouter) enrichPrivateReplyContext(replyTo *Message, userText string) (string, string) {
	if replyTo == nil {
		return userText, ""
	}
	var (
		entry  CorrelationEntry
		inCorr bool
	)
	if r != nil && replyTo.MessageID > 0 {
		r.mu.Lock()
		entry, inCorr = r.corrMap[replyTo.MessageID]
		r.mu.Unlock()
	}

	rawQuote := replyTo.Text
	if strings.TrimSpace(rawQuote) == "" {
		rawQuote = replyTo.Caption
	}
	quote := sanitizeSingleLine(rawQuote)

	taskKey := strings.ToUpper(sanitizeSingleLine(entry.TaskKey))
	if taskKey == "" && quote != "" {
		taskRe := fallbackTaskRe
		if r != nil && r.fallbackTaskRe != nil {
			taskRe = r.fallbackTaskRe
		}
		if m := taskRe.FindStringSubmatch(quote); len(m) == 2 {
			taskKey = strings.ToUpper(m[1])
		}
	}

	isBotReply := replyTo.From != nil && replyTo.From.IsBot
	if !inCorr && taskKey == "" && !isBotReply {
		return userText, ""
	}
	if quote == "" {
		return userText, taskKey
	}
	return formatReplyQuoteContext(quote, taskKey, userText), taskKey
}

func formatReplyQuoteContext(quote, taskKey, userText string) string {
	cleanQuote := clampReplyQuote(sanitizeSingleLine(quote), maxReplyQuoteRunes)
	if cleanQuote == "" {
		return userText
	}
	header := "[Ответ на сообщение"
	if cleanKey := strings.ToUpper(sanitizeSingleLine(taskKey)); cleanKey != "" {
		header += " (" + cleanKey + ")"
	}
	header += ": " + cleanQuote + "]"
	return clampRunes(header+"\n"+userText, maxInboundTextRunes)
}

func clampReplyQuote(quote string, limit int) string {
	runes := []rune(strings.TrimSpace(quote))
	if limit <= 0 || len(runes) <= limit {
		return string(runes)
	}
	if limit == 1 {
		return "…"
	}
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

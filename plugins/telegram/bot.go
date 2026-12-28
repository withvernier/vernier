// Package telegram implements the official out-of-process Vernier Telegram
// plugin (Long Polling, outbound notifications, replies, and opt-in inline decisions).
package telegram

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

const (
	DefaultAPIBaseURL         = "https://api.telegram.org"
	RedactionSummary          = "summary"
	RedactionMetadataOnly     = "metadata_only"
	CallbackPrefix            = "vrn:d:"
	ProposalCallbackPrefix    = "p:"
	DefaultRequestTimeout     = 15 * time.Second
	DefaultPollTimeoutSeconds = 25

	maxTelegramResponseBytes = 256 << 10
	maxResponseHeaderBytes   = 32 << 10
	maxSecretsFDBytes        = 64 << 10
	maxMessageRunes          = 3500
	maxCallbackDataBytes     = 64

	defaultMaxRetries   = 3
	defaultBaseBackoff  = 100 * time.Millisecond
	maxExponentialDelay = 5 * time.Second
	maxRetryAfterDelay  = 30 * time.Second
)

var (
	botTokenRe      = regexp.MustCompile(`^[0-9]{4,20}:[A-Za-z0-9_-]{20,200}$`)
	botPathSecretRe = regexp.MustCompile(`bot[^/\s?&#"']+`)
	reviewIDRe      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
)

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// ReadSecretsFD3 reads one-shot JSON secrets from fd:3 when VRN_SECRETS_FD=3.
func ReadSecretsFD3() (map[string]string, error) {
	if strings.TrimSpace(os.Getenv("VRN_SECRETS_FD")) != "3" {
		return nil, nil
	}
	f := os.NewFile(3, "vrn-secrets-fd3")
	if f == nil {
		return nil, errors.New("secrets fd:3 is unavailable")
	}
	defer f.Close()
	return ReadSecretsFromReader(f)
}

// ReadSecretsFromReader parses a bounded JSON map[string]string secrets payload.
func ReadSecretsFromReader(r io.Reader) (map[string]string, error) {
	if r == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(r, maxSecretsFDBytes+1))
	if err != nil || len(data) > maxSecretsFDBytes {
		return nil, errors.New("failed to read bounded secrets stream")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var secrets map[string]string
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&secrets); err != nil {
		return nil, errors.New("invalid secrets JSON payload")
	}
	return secrets, nil
}

type (
	// APIError represents a token-scrubbed Telegram Bot API failure.
	APIError struct {
		StatusCode int
		Retryable  bool
		RetryAfter time.Duration
		Message    string
	}
	BotUser struct {
		ID        int64  `json:"id"`
		IsBot     bool   `json:"is_bot,omitempty"`
		FirstName string `json:"first_name,omitempty"`
		Username  string `json:"username,omitempty"`
	}
	Chat struct {
		ID       int64  `json:"id"`
		Type     string `json:"type"`
		Title    string `json:"title,omitempty"`
		Username string `json:"username,omitempty"`
	}
	Message struct {
		MessageID      int64           `json:"message_id"`
		From           *BotUser        `json:"from,omitempty"`
		Chat           Chat            `json:"chat"`
		Date           int64           `json:"date,omitempty"`
		Text           string          `json:"text,omitempty"`
		Caption        string          `json:"caption,omitempty"`
		ReplyToMessage *Message        `json:"reply_to_message,omitempty"`
		Photo          json.RawMessage `json:"photo,omitempty"`
		Document       json.RawMessage `json:"document,omitempty"`
		Voice          json.RawMessage `json:"voice,omitempty"`
		Audio          json.RawMessage `json:"audio,omitempty"`
		Video          json.RawMessage `json:"video,omitempty"`
		VideoNote      json.RawMessage `json:"video_note,omitempty"`
		Sticker        json.RawMessage `json:"sticker,omitempty"`
		Animation      json.RawMessage `json:"animation,omitempty"`
	}
	CallbackQuery struct {
		ID      string   `json:"id"`
		From    BotUser  `json:"from"`
		Message *Message `json:"message,omitempty"`
		Data    string   `json:"data,omitempty"`
	}
	TelegramUpdate struct {
		UpdateID      int64          `json:"update_id"`
		Message       *Message       `json:"message,omitempty"`
		CallbackQuery *CallbackQuery `json:"callback_query,omitempty"`
	}
	InlineKeyboardButton struct {
		Text         string `json:"text"`
		CallbackData string `json:"callback_data,omitempty"`
		URL          string `json:"url,omitempty"`
	}
	InlineKeyboardMarkup struct {
		InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
	}
	SendMessageParams struct {
		ChatID                string
		Text                  string
		ParseMode             string
		ReplyToMessageID      int64
		ReplyMarkup           *InlineKeyboardMarkup
		DisableWebPagePreview bool
	}
	NotifyEvent struct {
		EventType   string   `json:"event_type"`
		TaskKey     string   `json:"task_key,omitempty"`
		GateLevel   string   `json:"gate_level,omitempty"`
		Title       string   `json:"title,omitempty"`
		Summary     string   `json:"summary,omitempty"`
		Options     []string `json:"options,omitempty"`
		Recommended int      `json:"recommended,omitempty"`
		DeepLinkURI string   `json:"deep_link_uri,omitempty"`
		ReviewID    string   `json:"review_id,omitempty"`
		LetterID    string   `json:"letter_id,omitempty"`
		Rev         int64    `json:"rev,omitempty"`
		QuestionID  string   `json:"question_id,omitempty"`
		ChatType    string   `json:"chat_type,omitempty"`
	}
	// BotClient is a pinned HTTPS Telegram Bot API client.
	BotClient struct {
		baseURL, token string
		timeout        time.Duration
		http           *http.Client
		maxRetries     int
		baseBackoff    time.Duration
		sleepFn        func(context.Context, time.Duration) error
	}
)

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// NewBotClient constructs a BotClient strictly pinned to https://api.telegram.org.
func NewBotClient(token string, requestTimeout time.Duration) (*BotClient, error) {
	return newBotClientWithBaseURL(DefaultAPIBaseURL, token, requestTimeout)
}

func newBotClientWithBaseURL(baseURL, token string, requestTimeout time.Duration) (*BotClient, error) {
	tok := strings.TrimSpace(token)
	if !botTokenRe.MatchString(tok) {
		return nil, errors.New("telegram: invalid bot_token format")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("telegram: invalid API base URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil, errors.New("telegram: API base URL must use HTTPS")
	}
	if requestTimeout <= 0 {
		requestTimeout = DefaultRequestTimeout
	}
	return &BotClient{
		baseURL: base, token: tok, timeout: requestTimeout, maxRetries: defaultMaxRetries, baseBackoff: defaultBaseBackoff,
		http: &http.Client{
			Transport:     &http.Transport{MaxResponseHeaderBytes: maxResponseHeaderBytes, IdleConnTimeout: 30 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (c *BotClient) CloseIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

func (c *BotClient) GetMe(ctx context.Context) (BotUser, error) {
	var user BotUser
	return user, c.callJSON(ctx, "getMe", nil, &user, c.timeout)
}

func (c *BotClient) SendMessage(ctx context.Context, p SendMessageParams) (int64, error) {
	chatID := strings.TrimSpace(p.ChatID)
	parseMode, ok := normalizeParseMode(p.ParseMode)
	if !ok {
		return 0, &APIError{Message: "telegram: unsupported parse_mode"}
	}
	var chunks []string
	if parseMode == ParseModeHTML {
		chunks = SplitHTMLMessageChunks(p.Text, maxMessageRunes)
	} else {
		chunks = SplitMessageChunks(p.Text, maxMessageRunes)
	}
	if chatID == "" || len(chunks) == 0 {
		return 0, &APIError{Message: "telegram: chat_id and text are required"}
	}
	var lastMsgID int64
	for i, chunk := range chunks {
		replyTo := int64(0)
		if i == 0 {
			replyTo = p.ReplyToMessageID
		}
		var markup *InlineKeyboardMarkup
		if i == len(chunks)-1 {
			markup = p.ReplyMarkup
		}
		msgID, err := c.sendMessageChunk(ctx, chatID, chunk, parseMode, replyTo, markup, p.DisableWebPagePreview)
		if err != nil {
			return lastMsgID, err
		}
		lastMsgID = msgID
	}
	return lastMsgID, nil
}

func (c *BotClient) AnswerCallbackQuery(ctx context.Context, callbackID, text string) error {
	cbID := strings.TrimSpace(callbackID)
	if cbID == "" {
		return &APIError{Message: "telegram: callback_query_id is required"}
	}
	payload := map[string]any{"callback_query_id": cbID}
	if clean := clampRunes(sanitizeSingleLine(text), 180); clean != "" {
		payload["text"] = clean
	}
	return c.callJSON(ctx, "answerCallbackQuery", payload, nil, c.timeout)
}

func (c *BotClient) ClearReplyMarkup(ctx context.Context, chatID string, messageID int64) error {
	cid := strings.TrimSpace(chatID)
	if cid == "" || messageID <= 0 {
		return &APIError{Message: "telegram: valid chat_id and message_id are required"}
	}
	return c.callJSON(ctx, "editMessageReplyMarkup", map[string]any{"chat_id": cid, "message_id": messageID, "reply_markup": InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{}}}, nil, c.timeout)
}

func (c *BotClient) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]TelegramUpdate, error) {
	timeoutSec = max(0, min(50, timeoutSec))
	payload := map[string]any{"timeout": timeoutSec, "allowed_updates": []string{"message", "callback_query"}}
	if offset > 0 {
		payload["offset"] = offset
	}
	var updates []TelegramUpdate
	return updates, c.callJSON(ctx, "getUpdates", payload, &updates, time.Duration(timeoutSec)*time.Second+c.timeout)
}

func (c *BotClient) callJSON(ctx context.Context, method string, body, dst any, timeout time.Duration) error {
	if c == nil || c.http == nil {
		return &APIError{Message: "telegram: client not initialized"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var rawBody []byte
	if body != nil {
		var err error
		if rawBody, err = json.Marshal(body); err != nil {
			return &APIError{Message: "telegram: failed to encode request payload"}
		}
	}
	retries := max(c.maxRetries, 0)
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		err := c.doJSONOnce(ctx, method, rawBody, dst, timeout)
		if err == nil {
			return nil
		}
		lastErr = err
		var apiErr *APIError
		if attempt == retries || !errors.As(err, &apiErr) || !apiErr.Retryable || ctx.Err() != nil {
			return err
		}
		if waitErr := c.waitBackoff(ctx, c.retryDelay(attempt, apiErr.RetryAfter)); waitErr != nil {
			return &APIError{StatusCode: apiErr.StatusCode, Retryable: true, RetryAfter: apiErr.RetryAfter, Message: scrubToken(fmt.Sprintf("telegram %s retry cancelled: %v", method, waitErr), c.token)}
		}
	}
	return lastErr
}

func (c *BotClient) doJSONOnce(ctx context.Context, method string, rawBody []byte, dst any, timeout time.Duration) error {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	httpMethod := http.MethodGet
	if rawBody != nil {
		bodyReader, httpMethod = bytes.NewReader(rawBody), http.MethodPost
	}
	req, err := http.NewRequestWithContext(reqCtx, httpMethod, c.baseURL+"/bot"+c.token+"/"+method, bodyReader)
	if err != nil {
		return &APIError{Message: scrubToken("telegram: build request: "+err.Error(), c.token)}
	}
	if rawBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return &APIError{Retryable: !errors.Is(err, http.ErrUseLastResponse), Message: scrubToken(fmt.Sprintf("telegram %s request failed: %v", method, err), c.token)}
	}
	defer resp.Body.Close()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTelegramResponseBytes+1))
	if readErr != nil {
		return &APIError{StatusCode: resp.StatusCode, Retryable: true, Message: scrubToken(fmt.Sprintf("telegram %s read response: %v", method, readErr), c.token)}
	}
	if len(data) > maxTelegramResponseBytes {
		return &APIError{StatusCode: resp.StatusCode, Message: fmt.Sprintf("telegram %s response exceeds %d bytes", method, maxTelegramResponseBytes)}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return &APIError{StatusCode: resp.StatusCode, Message: fmt.Sprintf("telegram %s unexpected redirect (HTTP %d)", method, resp.StatusCode)}
	}
	return c.decodeEnvelope(method, resp.StatusCode, parseRetryAfterHeader(resp.Header.Get("Retry-After")), data, dst)
}

func (c *BotClient) retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	base := c.baseBackoff
	if base <= 0 {
		base = defaultBaseBackoff
	}
	delay := min(base<<min(attempt, 6), maxExponentialDelay)
	if retryAfter > delay {
		return min(retryAfter, maxRetryAfterDelay)
	}
	return delay
}

func (c *BotClient) waitBackoff(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if c.sleepFn != nil {
		return c.sleepFn(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func parseRetryAfterHeader(raw string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || secs <= 0 {
		return 0
	}
	return min(time.Duration(secs)*time.Second, maxRetryAfterDelay)
}

func (c *BotClient) decodeEnvelope(method string, statusCode int, headerRetryAfter time.Duration, data []byte, dst any) error {
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code,omitempty"`
		Description string          `json:"description,omitempty"`
		Parameters  *struct {
			RetryAfter int `json:"retry_after,omitempty"`
		} `json:"parameters,omitempty"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return &APIError{StatusCode: statusCode, Retryable: statusCode == 429 || statusCode >= 500, RetryAfter: headerRetryAfter, Message: fmt.Sprintf("telegram %s invalid JSON response (HTTP %d)", method, statusCode)}
	}
	if statusCode != http.StatusOK || !env.OK {
		code := env.ErrorCode
		if code == 0 {
			code = statusCode
		}
		retryAfter := headerRetryAfter
		if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
			retryAfter = min(time.Duration(env.Parameters.RetryAfter)*time.Second, maxRetryAfterDelay)
		}
		desc := scrubToken(sanitizeSingleLine(env.Description), c.token)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", statusCode)
		}
		return &APIError{StatusCode: code, Retryable: statusCode == 429 || statusCode >= 500 || code == 429 || code >= 500, RetryAfter: retryAfter, Message: fmt.Sprintf("telegram %s failed (%d): %s", method, code, desc)}
	}
	if dst != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, dst); err != nil {
			return &APIError{StatusCode: statusCode, Message: fmt.Sprintf("telegram %s decode result failed", method)}
		}
	}
	return nil
}

func scrubToken(s, token string) string {
	if s == "" {
		return ""
	}
	if token != "" {
		s = strings.NewReplacer(token, "[REDACTED]", url.QueryEscape(token), "[REDACTED]", url.PathEscape(token), "[REDACTED]").Replace(s)
	}
	return botPathSecretRe.ReplaceAllString(s, "bot[REDACTED]")
}

// BuildDecisionKeyboard builds opt-in inline Approve/Return buttons for decision.blocked.
func BuildDecisionKeyboard(reviewID string, rev int64, deepLinkURI string) *InlineKeyboardMarkup {
	rid := strings.TrimSpace(reviewID)
	if !reviewIDRe.MatchString(rid) || rev <= 0 {
		return nil
	}
	prefix := CallbackPrefix + rid + ":" + strconv.FormatInt(rev, 10) + ":"
	if len(prefix+"approve") > maxCallbackDataBytes {
		return nil
	}
	rows := [][]InlineKeyboardButton{
		{{Text: "✅ Принять", CallbackData: prefix + "approve"}, {Text: "↩ Вернуть", CallbackData: prefix + "return"}},
	}
	if safeURL := sanitizeHTTPSLink(deepLinkURI); safeURL != "" {
		rows = append(rows, []InlineKeyboardButton{{Text: "Открыть в Vernier", URL: safeURL}})
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

// BuildProposalKeyboard builds opt-in inline Take/Dismiss buttons for pending proposals.
func BuildProposalKeyboard(letterID string, rev int64, deepLinkURI string) *InlineKeyboardMarkup {
	id := strings.TrimSpace(letterID)
	prefix := ProposalCallbackPrefix + id + ":" + strconv.FormatInt(rev, 10) + ":"
	if !cardIDRe.MatchString(id) || rev <= 0 || len(prefix+"dismiss") > maxCallbackDataBytes {
		return nil
	}
	rows := [][]InlineKeyboardButton{
		{{Text: "✅ Принять в работу", CallbackData: prefix + "take"}, {Text: "❌ Отклонить", CallbackData: prefix + "dismiss"}},
	}
	if safeURL := sanitizeHTTPSLink(deepLinkURI); safeURL != "" {
		rows = append(rows, []InlineKeyboardButton{{Text: "Открыть в Vernier", URL: safeURL}})
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func isProposalNotifyEvent(ev NotifyEvent) bool {
	return strings.EqualFold(strings.TrimSpace(ev.EventType), "decision.blocked") &&
		strings.TrimSpace(ev.ReviewID) == "" && strings.TrimSpace(ev.QuestionID) == "" &&
		cardIDRe.MatchString(strings.TrimSpace(ev.LetterID))
}

func formatCleanA2Header(ev NotifyEvent, asHTML bool) (string, bool) {
	head := ""
	if isProposalNotifyEvent(ev) {
		head = "📥 Предложение #" + strings.TrimSpace(ev.LetterID)
	} else if strings.EqualFold(strings.TrimSpace(ev.EventType), "decision.blocked") &&
		strings.EqualFold(strings.TrimSpace(ev.GateLevel), "A2") &&
		strings.TrimSpace(ev.TaskKey) == "" && strings.TrimSpace(ev.ReviewID) == "" {
		head = "📋 Требуется решение (A2)"
	} else {
		return "", false
	}
	if asHTML {
		return "<b>" + html.EscapeString(head) + "</b>", true
	}
	return head, true
}

// FormatNotifyMessage formats a Vernier notification according to redaction_mode.
func FormatNotifyMessage(ev NotifyEvent, redactionMode string) string {
	if isQuestionNotifyEvent(ev) {
		return formatQuestionPlainNotifyMessage(ev, redactionMode)
	}
	header := formatNotifyPlainHeader(ev)
	deepLink := sanitizeSingleLine(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		return clampRunes(strings.TrimSpace(header+"\n"+deepLink), maxMessageRunes)
	}
	lines := []string{header}
	title := sanitizeSingleLine(ev.Title)
	if title != "" {
		lines = append(lines, title)
	}
	if summary := sanitizeMessageText(ev.Summary); summary != "" && !isDuplicateNotifySummary(title, summary) {
		lines = append(lines, summary)
	}
	if deepLink != "" {
		lines = append(lines, deepLink)
	}
	return clampRunes(strings.Join(lines, "\n"), maxMessageRunes)
}

func formatNotifyPlainHeader(ev NotifyEvent) string {
	if isActionCardEvent(ev) {
		return formatActionCardPlainHeader(ev)
	}
	if clean, ok := formatCleanA2Header(ev, false); ok {
		return clean
	}
	var parts []string
	for _, s := range []string{ev.TaskKey, ev.EventType, ev.GateLevel} {
		if clean := sanitizeSingleLine(s); clean != "" {
			parts = append(parts, clean)
		}
	}
	if len(parts) == 0 {
		return "[VRN]"
	}
	return "[VRN] " + strings.Join(parts, " · ")
}

func sanitizeHTTPSLink(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func sanitizeMessageText(raw string) string {
	s := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(raw)
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == 0 || !utf8.ValidRune(r) || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return -1
		}
		return r
	}, s))
}

func sanitizeSingleLine(raw string) string {
	return strings.Join(strings.Fields(sanitizeMessageText(raw)), " ")
}

func clampRunes(s string, limit int) string {
	runes := []rune(strings.TrimSpace(s))
	if limit <= 0 || len(runes) <= limit {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[:limit]))
}

func decodeStrictRPC(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return errors.New("trailing JSON data")
	}
	return nil
}

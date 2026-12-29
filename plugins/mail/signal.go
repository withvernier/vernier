package mail

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"vernier/pkg/pluginapi"
)

const (
	SignalV1Schema       = "signal.v1"
	SignalV1Observe      = "observe"
	maxSignalTitleRunes  = 180
	maxSignalTextRunes   = 4000
	maxSignalAuthorRunes = 128
)

// SignalV1Author mirrors Vernier Core's Signal v1 author object.
type SignalV1Author struct {
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"`
}

// SignalV1 mirrors Vernier Core's Signal v1 envelope contract (schema: "signal.v1").
type SignalV1 struct {
	Schema   string         `json:"schema"`
	Op       string         `json:"op"`
	Item     string         `json:"item"`
	Revision string         `json:"revision"`
	Replaces string         `json:"replaces"`
	Thread   string         `json:"thread,omitempty"`
	Title    string         `json:"title,omitempty"`
	Text     string         `json:"text,omitempty"`
	Author   SignalV1Author `json:"author,omitzero"`
	Path     string         `json:"path,omitempty"`
}

// SensorPollParams matches plugindesk.SourcePollParams for sensor/poll.
type SensorPollParams struct {
	Cursor     string         `json:"cursor,omitempty"`
	Since      string         `json:"since,omitempty"`
	Limit      int            `json:"limit,omitempty"`
	ExcludeIDs []string       `json:"exclude_ids,omitempty"`
	Config     map[string]any `json:"config,omitempty"`
}

// SensorPollResult matches plugindesk.SourcePollResult for sensor/poll.
type SensorPollResult struct {
	Signals    []SignalV1 `json:"signals"`
	NextCursor string     `json:"next_cursor,omitempty"`
	NextSince  string     `json:"next_since,omitempty"`
	Scope      string     `json:"scope,omitempty"`
}

// SignalMapMailParams is the JSON-RPC payload for signal/map_mail.
type SignalMapMailParams struct {
	Folder   string        `json:"folder,omitempty"`
	Message  MessageDetail `json:"message"`
	Replaces string        `json:"replaces,omitempty"`
}

// MapMailMessageToSignal converts a plain-text MessageDetail into a canonical Signal v1 envelope.
// Attachment bytes are never downloaded; only metadata and URIs are listed.
func MapMailMessageToSignal(folder string, msg MessageDetail, replaces string) (SignalV1, error) {
	if strings.TrimSpace(msg.ID) == "" {
		return SignalV1{}, &APIError{Kind: ErrorKindValidation, Message: "message.id обязателен для signal/map_mail"}
	}
	itemHash := shortSHA256(msg.ID)
	threadKey := msg.ConversationID
	if strings.TrimSpace(threadKey) == "" {
		threadKey = msg.ID
	}
	title := sanitizeInlineText(firstNonEmpty(msg.Subject, "(без темы)"), maxSignalTitleRunes)
	bodyText := renderSignalBody(msg)
	revSum := sha256.Sum256([]byte(msg.ID + "|" + msg.ReceivedAt + "|" + title + "|" + bodyText))
	authorLabel := sanitizeInlineText(formatMailbox(msg.From), maxSignalAuthorRunes)
	path := "mail/" + sanitizeInlineText(firstNonEmpty(folder, "inbox"), 64)

	return SignalV1{
		Schema:   SignalV1Schema,
		Op:       SignalV1Observe,
		Item:     "mail:" + itemHash,
		Revision: "sha256:" + hex.EncodeToString(revSum[:]),
		Replaces: strings.TrimSpace(replaces),
		Thread:   "mail:conv:" + shortSHA256(threadKey),
		Title:    title,
		Text:     bodyText,
		Author:   SignalV1Author{Label: authorLabel, Kind: "external"},
		Path:     path,
	}, nil
}

func renderSignalBody(msg MessageDetail) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(msg.BodyText))
	if len(msg.Attachments) > 0 {
		b.WriteString("\n\nВложения:")
		for _, a := range msg.Attachments {
			if a.IsInline {
				continue
			}
			fmt.Fprintf(&b, "\n- %s (%d байт, %s)", a.Name, a.SizeBytes, FormatAttachmentSourceURI(msg.ID, a.ID))
		}
	}
	runes := []rune(strings.TrimSpace(b.String()))
	if len(runes) > maxSignalTextRunes {
		return string(runes[:maxSignalTextRunes])
	}
	return string(runes)
}

func (p *Plugin) handleSignalMapMail(_ context.Context, raw json.RawMessage) (any, error) {
	var params SignalMapMailParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid signal/map_mail params")
	}
	sig, err := MapMailMessageToSignal(params.Folder, params.Message, params.Replaces)
	if err != nil {
		return nil, ToRPCError(err)
	}
	return sig, nil
}

func (p *Plugin) handleSensorPoll(ctx context.Context, raw json.RawMessage) (any, error) {
	var params SensorPollParams
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid sensor/poll params")
		}
	}
	client, cfg, _ := p.runtimeState()
	if client == nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "mail client not initialized")
	}
	if !cfg.PollEnabled {
		return SensorPollResult{Signals: []SignalV1{}, NextCursor: params.Cursor, NextSince: params.Since}, nil
	}
	limit := params.Limit
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	folders := cfg.PollFolders
	if len(folders) == 0 {
		folders = []string{"inbox"}
	}
	since := firstNonEmpty(strings.TrimSpace(params.Since), strings.TrimSpace(params.Cursor))
	excluded := make(map[string]struct{}, len(params.ExcludeIDs))
	for _, id := range params.ExcludeIDs {
		excluded[strings.TrimSpace(id)] = struct{}{}
	}

	signals := make([]SignalV1, 0, limit)
	newest := since
	for _, folder := range folders {
		if len(signals) >= limit {
			break
		}
		msgs, err := client.ListRecent(ctx, folder, limit, 0)
		if err != nil {
			return nil, ToRPCError(err)
		}
		for _, m := range msgs {
			if len(signals) >= limit {
				break
			}
			if !matchesPollFilters(cfg, m) {
				continue
			}
			if since != "" && m.ReceivedAt != "" && m.ReceivedAt <= since {
				continue
			}
			itemKey := "mail:" + shortSHA256(m.ID)
			if _, skip := excluded[itemKey]; skip {
				continue
			}
			detail, gErr := client.GetMessage(ctx, m.ID)
			if gErr != nil {
				return nil, ToRPCError(gErr)
			}
			sig, mErr := MapMailMessageToSignal(folder, detail, "")
			if mErr != nil {
				return nil, ToRPCError(mErr)
			}
			signals = append(signals, sig)
			if m.ReceivedAt > newest {
				newest = m.ReceivedAt
			}
		}
	}
	return SensorPollResult{
		Signals:    signals,
		NextCursor: newest,
		NextSince:  newest,
		Scope:      "mail:" + strings.Join(folders, ","),
	}, nil
}

func matchesPollFilters(cfg Config, m MessageSummary) bool {
	if cfg.PollSubjectFilter != "" {
		if !strings.Contains(strings.ToLower(m.Subject), strings.ToLower(cfg.PollSubjectFilter)) {
			return false
		}
	}
	if len(cfg.PollSenderAllowlist) == 0 {
		return true
	}
	senderEmail := strings.ToLower(strings.TrimSpace(m.From.Email))
	senderName := strings.ToLower(strings.TrimSpace(m.From.Name))
	return slices.ContainsFunc(cfg.PollSenderAllowlist, func(allow string) bool {
		a := strings.ToLower(strings.TrimSpace(allow))
		if a == "" {
			return false
		}
		if strings.HasPrefix(a, "@") {
			return strings.HasSuffix(senderEmail, a)
		}
		return senderEmail == a || senderName == a
	})
}

func shortSHA256(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:12])
}

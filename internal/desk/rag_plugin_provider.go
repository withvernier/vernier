package desk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const maxPluginSourceErrLen = 512

type toolsBridgeSourceProvider struct {
	resolve func() (*plugins.ToolsBridge, error)
}

func newAppPluginSourceProvider(a *App) knowledge.PluginSourceProvider {
	if a == nil {
		return nil
	}
	return newToolsBridgeSourceProvider(func() (*plugins.ToolsBridge, error) {
		rt, err := pluginsFor(a)
		if err != nil {
			return nil, err
		}
		return rt.ToolsBridge()
	})
}

func newToolsBridgeSourceProvider(resolve func() (*plugins.ToolsBridge, error)) knowledge.PluginSourceProvider {
	if resolve == nil {
		return nil
	}
	return &toolsBridgeSourceProvider{resolve: resolve}
}

func (p *toolsBridgeSourceProvider) ListSources(ctx context.Context, pluginID, prefix, cursor string, limit int) (knowledge.PluginSourceListResult, error) {
	bridge, err := p.bridge()
	if err != nil {
		return knowledge.PluginSourceListResult{}, err
	}
	outcome, err := bridge.ListSources(ctx, pluginID, pluginapi.SourceListParams{
		Prefix: strings.TrimSpace(prefix),
		Cursor: strings.TrimSpace(cursor),
		Limit:  limit,
	})
	if err != nil {
		return knowledge.PluginSourceListResult{}, mapToolsBridgeSourceError(err)
	}
	items := make([]knowledge.PluginSourceItem, len(outcome.Items))
	for i, item := range outcome.Items {
		items[i] = convertPluginSourceItem(item)
	}
	return knowledge.PluginSourceListResult{
		Items:      items,
		NextCursor: outcome.NextCursor,
		Warnings:   slices.Clone(outcome.Warnings),
	}, nil
}

func (p *toolsBridgeSourceProvider) FetchSource(ctx context.Context, pluginID, uri string, maxBytes int64) (knowledge.PluginSourceFetchResult, error) {
	bridge, err := p.bridge()
	if err != nil {
		return knowledge.PluginSourceFetchResult{}, err
	}
	outcome, err := bridge.FetchSource(ctx, pluginID, pluginapi.SourceFetchParams{
		URI:      strings.TrimSpace(uri),
		MaxBytes: maxBytes,
	})
	if err != nil {
		return knowledge.PluginSourceFetchResult{}, mapToolsBridgeSourceError(err)
	}
	var fileRef *knowledge.PluginSourceFileRef
	if outcome.File != nil {
		fileRef = &knowledge.PluginSourceFileRef{
			Path:      outcome.File.Path,
			SHA256:    outcome.File.SHA256,
			SizeBytes: outcome.File.SizeBytes,
			MIMEType:  outcome.File.MIMEType,
			Filename:  outcome.File.Filename,
			Extension: outcome.File.Extension,
		}
	}
	return knowledge.PluginSourceFetchResult{
		Item:      convertPluginSourceItem(outcome.Item),
		Content:   outcome.Content,
		File:      fileRef,
		Truncated: outcome.Truncated,
		Warnings:  slices.Clone(outcome.Warnings),
	}, nil
}

func (p *toolsBridgeSourceProvider) bridge() (*plugins.ToolsBridge, error) {
	if p == nil || p.resolve == nil {
		return nil, &knowledge.PluginSourceError{
			Status:  http.StatusServiceUnavailable,
			Message: "Подсистема плагинов недоступна.",
		}
	}
	bridge, err := p.resolve()
	if err != nil || bridge == nil {
		return nil, &knowledge.PluginSourceError{
			Status:  http.StatusServiceUnavailable,
			Message: "Подсистема плагинов недоступна.",
			Cause:   err,
		}
	}
	return bridge, nil
}

func convertPluginSourceItem(item pluginapi.SourceItem) knowledge.PluginSourceItem {
	return knowledge.PluginSourceItem{
		URI:       item.URI,
		Title:     item.Title,
		MIMEType:  item.MIMEType,
		UpdatedAt: item.UpdatedAt,
		Digest:    item.Digest,
		SizeBytes: item.SizeBytes,
	}
}

func mapToolsBridgeSourceError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *pluginapi.RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		status, msg := mapToolsBridgeRPCError(rpcErr)
		return &knowledge.PluginSourceError{Status: status, Message: msg, Cause: err}
	}
	cleanMsg := sanitizePluginSourceErrMsg(err.Error(), "Ошибка обращения к плагину.")
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &knowledge.PluginSourceError{
			Status:  http.StatusGatewayTimeout,
			Message: deskkit.GatewayTimeoutAPIErrorMessage,
			Cause:   err,
		}
	case errors.Is(err, plugins.ErrWriteToolApprovalRequired):
		return &knowledge.PluginSourceError{Status: http.StatusForbidden, Message: cleanMsg, Cause: err}
	case errors.Is(err, plugins.ErrPluginNotFound), errors.Is(err, plugins.ErrToolNotFound):
		return &knowledge.PluginSourceError{Status: http.StatusNotFound, Message: cleanMsg, Cause: err}
	case errors.Is(err, plugins.ErrPluginDrifted), errors.Is(err, plugins.ErrPinMismatch),
		errors.Is(err, plugins.ErrSchemaDrift), errors.Is(err, plugins.ErrPluginDisabled):
		return &knowledge.PluginSourceError{Status: http.StatusConflict, Message: cleanMsg, Cause: err}
	case errors.Is(err, plugins.ErrCapabilityUnavailable), errors.Is(err, plugins.ErrUntrustedPlugin),
		errors.Is(err, pluginapi.ErrInvalidSourceURI), errors.Is(err, pluginapi.ErrInvalidSourceRequest):
		return &knowledge.PluginSourceError{Status: http.StatusBadRequest, Message: cleanMsg, Cause: err}
	case errors.Is(err, plugins.ErrInvalidToolOutput), errors.Is(err, plugins.ErrTransportClosed),
		errors.Is(err, plugins.ErrProtocol), errors.Is(err, plugins.ErrPoolClosed):
		return &knowledge.PluginSourceError{Status: http.StatusBadGateway, Message: cleanMsg, Cause: err}
	default:
		return &knowledge.PluginSourceError{
			Status:  http.StatusBadGateway,
			Message: sanitizePluginSourceErrMsg(err.Error(), "Ошибка получения данных из плагина."),
			Cause:   err,
		}
	}
}

func mapToolsBridgeRPCError(rpcErr *pluginapi.RPCError) (int, string) {
	msg := sanitizePluginSourceErrMsg(rpcErr.Message, "")
	switch rpcErr.Code {
	case pluginapi.ErrCodeInvalidParams, pluginapi.ErrCodeInvalidRequest, pluginapi.ErrCodeParse:
		return http.StatusBadRequest, cmp.Or(msg, "Некорректные параметры запроса к плагину.")
	case pluginapi.ErrCodeMethodNotFound:
		return http.StatusNotFound, cmp.Or(msg, "Метод плагина не найден.")
	case pluginapi.ErrCodeCapabilityDenied:
		return http.StatusForbidden, cmp.Or(msg, "Плагин отклонил доступ или учётные данные.")
	case pluginapi.ErrCodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge, cmp.Or(msg, "Превышен допустимый размер данных плагина.")
	case pluginapi.ErrCodeTimeout:
		return http.StatusGatewayTimeout, cmp.Or(msg, deskkit.GatewayTimeoutAPIErrorMessage)
	case pluginapi.ErrCodeNotInitialized, pluginapi.ErrCodeUnavailable:
		return http.StatusServiceUnavailable, cmp.Or(msg, "Плагин или внешний источник временно недоступен.")
	case pluginapi.ErrCodeInternal:
		return http.StatusBadGateway, cmp.Or(msg, "Внутренняя ошибка плагина.")
	default:
		return http.StatusBadGateway, cmp.Or(msg, fmt.Sprintf("Ошибка RPC плагина (код %d).", rpcErr.Code))
	}
}

func sanitizePluginSourceErrMsg(raw, fallback string) string {
	clean, _ := plugins.SanitizeEgressText(raw)
	clean = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, clean))
	if len(clean) > maxPluginSourceErrLen {
		cut := maxPluginSourceErrLen
		for cut > 0 && !utf8.RuneStart(clean[cut]) {
			cut--
		}
		clean = strings.TrimSpace(clean[:cut])
	}
	if clean == "" {
		return fallback
	}
	if plugins.CheckOutboundCommentSafe(clean) != nil {
		return cmp.Or(fallback, "Ошибка обращения к плагину (детали скрыты).")
	}
	return clean
}

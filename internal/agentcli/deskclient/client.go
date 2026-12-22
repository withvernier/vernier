package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"
)

// Object is a JSON object returned by a command.
type Object map[string]any

type object = Object

// Request executes a Desk request using the caller's current connection and retry policy.
type Request func(context.Context, string, string, []byte, string) (*http.Response, error)

var ErrTemporary = errors.New("временная ошибка Vernier")

var ErrStale = errors.New("снимок устарел, заново прочитайте brief или show и сверьте изменения")

func (send Request) RequestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	res, err := send(ctx, method, path, data, "")
	if err != nil {
		return UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if part != "" && (res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusUnprocessableEntity) {
		if reason := RefusalReason(res); reason != "" {
			if !strings.HasPrefix(reason, part+":") && !strings.HasPrefix(reason, "Проверка "+part+" ") {
				reason = part + ": " + reason
			}
			if !strings.HasSuffix(reason, ".") {
				reason += ". Проверьте next"
			}
			return errors.New(reason)
		}
	}
	if res.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w: %s %s: HTTP %d", ErrUnauthorized, method, path, res.StatusCode)
	}
	if res.StatusCode == 409 {
		return ErrStale
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", ErrTemporary, res.StatusCode)
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTemporary, err)
	}
	if len(raw) > limit || json.Unmarshal(raw, result) != nil {
		return errors.New("не удалось прочитать ответ Vernier")
	}
	return nil
}

func RefusalReason(res *http.Response) string {
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	switch media {
	case "application/problem+json":
		const limit = 4096
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(raw) > limit {
			return ""
		}
		var problem struct {
			Detail string `json:"detail"`
			Title  string `json:"title"`
		}
		if json.Unmarshal(raw, &problem) != nil {
			return ""
		}
		if text := sanitizeReasonText(problem.Detail); text != "" {
			return text
		}
		return sanitizeReasonText(problem.Title)
	case "text/plain":
		const limit = 1024
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(raw) > limit {
			return ""
		}
		return sanitizeReasonText(string(raw))
	default:
		return ""
	}
}

func sanitizeReasonText(raw string) string {
	text := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(text), " ")
}

func (send Request) RequestSearch(ctx context.Context, payload []byte) (SearchResponse, error) {
	res, err := send(ctx, http.MethodPost, "/api/search", payload, "")
	if err != nil {
		return SearchResponse{}, UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return send.requestLegacyFind(ctx, payload)
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return SearchResponse{}, fmt.Errorf("%w: %w", ErrTemporary, err)
	}
	if len(raw) > limit {
		return SearchResponse{}, errors.New("не удалось прочитать ответ Vernier")
	}
	switch res.StatusCode {
	case http.StatusForbidden:
		var reason struct{ Status string }
		if json.Unmarshal(raw, &reason) == nil && reason.Status == "access_denied" {
			return SearchResponse{Status: "access_denied", Reason: "Нет доступа к источнику.", Hits: []object{}}, nil
		}
		return fallbackSearchStatus(http.StatusForbidden), nil
	case http.StatusOK, http.StatusBadRequest, http.StatusNotImplemented, http.StatusServiceUnavailable:
		var out SearchResponse
		if json.Unmarshal(raw, &out) == nil && out.Status != "" {
			if out.Hits == nil {
				out.Hits = []object{}
			}
			return out, nil
		}
		return fallbackSearchStatus(res.StatusCode), nil
	default:
		if res.StatusCode >= 500 {
			return SearchResponse{}, fmt.Errorf("%w: HTTP %d", ErrTemporary, res.StatusCode)
		}
		return SearchResponse{}, fmt.Errorf("POST /api/search: HTTP %d", res.StatusCode)
	}
}

func (send Request) requestLegacyFind(ctx context.Context, payload []byte) (SearchResponse, error) {
	res, err := send(ctx, http.MethodPost, "/api/find", payload, "")
	if err != nil {
		return SearchResponse{}, UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotImplemented || res.StatusCode == http.StatusServiceUnavailable {
			return fallbackSearchStatus(res.StatusCode), nil
		}
		if res.StatusCode >= 500 {
			return SearchResponse{}, fmt.Errorf("%w: HTTP %d", ErrTemporary, res.StatusCode)
		}
		return SearchResponse{}, fmt.Errorf("POST /api/find: HTTP %d", res.StatusCode)
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return SearchResponse{}, fmt.Errorf("%w: %w", ErrTemporary, err)
	}
	var hits []object
	if len(raw) > limit || json.Unmarshal(raw, &hits) != nil {
		return SearchResponse{}, errors.New("не удалось прочитать ответ Vernier")
	}
	if hits == nil {
		hits = []object{}
	}
	status := "ok"
	reason := "Найдены совпадения через устаревший эндпоинт /api/find."
	if len(hits) == 0 {
		status = "no_matches"
		reason = "Совпадений не найдено."
	}
	return SearchResponse{
		Available:  true,
		Status:     status,
		Mode:       "undisclosed",
		Reason:     reason,
		Limitation: "Сервер Desk не поддерживает диагностику /api/search; способ поиска не раскрыт.",
		Hits:       hits,
	}, nil
}

func fallbackSearchStatus(code int) SearchResponse {
	switch code {
	case http.StatusForbidden:
		return SearchResponse{Status: "access_unknown", Reason: "Доступ к источнику не подтверждён.", Hits: []object{}}
	case http.StatusBadRequest:
		return SearchResponse{
			Available: false,
			Status:    "bad_query",
			Reason:    "Некорректный запрос поиска.",
			Hits:      []object{},
		}
	case http.StatusNotImplemented:
		return SearchResponse{
			Available:  false,
			Status:     "unconfigured",
			Reason:     "Поиск не настроен: не подключён локальный репозиторий проекта.",
			Limitation: "Откройте локальный Git-репозиторий проекта в vrn-desk, чтобы искать по материалам.",
			Hits:       []object{},
		}
	default:
		return SearchResponse{
			Available: false,
			Status:    "index_unavailable",
			Reason:    "Индекс поиска недоступен.",
			Hits:      []object{},
		}
	}
}

func (send Request) RequestWithProblem(ctx context.Context, method, path string, data []byte, out any) error {
	res, err := send(ctx, method, path, data, "")
	if err != nil {
		return UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w: %s %s: HTTP %d", ErrUnauthorized, method, path, res.StatusCode)
	}
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusUnprocessableEntity || res.StatusCode == http.StatusBadGateway {
		if reason := RefusalReason(res); reason != "" {
			return errors.New(reason)
		}
		return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", ErrTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTemporary, err)
	}
	if len(raw) > limit || json.Unmarshal(raw, out) != nil {
		return errors.New("не удалось прочитать ответ Vernier")
	}
	return nil
}

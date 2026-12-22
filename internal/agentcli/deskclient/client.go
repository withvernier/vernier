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
	return send.requestForPart(ctx, method, path, data, result, part, false)
}

func (send Request) requestForPart(ctx context.Context, method, path string, data []byte, result any, part string, remote bool) error {
	res, err := send(ctx, method, path, data, "")
	if err != nil {
		return UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if reason, authErr := inspectAuthStatus(res, method, path, remote); authErr != nil {
		return authErr
	} else if part != "" && isPartRefusalStatus(res.StatusCode) {
		if reason == "" && res.StatusCode != http.StatusForbidden {
			reason = RefusalReason(res)
		}
		if reason != "" {
			return formatPartRefusal(part, reason)
		}
	}
	if res.StatusCode == http.StatusConflict {
		return ErrStale
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", ErrTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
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

func isPartRefusalStatus(code int) bool {
	return code == http.StatusBadRequest ||
		code == http.StatusForbidden ||
		code == http.StatusConflict ||
		code == http.StatusUnprocessableEntity
}

func formatPartRefusal(part, reason string) error {
	if !strings.HasPrefix(reason, part+":") && !strings.HasPrefix(reason, "Проверка "+part+" ") {
		reason = part + ": " + reason
	}
	if !strings.HasSuffix(reason, ".") {
		reason += ". Проверьте next"
	}
	return errors.New(reason)
}

// InspectAuthStatus checks HTTP 401 and remote auth-related HTTP 403 responses,
// returning ErrUnauthorized when authentication failed.
func InspectAuthStatus(res *http.Response, method, path string, remote bool) (reason string, authErr error) {
	_, reason, authErr = inspectAuthStatusRaw(res, method, path, remote)
	return reason, authErr
}

func inspectAuthStatus(res *http.Response, method, path string, remote bool) (reason string, authErr error) {
	_, reason, authErr = inspectAuthStatusRaw(res, method, path, remote)
	return reason, authErr
}

func inspectAuthStatusRaw(res *http.Response, method, path string, remote bool) (raw []byte, reason string, authErr error) {
	if res.StatusCode == http.StatusUnauthorized {
		detail := RefusalReason(res)
		if detail != "" {
			return nil, detail, fmt.Errorf("%w: %s %s: HTTP %d (%s)", ErrUnauthorized, method, path, res.StatusCode, detail)
		}
		return nil, "", fmt.Errorf("%w: %s %s: HTTP %d", ErrUnauthorized, method, path, res.StatusCode)
	}
	if res.StatusCode != http.StatusForbidden {
		return nil, "", nil
	}
	media, raw, detail := readResponseRefusal(res)
	if (remote || isRemoteHTTPResponse(res)) && isRemoteAuthForbidden(res, media, raw) {
		if detail != "" {
			return raw, detail, fmt.Errorf("%w: %s %s: HTTP %d (%s)", ErrUnauthorized, method, path, res.StatusCode, detail)
		}
		return raw, "", fmt.Errorf("%w: %s %s: HTTP %d", ErrUnauthorized, method, path, res.StatusCode)
	}
	return raw, detail, nil
}

func isRemoteHTTPResponse(res *http.Response) bool {
	if res == nil || res.Request == nil || res.Request.URL == nil {
		return false
	}
	u := res.Request.URL
	return u.Scheme != "" && !IsLoopbackURL(u.String())
}

func isRemoteAuthForbidden(res *http.Response, media string, raw []byte) bool {
	if strings.TrimSpace(res.Header.Get("WWW-Authenticate")) != "" {
		return true
	}
	if media != "application/json" && media != "application/problem+json" {
		return false
	}
	var payload struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Title   string `json:"title"`
		Detail  string `json:"detail"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	for _, code := range []string{payload.Error, payload.Code} {
		switch strings.ToLower(strings.TrimSpace(code)) {
		case "unauthorized", "unauthenticated", "invalid_token", "token_expired", "auth_required", "authentication_required":
			return true
		}
	}
	for _, msg := range []string{payload.Detail, payload.Message, payload.Title} {
		if isAuthErrorText(msg) {
			return true
		}
	}
	return false
}

func isAuthErrorText(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, needle := range []string{
		"unauthorized",
		"unauthenticated",
		"invalid token",
		"expired token",
		"missing token",
		"bearer",
		"vrn login",
		"аутентификац",
		"авторизац",
		"токен",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func readResponseRefusal(res *http.Response) (media string, raw []byte, reason string) {
	media, _, _ = strings.Cut(res.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	switch media {
	case "application/problem+json", "application/json":
		const limit = 4096
		data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(data) > limit {
			return media, nil, ""
		}
		var problem struct {
			Detail  string `json:"detail"`
			Message string `json:"message"`
			Title   string `json:"title"`
			Error   string `json:"error"`
		}
		if json.Unmarshal(data, &problem) != nil {
			return media, data, ""
		}
		for _, cand := range []string{problem.Detail, problem.Message, problem.Title, problem.Error} {
			if text := sanitizeReasonText(cand); text != "" {
				return media, data, text
			}
		}
		return media, data, ""
	case "text/plain":
		const limit = 1024
		data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(data) > limit {
			return media, nil, ""
		}
		return media, data, sanitizeReasonText(string(data))
	default:
		return media, nil, ""
	}
}

func RefusalReason(res *http.Response) string {
	_, _, reason := readResponseRefusal(res)
	return reason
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
	return send.requestSearch(ctx, payload, false)
}

func (send Request) requestSearch(ctx context.Context, payload []byte, remote bool) (SearchResponse, error) {
	res, err := send(ctx, http.MethodPost, "/api/search", payload, "")
	if err != nil {
		return SearchResponse{}, UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return send.requestLegacyFind(ctx, payload, remote)
	}
	authRaw, _, authErr := inspectAuthStatusRaw(res, http.MethodPost, "/api/search", remote)
	if authErr != nil {
		return SearchResponse{}, authErr
	}
	var raw []byte
	if res.StatusCode == http.StatusForbidden && len(authRaw) > 0 {
		raw = authRaw
	} else {
		const limit = 64 << 20
		raw, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil {
			return SearchResponse{}, fmt.Errorf("%w: %w", ErrTemporary, err)
		}
		if len(raw) > limit {
			return SearchResponse{}, errors.New("не удалось прочитать ответ Vernier")
		}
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

func (send Request) requestLegacyFind(ctx context.Context, payload []byte, remote bool) (SearchResponse, error) {
	res, err := send(ctx, http.MethodPost, "/api/find", payload, "")
	if err != nil {
		return SearchResponse{}, UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if _, authErr := inspectAuthStatus(res, http.MethodPost, "/api/find", remote); authErr != nil {
		return SearchResponse{}, authErr
	}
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
	return send.requestWithProblem(ctx, method, path, data, out, false)
}

func (send Request) requestWithProblem(ctx context.Context, method, path string, data []byte, out any, remote bool) error {
	res, err := send(ctx, method, path, data, "")
	if err != nil {
		return UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	reason, authErr := inspectAuthStatus(res, method, path, remote)
	if authErr != nil {
		return authErr
	}
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusUnprocessableEntity || res.StatusCode == http.StatusBadGateway {
		if reason == "" && res.StatusCode != http.StatusForbidden {
			reason = RefusalReason(res)
		}
		if reason != "" {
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

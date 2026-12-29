package confluence

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

var (
	spaceKeyRe    = regexp.MustCompile(`^[~A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	contentIDRe   = regexp.MustCompile(`^[1-9][0-9]{0,31}$`)
	tokenRe       = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]+$`)
	contextPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
	hex64Re       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// ValidSpaceKey reports whether key is a safe Confluence space key.
func ValidSpaceKey(key string) bool {
	s := strings.TrimSpace(key)
	return s != "" && s != "." && s != ".." && spaceKeyRe.MatchString(s)
}

// ValidContentID reports whether id is a canonical positive numeric Confluence content ID.
func ValidContentID(id string) bool {
	return contentIDRe.MatchString(strings.TrimSpace(id))
}

// ParseContentRef resolves "SPACE/12345" or "12345" into (spaceKey, pageID).
func ParseContentRef(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "укажите идентификатор страницы Confluence (например 12345 или SPACE/12345)"}
	}
	if space, id, ok := strings.Cut(trimmed, "/"); ok {
		if !ValidSpaceKey(space) || !ValidContentID(id) {
			return "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректная ссылка на страницу Confluence (ожидается SPACE/12345)"}
		}
		return strings.TrimSpace(space), strings.TrimSpace(id), nil
	}
	if !ValidContentID(trimmed) {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректный идентификатор страницы Confluence"}
	}
	return "", trimmed, nil
}

// FormatSourceURI builds the canonical confluence:// source URI for a Confluence page.
func FormatSourceURI(spaceKey, pageID string) string {
	space := strings.TrimSpace(spaceKey)
	if space == "" {
		space = "default"
	}
	return fmt.Sprintf("confluence://%s/%s", space, strings.TrimSpace(pageID))
}

// ParseSourceURI parses a canonical confluence://<spaceKey>/<pageId> URI.
func ParseSourceURI(uri string) (string, string, error) {
	if err := pluginapi.ValidateSourceURI(uri); err != nil {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректный URI источника Confluence"}
	}
	rest, ok := strings.CutPrefix(uri, "confluence://")
	if !ok {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "URI источника должен начинаться с confluence://"}
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || !ValidSpaceKey(parts[0]) || !ValidContentID(parts[1]) {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "ожидается URI вида confluence://<spaceKey>/<pageId>"}
	}
	return parts[0], parts[1], nil
}

func validateText(val, field string, maxBytes int, allowEmpty bool) error {
	if !utf8.ValidString(val) || strings.ContainsRune(val, 0) {
		return &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s должно быть валидным UTF-8", field)}
	}
	if !allowEmpty && strings.TrimSpace(val) == "" {
		return &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s не может быть пустым", field)}
	}
	if len(val) > maxBytes {
		return &APIError{Kind: ErrorKindValidation, Message: fmt.Sprintf("поле %s превышает лимит %d байт", field, maxBytes)}
	}
	return nil
}

// ReadSecretsFD3 reads one-shot JSON secrets from file descriptor 3 when VRN_SECRETS_FD=3.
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
	if err != nil {
		return nil, errors.New("failed to read secrets stream")
	}
	if len(data) > maxSecretsFDBytes {
		return nil, errors.New("secrets payload exceeds max size")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var secrets map[string]string
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&secrets); err != nil {
		return nil, errors.New("invalid secrets JSON payload")
	}
	return secrets, nil
}

// ConfigFromInit extracts ClientConfig from validated pluginapi.InitContext and optional fd:3 secrets.
func ConfigFromInit(init pluginapi.InitContext, fdSecrets map[string]string) (ClientConfig, error) {
	rawURL, _ := init.Config["base_url"].(string)
	cqlFilter, _ := init.Config["cql_filter"].(string)
	spaceKeys := extractStringList(init.Config["space_keys"])
	token := init.Secrets["api_token"]
	if token == "" && fdSecrets != nil {
		token = fdSecrets["api_token"]
	}
	timeout := DefaultTimeout
	if secs, ok := extractPositiveInt(init.Config["timeout_seconds"]); ok {
		timeout = time.Duration(secs) * time.Second
	}
	retryBudget := DefaultRetryMaxElapsedTime
	if secs, ok := extractPositiveInt(init.Config["retry_budget_seconds"]); ok {
		retryBudget = time.Duration(secs) * time.Second
	}
	return ClientConfig{
		BaseURL:     rawURL,
		SpaceKeys:   spaceKeys,
		CQLFilter:   strings.TrimSpace(cqlFilter),
		APIToken:    token,
		Timeout:     timeout,
		RetryBudget: retryBudget,
	}, nil
}

func extractStringList(v any) []string {
	var raw []string
	switch typed := v.(type) {
	case string:
		raw = strings.Split(typed, ",")
	case []string:
		raw = typed
	case []any:
		for _, item := range typed {
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			}
		}
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func extractPositiveInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n > 0
	case int64:
		return int(n), n > 0
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n <= 0 {
			return 0, false
		}
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil && i > 0
	default:
		return 0, false
	}
}

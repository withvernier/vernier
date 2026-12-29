package github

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
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

var (
	repoSegmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	tokenRe       = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]+$`)
	contextPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
	commentIDRe   = regexp.MustCompile(`^[1-9][0-9]{0,31}$`)
	issueNumRe    = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	hex64Re       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(embeddedManifestJSON)
}

// ParseRepo validates an "owner/repo" slug and rejects traversal or invalid segments.
func ParseRepo(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	owner, repo, ok := strings.Cut(trimmed, "/")
	if !ok || strings.Contains(repo, "/") {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "укажите репозиторий в формате owner/repo"}
	}
	if !validRepoSegment(owner) || !validRepoSegment(repo) {
		return "", "", &APIError{Kind: ErrorKindValidation, Message: "некорректное имя репозитория owner/repo"}
	}
	return owner, repo, nil
}

func validRepoSegment(seg string) bool {
	return seg != "." && seg != ".." && repoSegmentRe.MatchString(seg)
}

// ParseIssueRef resolves "owner/repo#123", "#123", or "123" (falling back to defaultRepo).
func ParseIssueRef(ref, defaultRepo string) (string, string, int, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", "", 0, &APIError{Kind: ErrorKindValidation, Message: "укажите ссылку на issue, например owner/repo#123 или #123"}
	}
	repoPart, numPart, hasHash := strings.Cut(trimmed, "#")
	var owner, repo string
	var err error
	if hasHash {
		if strings.TrimSpace(repoPart) != "" {
			owner, repo, err = ParseRepo(repoPart)
		} else {
			owner, repo, err = ParseRepo(defaultRepo)
		}
	} else {
		numPart = trimmed
		owner, repo, err = ParseRepo(defaultRepo)
	}
	if err != nil {
		return "", "", 0, err
	}
	num, err := parseIssueNumber(numPart)
	if err != nil {
		return "", "", 0, err
	}
	return owner, repo, num, nil
}

func parseIssueNumber(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if !issueNumRe.MatchString(s) {
		return 0, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, &APIError{Kind: ErrorKindValidation, Message: "некорректный номер GitHub issue"}
	}
	return n, nil
}

// FormatSourceURI builds the canonical gh:// source URI for a GitHub issue.
func FormatSourceURI(owner, repo string, number int) string {
	return fmt.Sprintf("gh://%s/%s/issues/%d", owner, repo, number)
}

// ParseSourceURI parses a canonical gh://<owner>/<repo>/issues/<number> URI.
func ParseSourceURI(uri string) (string, string, int, error) {
	if err := pluginapi.ValidateSourceURI(uri); err != nil {
		return "", "", 0, &APIError{Kind: ErrorKindValidation, Message: "некорректный URI источника GitHub"}
	}
	rest, ok := strings.CutPrefix(uri, "gh://")
	if !ok {
		return "", "", 0, &APIError{Kind: ErrorKindValidation, Message: "URI источника должен начинаться с gh://"}
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", "", 0, &APIError{Kind: ErrorKindValidation, Message: "ожидается URI вида gh://owner/repo/issues/<number>"}
	}
	if !validRepoSegment(parts[0]) || !validRepoSegment(parts[1]) {
		return "", "", 0, &APIError{Kind: ErrorKindValidation, Message: "некорректный репозиторий в URI источника"}
	}
	num, err := parseIssueNumber(parts[3])
	if err != nil {
		return "", "", 0, err
	}
	return parts[0], parts[1], num, nil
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
	repository, _ := init.Config["repository"].(string)
	labels := joinConfigLabels(init.Config["labels"])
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
		Repository:  repository,
		Labels:      labels,
		APIToken:    token,
		Timeout:     timeout,
		RetryBudget: retryBudget,
	}, nil
}

func joinConfigLabels(v any) string {
	switch typed := v.(type) {
	case string:
		return strings.TrimSpace(typed)
	case []string:
		return joinCleanLabels(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return joinCleanLabels(out)
	default:
		return ""
	}
}

func joinCleanLabels(items []string) string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, ",")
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

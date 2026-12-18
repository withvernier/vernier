package security

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/rs/zerolog"
	"github.com/zricethezav/gitleaks/v8/detect"
	"github.com/zricethezav/gitleaks/v8/logging"
	"github.com/zricethezav/gitleaks/v8/report"
)

// Finding describes a detected secret without exposing the raw secret value.
type Finding struct {
	RuleID      string `json:"rule_id"`
	Description string `json:"description,omitempty"`
	StartLine   int    `json:"start_line,omitempty"`
	Redacted    string `json:"redacted,omitempty"`
}

var (
	defaultOnce        sync.Once
	defaultDetector    *detect.Detector
	defaultDetectorErr error
)

func getDefaultDetector() (*detect.Detector, error) {
	defaultOnce.Do(func() {
		logging.Logger = zerolog.Nop()
		det, err := detect.NewDetectorDefaultConfig()
		if err != nil {
			defaultDetectorErr = fmt.Errorf("init gitleaks detector: %w", err)
			return
		}
		if det == nil {
			defaultDetectorErr = errors.New("init gitleaks detector: nil detector")
			return
		}
		defaultDetector = det
	})
	return defaultDetector, defaultDetectorErr
}

// ScanString scans text for secrets using the shared gitleaks/v8 detector.
// Findings never contain raw secret values.
func ScanString(ctx context.Context, text string) ([]Finding, error) {
	_, findings, err := scanWithDefault(ctx, text)
	return findings, err
}

// HasSecrets reports whether text contains at least one secret detected by gitleaks/v8.
func HasSecrets(ctx context.Context, text string) (bool, []Finding, error) {
	findings, err := ScanString(ctx, text)
	if err != nil {
		return false, nil, err
	}
	return len(findings) > 0, findings, nil
}

// Redact replaces every detected secret in text with a deterministic [REDACTED:<rule_id>] marker.
func Redact(ctx context.Context, text string) (string, []Finding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(text) == "" {
		return text, nil, nil
	}
	det, err := getDefaultDetector()
	return redactWithDetector(ctx, det, err, text)
}

// FormatRuleIDs returns a deterministic comma-separated list of unique rule IDs from findings.
func FormatRuleIDs(findings []Finding) string {
	if len(findings) == 0 {
		return "secret"
	}
	seen := make(map[string]struct{}, len(findings))
	ids := make([]string, 0, len(findings))
	for _, f := range findings {
		id := strings.TrimSpace(f.RuleID)
		if id == "" {
			id = "secret"
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return strings.Join(ids, ", ")
}

func formatRedactedTag(ruleID string) string {
	id := strings.TrimSpace(ruleID)
	if id == "" {
		id = "secret"
	}
	return "[REDACTED:" + id + "]"
}

func scanWithDefault(ctx context.Context, text string) ([]report.Finding, []Finding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil, nil
	}
	det, err := getDefaultDetector()
	return scanWithDetector(ctx, det, err, text)
}

func scanWithDetector(ctx context.Context, det *detect.Detector, initErr error, text string) ([]report.Finding, []Finding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil, nil
	}
	if initErr != nil {
		return nil, nil, initErr
	}
	if det == nil {
		return nil, nil, errors.New("secret detector is not initialized")
	}

	raw := det.DetectContext(ctx, detect.Fragment{Raw: text, StartLine: 1})
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(raw) == 0 {
		return nil, nil, nil
	}

	slices.SortFunc(raw, func(a, b report.Finding) int {
		return cmp.Or(
			cmp.Compare(a.StartLine, b.StartLine),
			cmp.Compare(a.StartColumn, b.StartColumn),
			cmp.Compare(a.RuleID, b.RuleID),
			cmp.Compare(a.Description, b.Description),
		)
	})

	findings := make([]Finding, 0, len(raw))
	for _, rf := range raw {
		ruleID := strings.TrimSpace(rf.RuleID)
		if ruleID == "" {
			ruleID = "secret"
		}
		findings = append(findings, Finding{
			RuleID:      ruleID,
			Description: strings.TrimSpace(rf.Description),
			StartLine:   rf.StartLine,
			Redacted:    formatRedactedTag(ruleID),
		})
	}
	return raw, findings, nil
}

func redactWithDetector(ctx context.Context, det *detect.Detector, initErr error, text string) (string, []Finding, error) {
	raw, findings, err := scanWithDetector(ctx, det, initErr, text)
	if err != nil {
		return "", nil, err
	}
	if len(raw) == 0 {
		return text, nil, nil
	}

	type replacement struct {
		secret string
		tag    string
	}
	bySecret := make(map[string]string, len(raw))
	for _, rf := range raw {
		secret := rf.Secret
		if secret == "" {
			secret = rf.Match
		}
		if secret == "" {
			continue
		}
		if _, exists := bySecret[secret]; !exists {
			bySecret[secret] = formatRedactedTag(rf.RuleID)
		}
	}

	reps := make([]replacement, 0, len(bySecret))
	for secret, tag := range bySecret {
		reps = append(reps, replacement{secret: secret, tag: tag})
	}
	slices.SortFunc(reps, func(a, b replacement) int {
		return cmp.Or(
			cmp.Compare(len(b.secret), len(a.secret)),
			cmp.Compare(a.secret, b.secret),
		)
	})

	out := text
	for _, r := range reps {
		out = strings.ReplaceAll(out, r.secret, r.tag)
	}
	return out, findings, nil
}

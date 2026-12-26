// Package secretscan implements the out-of-process vrn-plugin-secret-scan
// plugin powered by gitleaks/v8 over pkg/pluginapi JSON-RPC 2.0 stdio.
package secretscan

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/rs/zerolog"
	"github.com/zricethezav/gitleaks/v8/detect"
	"github.com/zricethezav/gitleaks/v8/logging"
	"github.com/zricethezav/gitleaks/v8/report"

	"vernier/pkg/pluginapi"
)

//go:embed manifest.json
var manifestJSON []byte

const (
	// CapabilitySecretScan is the capability declared in manifest.json.
	CapabilitySecretScan pluginapi.Capability = "secret.scan"
	// MethodSecretScan scans input text and returns findings without raw secret values.
	MethodSecretScan = "secret/scan"
	// MethodSecretRedact replaces detected secrets with deterministic [REDACTED:<rule_id>] markers.
	MethodSecretRedact = "secret/redact"
)

// Finding describes a detected secret without exposing the raw secret value.
type Finding struct {
	RuleID      string `json:"rule_id"`
	Description string `json:"description,omitempty"`
	StartLine   int    `json:"start_line,omitempty"`
	Redacted    string `json:"redacted,omitempty"`
}

// ScanParams is the JSON-RPC request payload for secret/scan and secret/redact.
type ScanParams struct {
	Text string `json:"text"`
}

// ScanResult is the JSON-RPC response payload for secret/scan.
type ScanResult struct {
	Findings []Finding `json:"findings,omitempty"`
}

// RedactResult is the JSON-RPC response payload for secret/redact.
type RedactResult struct {
	Text     string    `json:"text"`
	Findings []Finding `json:"findings,omitempty"`
}

// LoadManifest parses and validates the embedded Manifest v1 JSON.
func LoadManifest() (pluginapi.Manifest, error) {
	return pluginapi.ParseManifest(manifestJSON)
}

// Scanner wraps a shared gitleaks/v8 detector for out-of-process RPC scanning.
type Scanner struct {
	once    sync.Once
	det     *detect.Detector
	initErr error
}

// NewScanner creates a lazy-initialized gitleaks/v8 Scanner.
func NewScanner() *Scanner {
	return &Scanner{}
}

func (s *Scanner) detector() (*detect.Detector, error) {
	if s == nil {
		return nil, errors.New("secret-scan: nil scanner")
	}
	s.once.Do(func() {
		logging.Logger = zerolog.Nop()
		det, err := detect.NewDetectorDefaultConfig()
		if err != nil {
			s.initErr = fmt.Errorf("init gitleaks detector: %w", err)
			return
		}
		if det == nil {
			s.initErr = errors.New("init gitleaks detector: nil detector")
			return
		}
		s.det = det
	})
	return s.det, s.initErr
}

// Scan detects secrets in text without returning raw secret values.
func (s *Scanner) Scan(ctx context.Context, text string) ([]Finding, error) {
	_, findings, err := s.scanRaw(ctx, text)
	return findings, err
}

// Redact replaces every detected secret in text with [REDACTED:<rule_id>].
func (s *Scanner) Redact(ctx context.Context, text string) (string, []Finding, error) {
	raw, findings, err := s.scanRaw(ctx, text)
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

func (s *Scanner) scanRaw(ctx context.Context, text string) ([]report.Finding, []Finding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil, nil
	}
	det, err := s.detector()
	if err != nil {
		return nil, nil, err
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

// Health verifies that the gitleaks/v8 detector initializes cleanly.
func (s *Scanner) Health(_ context.Context) (pluginapi.HealthResult, error) {
	if _, err := s.detector(); err != nil {
		return pluginapi.HealthResult{
			Status:  pluginapi.HealthStatusUnhealthy,
			Message: err.Error(),
		}, nil
	}
	return pluginapi.HealthResult{
		Status:  pluginapi.HealthStatusOK,
		Details: map[string]any{"engine": "gitleaks/v8"},
	}, nil
}

// NewServer constructs a pluginapi.Server wired with manifest.json, secret/scan, and secret/redact.
func NewServer(scanner *Scanner, opts ...pluginapi.ServerOptions) (*pluginapi.Server, error) {
	if scanner == nil {
		scanner = NewScanner()
	}
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	var srvOpts pluginapi.ServerOptions
	if len(opts) > 0 {
		srvOpts = opts[0]
	}
	if srvOpts.OnHealth == nil {
		srvOpts.OnHealth = scanner.Health
	}
	srv, err := pluginapi.NewServer(manifest, srvOpts)
	if err != nil {
		return nil, err
	}
	if err := srv.Handle(MethodSecretScan, scanner.handleScan); err != nil {
		return nil, err
	}
	if err := srv.Handle(MethodSecretRedact, scanner.handleRedact); err != nil {
		return nil, err
	}
	return srv, nil
}

func (s *Scanner) handleScan(ctx context.Context, raw json.RawMessage) (any, error) {
	var params ScanParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, fmt.Sprintf("invalid secret/scan params: %v", err))
	}
	findings, err := s.Scan(ctx, params.Text)
	if err != nil {
		return nil, err
	}
	return ScanResult{Findings: findings}, nil
}

func (s *Scanner) handleRedact(ctx context.Context, raw json.RawMessage) (any, error) {
	var params ScanParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, fmt.Sprintf("invalid secret/redact params: %v", err))
	}
	redacted, findings, err := s.Redact(ctx, params.Text)
	if err != nil {
		return nil, err
	}
	return RedactResult{Text: redacted, Findings: findings}, nil
}

func formatRedactedTag(ruleID string) string {
	id := strings.TrimSpace(ruleID)
	if id == "" {
		id = "secret"
	}
	return "[REDACTED:" + id + "]"
}

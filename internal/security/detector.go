package security

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// Finding describes a detected secret without exposing the raw secret value.
type Finding struct {
	RuleID      string `json:"rule_id"`
	Description string `json:"description,omitempty"`
	StartLine   int    `json:"start_line,omitempty"`
	Redacted    string `json:"redacted,omitempty"`
}

// SecretDetector scans and redacts secrets in text without leaking raw values in findings.
type SecretDetector interface {
	Scan(ctx context.Context, text string) ([]Finding, error)
	Redact(ctx context.Context, text string) (string, []Finding, error)
}

type secretRule struct {
	id          string
	description string
	pattern     *regexp.Regexp
	secretGroup int // submatch index containing the secret token; 0 means full match
}

type rawMatch struct {
	ruleID      string
	description string
	startLine   int
	startCol    int
	secret      string
}

type builtinDetector struct {
	rules []secretRule
}

var (
	defaultMu          sync.RWMutex
	defaultDetector    SecretDetector
	defaultDetectorErr error
	builtinOnce        sync.Once
	builtinShared      *builtinDetector
)

func compileBuiltinRules() []secretRule {
	return []secretRule{
		{
			id:          "private-key",
			description: "Private Key block",
			pattern:     regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		},
		{
			id:          "github-pat",
			description: "GitHub Personal Access Token",
			pattern:     regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}\b`),
		},
		{
			id:          "github-fine-grained-pat",
			description: "GitHub Fine-Grained Personal Access Token",
			pattern:     regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9]{22}_[A-Za-z0-9]{59}\b`),
		},
		{
			id:          "aws-access-token",
			description: "AWS Access Key ID",
			pattern:     regexp.MustCompile(`\b(?:A3T[A-Z0-9]|AKIA|ASIA|ABIA|ACCA|AGPA|AIDA|AIPA|ANPA|ANVA|APKA|AROA)[A-Z0-9]{16}\b`),
		},
		{
			id:          "anthropic-api-key",
			description: "Anthropic API Key",
			pattern:     regexp.MustCompile(`\bsk-ant-(?:api03|admin01)-[A-Za-z0-9_-]{20,}\b`),
		},
		{
			id:          "openai-api-key",
			description: "OpenAI API Key",
			pattern:     regexp.MustCompile(`\bsk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{20,}\b|\bsk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}\b`),
		},
		{
			id:          "gitlab-pat",
			description: "GitLab Personal Access Token",
			pattern:     regexp.MustCompile(`\b(?:glpat|gldt|glrt|glsoat)-[A-Za-z0-9_-]{20,}\b`),
		},
		{
			id:          "slack-token",
			description: "Slack API Token",
			pattern:     regexp.MustCompile(`\bxox(?:a|b|p|r|s|e)-[0-9A-Za-z-]{10,}\b`),
		},
		{
			id:          "slack-webhook-url",
			description: "Slack Webhook URL",
			pattern:     regexp.MustCompile(`https://hooks\.slack\.com/services/T[A-Z0-9]{8,}/B[A-Z0-9]{8,}/[A-Za-z0-9]{20,}`),
		},
		{
			id:          "stripe-access-token",
			description: "Stripe Live Secret Key",
			pattern:     regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{24,}\b`),
		},
		{
			id:          "gcp-api-key",
			description: "Google API Key",
			pattern:     regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
		},
		{
			id:          "telegram-bot-api-token",
			description: "Telegram Bot API Token",
			pattern:     regexp.MustCompile(`\b[0-9]{8,10}:AA[A-Za-z0-9_-]{33}\b`),
		},
		{
			id:          "huggingface-access-token",
			description: "HuggingFace Access Token",
			pattern:     regexp.MustCompile(`\bhf_[A-Za-z]{34,}\b`),
		},
		{
			id:          "npm-access-token",
			description: "npm Access Token",
			pattern:     regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`),
		},
		{
			id:          "pypi-upload-token",
			description: "PyPI Upload Token",
			pattern:     regexp.MustCompile(`\bpypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{50,}\b`),
		},
		{
			id:          "sendgrid-api-token",
			description: "SendGrid API Key",
			pattern:     regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}\b`),
		},
		{
			id:          "vault-service-token",
			description: "HashiCorp Vault Token",
			pattern:     regexp.MustCompile(`\bhv[sb]\.[A-Za-z0-9_-]{24,}\b`),
		},
		{
			id:          "jwt",
			description: "JSON Web Token",
			pattern:     regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
		},
	}
}

func newBuiltinDetector() *builtinDetector {
	return &builtinDetector{rules: compileBuiltinRules()}
}

func (d *builtinDetector) detectRaw(ctx context.Context, text string) ([]rawMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var matches []rawMatch
	for _, rule := range d.rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		indices := rule.pattern.FindAllStringSubmatchIndex(text, -1)
		for _, loc := range indices {
			g := rule.secretGroup * 2
			if g+1 >= len(loc) || loc[g] < 0 || loc[g+1] <= loc[g] {
				continue
			}
			start, end := loc[g], loc[g+1]
			line, col := byteOffsetToLineCol(text, start)
			matches = append(matches, rawMatch{
				ruleID:      rule.id,
				description: rule.description,
				startLine:   line,
				startCol:    col,
				secret:      text[start:end],
			})
		}
	}
	slices.SortFunc(matches, func(a, b rawMatch) int {
		return cmp.Or(
			cmp.Compare(a.startLine, b.startLine),
			cmp.Compare(a.startCol, b.startCol),
			cmp.Compare(a.ruleID, b.ruleID),
			cmp.Compare(a.description, b.description),
		)
	})
	return matches, nil
}

func (d *builtinDetector) Scan(ctx context.Context, text string) ([]Finding, error) {
	raw, err := d.detectRaw(ctx, text)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	return toFindings(raw), nil
}

func (d *builtinDetector) Redact(ctx context.Context, text string) (string, []Finding, error) {
	raw, err := d.detectRaw(ctx, text)
	if err != nil {
		return "", nil, err
	}
	if len(raw) == 0 {
		return text, nil, nil
	}
	return applyRedactions(text, raw), toFindings(raw), nil
}

func byteOffsetToLineCol(text string, offset int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	prefix := text[:offset]
	line := strings.Count(prefix, "\n") + 1
	lastNL := strings.LastIndexByte(prefix, '\n')
	if lastNL < 0 {
		return line, offset + 1
	}
	return line, offset - lastNL
}

func toFindings(raw []rawMatch) []Finding {
	findings := make([]Finding, 0, len(raw))
	for _, rf := range raw {
		ruleID := strings.TrimSpace(rf.ruleID)
		if ruleID == "" {
			ruleID = "secret"
		}
		findings = append(findings, Finding{
			RuleID:      ruleID,
			Description: strings.TrimSpace(rf.description),
			StartLine:   rf.startLine,
			Redacted:    formatRedactedTag(ruleID),
		})
	}
	return findings
}

func applyRedactions(text string, raw []rawMatch) string {
	type replacement struct {
		secret string
		tag    string
	}
	bySecret := make(map[string]string, len(raw))
	for _, rf := range raw {
		if rf.secret == "" {
			continue
		}
		if _, exists := bySecret[rf.secret]; !exists {
			bySecret[rf.secret] = formatRedactedTag(rf.ruleID)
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
	return out
}

// PluginDetector delegates secret scanning and redaction to an out-of-process
// vrn-plugin-secret-scan binary over NDJSON JSON-RPC 2.0 stdio (ADR-0064).
type PluginDetector struct {
	binaryPath string

	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	nextID atomic.Int64
}

// NewPluginDetector constructs a fail-closed client for an out-of-process secret-scan plugin.
func NewPluginDetector(binaryPath string) (*PluginDetector, error) {
	cleaned := strings.TrimSpace(binaryPath)
	if cleaned == "" {
		return nil, errors.New("secret-scan plugin path is empty")
	}
	return &PluginDetector{binaryPath: cleaned}, nil
}

// Close shuts down the persistent plugin subprocess if running.
func (p *PluginDetector) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.resetLocked()
}

// Scan invokes the out-of-process secret/scan JSON-RPC 2.0 method.
func (p *PluginDetector) Scan(ctx context.Context, text string) ([]Finding, error) {
	var res struct {
		Findings []Finding `json:"findings"`
	}
	if err := p.call(ctx, "secret/scan", map[string]string{"text": text}, &res); err != nil {
		return nil, err
	}
	return res.Findings, nil
}

// Redact invokes the out-of-process secret/redact JSON-RPC 2.0 method.
func (p *PluginDetector) Redact(ctx context.Context, text string) (string, []Finding, error) {
	var res struct {
		Text     string    `json:"text"`
		Findings []Finding `json:"findings"`
	}
	if err := p.call(ctx, "secret/redact", map[string]string{"text": text}, &res); err != nil {
		return "", nil, err
	}
	return res.Text, res.Findings, nil
}

func (p *PluginDetector) call(ctx context.Context, method string, params any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureStartedLocked(); err != nil {
		return err
	}
	if err := p.roundTripLocked(ctx, method, params, out); err != nil {
		_ = p.resetLocked()
		return err
	}
	return nil
}

func (p *PluginDetector) ensureStartedLocked() error {
	if p.cmd != nil && p.stdin != nil && p.stdout != nil {
		return nil
	}
	cmd := exec.Command(p.binaryPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("secret-scan plugin stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("secret-scan plugin stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("start secret-scan plugin %q: %w", p.binaryPath, err)
	}
	p.cmd = cmd
	p.stdin = stdin
	p.stdout = bufio.NewReaderSize(stdoutPipe, 64<<10)

	var initRes json.RawMessage
	initParams := map[string]any{"protocol_version": 1, "config": map[string]any{}}
	if err := p.roundTripLocked(context.Background(), "plugin/initialize", initParams, &initRes); err != nil {
		_ = p.resetLocked()
		return fmt.Errorf("initialize secret-scan plugin: %w", err)
	}
	return nil
}

func (p *PluginDetector) roundTripLocked(ctx context.Context, method string, params any, out any) error {
	id := p.nextID.Add(1)
	req := struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int64  `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal plugin request %s: %w", method, err)
	}
	payload = append(payload, '\n')
	if _, err := p.stdin.Write(payload); err != nil {
		return fmt.Errorf("write plugin request %s: %w", method, err)
	}

	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, rErr := p.stdout.ReadBytes('\n')
		ch <- readResult{line: line, err: rErr}
	}()

	var res readResult
	select {
	case <-ctx.Done():
		return ctx.Err()
	case res = <-ch:
	}
	if res.err != nil {
		return fmt.Errorf("read plugin response %s: %w", method, res.err)
	}

	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(res.line, &envelope); err != nil {
		return fmt.Errorf("decode plugin response %s: %w", method, err)
	}
	if envelope.Error != nil {
		return fmt.Errorf("secret-scan plugin %s error (%d): %s", method, envelope.Error.Code, envelope.Error.Message)
	}
	if out != nil && len(envelope.Result) > 0 {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return fmt.Errorf("decode plugin result %s: %w", method, err)
		}
	}
	return nil
}

func (p *PluginDetector) resetLocked() error {
	var firstErr error
	if p.stdin != nil {
		if err := p.stdin.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		p.stdin = nil
	}
	if p.cmd != nil {
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		_ = p.cmd.Wait()
		p.cmd = nil
	}
	p.stdout = nil
	return firstErr
}

func sharedBuiltinDetector() SecretDetector {
	builtinOnce.Do(func() {
		builtinShared = newBuiltinDetector()
	})
	return builtinShared
}

// SetDefaultDetector configures the process-wide secret detector backend via explicit DI
// (for example, an out-of-process PluginDetector managed by the ADR-0064 plugin registry).
// Passing nil restores the built-in zero-dependency detector.
func SetDefaultDetector(det SecretDetector) {
	defaultMu.Lock()
	defaultDetector = det
	defaultDetectorErr = nil
	defaultMu.Unlock()
}

// ResetDefaultDetector restores the built-in zero-dependency secret detector.
func ResetDefaultDetector() {
	SetDefaultDetector(nil)
}

func getDefaultDetector() (SecretDetector, error) {
	defaultMu.RLock()
	det, err := defaultDetector, defaultDetectorErr
	defaultMu.RUnlock()
	if err != nil {
		return nil, err
	}
	if det != nil {
		return det, nil
	}
	return sharedBuiltinDetector(), nil
}

// ScanString scans text for secrets using the configured secret detector.
// Findings never contain raw secret values.
func ScanString(ctx context.Context, text string) ([]Finding, error) {
	det, err := getDefaultDetector()
	return scanWithDetector(ctx, det, err, text)
}

// HasSecrets reports whether text contains at least one detected secret.
func HasSecrets(ctx context.Context, text string) (bool, []Finding, error) {
	findings, err := ScanString(ctx, text)
	if err != nil {
		return false, nil, err
	}
	return len(findings) > 0, findings, nil
}

// Redact replaces every detected secret in text with a deterministic [REDACTED:<rule_id>] marker.
func Redact(ctx context.Context, text string) (string, []Finding, error) {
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

func scanWithDetector(ctx context.Context, det SecretDetector, initErr error, text string) ([]Finding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	if initErr != nil {
		return nil, initErr
	}
	if det == nil {
		return nil, errors.New("secret detector is not initialized")
	}
	return det.Scan(ctx, text)
}

func redactWithDetector(ctx context.Context, det SecretDetector, initErr error, text string) (string, []Finding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(text) == "" {
		return text, nil, nil
	}
	if initErr != nil {
		return "", nil, initErr
	}
	if det == nil {
		return "", nil, errors.New("secret detector is not initialized")
	}
	return det.Redact(ctx, text)
}

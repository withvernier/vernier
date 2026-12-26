package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

// ErrOutboundSecretBlocked indicates outbound plugin content was blocked because it contained a secret.
var ErrOutboundSecretBlocked = errors.New("plugins: outbound content blocked due to secret detection")

// StageInputFile writes data into a strict 0400 read-only file under <scratchDir>/in/,
// returns its content-addressed pluginapi.FileRef, and returns an idempotent cleanup closure.
func StageInputFile(scratchDir, relName string, data []byte, mimeType string) (pluginapi.FileRef, func(), error) {
	root := strings.TrimSpace(scratchDir)
	if root == "" {
		return pluginapi.FileRef{}, nil, errors.New("plugins gate: scratch directory is required")
	}
	inDir := filepath.Join(filepath.Clean(root), "in")
	if err := os.MkdirAll(inDir, 0o700); err != nil {
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: mkdir staging dir: %w", err)
	}

	safeName := sanitizeStagedFilename(relName)
	nonce, err := randomHexNonce(8)
	if err != nil {
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: generate nonce: %w", err)
	}
	stagedPath := filepath.Join(inDir, nonce+"-"+safeName)

	f, err := os.OpenFile(stagedPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: create staged file: %w", err)
	}
	cleanupPath := func() {
		_ = os.Chmod(stagedPath, 0o600)
		_ = os.Remove(stagedPath)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanupPath()
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: write staged file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanupPath()
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: sync staged file: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanupPath()
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: close staged file: %w", err)
	}
	if err := os.Chmod(stagedPath, 0o400); err != nil {
		cleanupPath()
		return pluginapi.FileRef{}, nil, fmt.Errorf("plugins gate: chmod 0400 staged file: %w", err)
	}

	ref, err := pluginapi.NewFileRef(stagedPath, mimeType)
	if err != nil {
		cleanupPath()
		return pluginapi.FileRef{}, nil, err
	}
	if origBase := sanitizeBaseFilename(relName); origBase != "" {
		ref.Filename = origBase
	}
	var once sync.Once
	return ref, func() { once.Do(cleanupPath) }, nil
}

// SanitizeEgressText enforces Vernier's untrusted-external egress gate on any text
// returned by a plugin: unconditionally strips invisible Unicode, runs AuditText,
// and redacts any detected secrets.
func SanitizeEgressText(raw string) (string, []string) {
	if raw == "" {
		return "", nil
	}
	var warnings []string

	clean, removed := security.StripIngressUnicode(raw)
	if removed > 0 {
		warnings = append(warnings, fmt.Sprintf("egress: stripped %d invisible Unicode rune(s)", removed))
	}

	ctx := context.Background()
	report, auditErr := security.AuditText(ctx, "plugin-egress", clean)
	if auditErr != nil {
		warnings = append(warnings, "egress: security audit error (fail-closed)")
		return "[REDACTED:egress-audit-error]", dedupeStrings(warnings)
	}
	for _, f := range report.Findings {
		warnings = append(warnings, fmt.Sprintf("egress:%s: %s", f.RuleID, f.Description))
	}

	redacted, secretFindings, redactErr := security.Redact(ctx, clean)
	if redactErr != nil {
		warnings = append(warnings, "egress: secret redaction error (fail-closed)")
		return "[REDACTED:egress-detector-error]", dedupeStrings(warnings)
	}
	if len(secretFindings) > 0 {
		clean = redacted
		warnings = append(warnings, fmt.Sprintf("egress: redacted secret(s): %s", security.FormatRuleIDs(secretFindings)))
	}
	return clean, dedupeStrings(warnings)
}

// SanitizeDocumentResult sanitizes every text field of a DocumentExtractResult in place
// and returns all generated security warnings (which are also appended to res.Warnings).
func SanitizeDocumentResult(res *pluginapi.DocumentExtractResult) []string {
	if res == nil {
		return nil
	}
	var warnings []string
	sanitizeInto := func(s *string) {
		clean, w := SanitizeEgressText(*s)
		*s = clean
		warnings = append(warnings, w...)
	}

	sanitizeInto(&res.Title)
	sanitizeInto(&res.Markdown)
	for i := range res.Sections {
		sanitizeInto(&res.Sections[i].Heading)
		sanitizeInto(&res.Sections[i].SectionPath)
		sanitizeInto(&res.Sections[i].Content)
		res.Sections[i].ByteLen = len(res.Sections[i].Content)
	}
	for i := range res.TOC {
		sanitizeInto(&res.TOC[i].Heading)
		sanitizeInto(&res.TOC[i].SectionPath)
	}
	for i := range res.Warnings {
		sanitizeInto(&res.Warnings[i])
	}

	warnings = dedupeStrings(warnings)
	if len(warnings) > 0 {
		res.Warnings = dedupeStrings(append(res.Warnings, warnings...))
	}
	return warnings
}

// SanitizeResearchPapers sanitizes every untrusted text field across returned research
// papers in place and returns deduplicated security warnings.
func SanitizeResearchPapers(papers []pluginapi.ResearchPaper) []string {
	if len(papers) == 0 {
		return nil
	}
	var warnings []string
	sanitizeInto := func(s *string) {
		clean, w := SanitizeEgressText(*s)
		*s = clean
		warnings = append(warnings, w...)
	}

	for i := range papers {
		sanitizeInto(&papers[i].Title)
		sanitizeInto(&papers[i].Venue)
		sanitizeInto(&papers[i].Abstract)
		sanitizeInto(&papers[i].DOI)
		sanitizeInto(&papers[i].URL)
		for j := range papers[i].Authors {
			sanitizeInto(&papers[i].Authors[j])
		}
	}
	return dedupeStrings(warnings)
}

// CheckOutboundCommentSafe blocks outbound comment payloads that contain any detected secret.
func CheckOutboundCommentSafe(body string) error {
	hasSecrets, findings, err := security.HasSecrets(context.Background(), body)
	if err != nil {
		return fmt.Errorf("%w: secret detector unavailable: %w", ErrOutboundSecretBlocked, err)
	}
	if hasSecrets {
		return fmt.Errorf("%w: detected %s", ErrOutboundSecretBlocked, security.FormatRuleIDs(findings))
	}
	return nil
}

// ExtractDocument stages data as a 0400 FileRef, invokes document/extract, and sanitizes egress text.
func (r *Registry) ExtractDocument(ctx context.Context, relPath string, data []byte, maxBytes int64) (*pluginapi.DocumentExtractResult, error) {
	id, err := r.findCapabilityPlugin(pluginapi.CapabilityDocumentExtract)
	if err != nil {
		return nil, err
	}
	var res pluginapi.DocumentExtractResult
	err = r.withPluginWorker(ctx, id, func(callCtx context.Context, w *managedWorker) error {
		ref, cleanup, stageErr := StageInputFile(w.scratchDir, relPath, data, "")
		if stageErr != nil {
			return stageErr
		}
		defer cleanup()
		return w.client.Call(callCtx, pluginapi.MethodDocumentExtract, pluginapi.DocumentExtractParams{File: ref, MaxBytes: maxBytes}, &res)
	})
	if err != nil {
		return nil, err
	}
	SanitizeDocumentResult(&res)
	return &res, nil
}

// SearchResearch invokes research/search and applies untrusted egress sanitization to all papers.
func (r *Registry) SearchResearch(ctx context.Context, params pluginapi.ResearchSearchParams) (pluginapi.ResearchSearchResult, error) {
	var res pluginapi.ResearchSearchResult
	if err := r.callCapability(ctx, pluginapi.CapabilityResearchSearch, pluginapi.MethodResearchSearch, params, &res); err != nil {
		return pluginapi.ResearchSearchResult{}, err
	}
	if warnings := SanitizeResearchPapers(res.Papers); len(warnings) > 0 {
		res.Warnings = dedupeStrings(append(res.Warnings, warnings...))
	}
	return res, nil
}

// FetchResearch invokes research/fetch and applies untrusted egress sanitization to the paper.
func (r *Registry) FetchResearch(ctx context.Context, params pluginapi.ResearchFetchParams) (pluginapi.ResearchFetchResult, error) {
	var res pluginapi.ResearchFetchResult
	if err := r.callCapability(ctx, pluginapi.CapabilityResearchSearch, pluginapi.MethodResearchFetch, params, &res); err != nil {
		return pluginapi.ResearchFetchResult{}, err
	}
	papers := []pluginapi.ResearchPaper{res.Paper}
	if warnings := SanitizeResearchPapers(papers); len(warnings) > 0 {
		res.Warnings = dedupeStrings(append(res.Warnings, warnings...))
	}
	res.Paper = papers[0]
	return res, nil
}

// PublishComment enforces CheckOutboundCommentSafe before invoking comment/publish.
func (r *Registry) PublishComment(ctx context.Context, issue, body, idempotencyKey string) (pluginapi.CommentPublishResult, error) {
	if err := CheckOutboundCommentSafe(body); err != nil {
		return pluginapi.CommentPublishResult{}, err
	}
	var res pluginapi.CommentPublishResult
	params := pluginapi.CommentPublishParams{IssueKey: strings.TrimSpace(issue), Body: body, IdempotencyKey: strings.TrimSpace(idempotencyKey)}
	if err := r.callCapability(ctx, pluginapi.CapabilityCommentPublish, pluginapi.MethodCommentPublish, params, &res); err != nil {
		return pluginapi.CommentPublishResult{}, err
	}
	res.CommentID, _ = SanitizeEgressText(res.CommentID)
	res.URL, _ = SanitizeEgressText(res.URL)
	return res, nil
}

func (r *Registry) callCapability(ctx context.Context, cap pluginapi.Capability, method string, params, out any) error {
	id, err := r.findCapabilityPlugin(cap)
	if err != nil {
		return err
	}
	return r.withPluginWorker(ctx, id, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, method, params, out)
	})
}

func (r *Registry) findCapabilityPlugin(cap pluginapi.Capability) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var candidates []string
	for id, entry := range r.entries {
		if entry.enabled && entry.pin != nil && entry.state != PluginStatePausedDrift &&
			entry.discovered.Manifest != nil && slices.Contains(entry.discovered.Manifest.Capabilities, cap) {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("%w: %s", ErrCapabilityUnavailable, cap)
	}
	slices.Sort(candidates)
	return candidates[0], nil
}

func (r *Registry) withPluginWorker(ctx context.Context, id string, fn func(ctx context.Context, w *managedWorker) error) error {
	pool, err := r.prepareVerifiedPool(id)
	if err != nil {
		return err
	}
	start := time.Now()
	callErr := pool.WithWorker(ctx, fn)
	if errors.Is(callErr, ErrPinMismatch) || errors.Is(callErr, ErrSchemaDrift) || errors.Is(callErr, ErrUnsafeBinary) {
		r.markDrift(id, callErr)
		return callErr
	}
	r.recordTelemetry(id, time.Since(start).Milliseconds(), pool.SandboxMode(), callErr)
	return callErr
}

func (r *Registry) prepareVerifiedPool(id string) (*Pool, error) {
	r.mu.Lock()
	entry, err := r.entryLocked(id)
	if err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if entry.state == PluginStatePausedDrift {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	}
	if !entry.enabled {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrPluginDisabled, id)
	}
	if entry.pin == nil {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrUntrustedPlugin, id)
	}
	binPath, expectedSHA := entry.discovered.BinaryPath, entry.pin.BinarySHA256
	r.mu.Unlock()

	if err := VerifyPinnedBinary(binPath, expectedSHA); err != nil {
		r.markDrift(id, err)
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry.state == PluginStatePausedDrift {
		return nil, fmt.Errorf("%w: %s", ErrPluginDrifted, id)
	}
	if entry.pool != nil {
		return entry.pool, nil
	}
	pool, err := NewPool(PoolConfig{
		Mode: r.opts.DefaultPoolMode, IdleTTL: r.opts.IdleTTL, MaxConcurrency: r.opts.MaxConcurrency,
		StartupTimeout: r.opts.StartupTimeout, RequestTimeout: r.opts.RequestTimeout, ShutdownGrace: r.opts.ShutdownGrace,
		Spawn: func(spawnCtx context.Context) (*managedWorker, error) { return r.spawnPluginWorker(spawnCtx, id) },
	})
	if err != nil {
		return nil, err
	}
	entry.pool = pool
	return pool, nil
}

func (r *Registry) markDrift(id string, cause error) {
	r.mu.Lock()
	entry, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	entry.state, entry.enabled = PluginStatePausedDrift, false
	if cause != nil {
		entry.lastError = cause.Error()
	}
	pool := detachPoolLocked(entry)
	r.mu.Unlock()
	_ = closePoolIfAny(pool)
}

func (r *Registry) recordTelemetry(id string, latencyMS int64, mode SandboxMode, callErr error) {
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[id]
	if !ok {
		return
	}
	entry.latencyMS, entry.lastUsedAt, entry.lastError = latencyMS, &now, ""
	if mode != "" {
		entry.sandboxMode = mode
	}
	if callErr != nil {
		entry.lastError = callErr.Error()
	}
}

func sanitizeStagedFilename(relName string) string {
	base := sanitizeBaseFilename(relName)
	if base == "" {
		return "input.bin"
	}
	return base
}

func sanitizeBaseFilename(relName string) string {
	trimmed := strings.TrimSpace(relName)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	base := filepath.Base(trimmed)
	if base == "" || base == "." || base == ".." {
		return ""
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	if out == "" {
		return ""
	}
	if len(out) > 96 {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ""
		}
		out = out[:96-len(ext)] + ext
	}
	return out
}

func randomHexNonce(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		if item == "" {
			continue
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	return slices.Clip(out)
}

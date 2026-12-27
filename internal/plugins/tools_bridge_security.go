package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/pkg/pluginapi"
)

// WriteApprovalCheck captures the canonical cryptographic binding parameters
// for an agent's write-tool invocation against a human_direct approval record.
type WriteApprovalCheck struct {
	PluginID            string
	ToolName            string
	ToolSchemaSHA256    string
	CanonicalArgsSHA256 string
	BoundApprovalDigest string
	CallerRole          string
}

// WriteApprovalVerifier verifies that an agent's write-tool invocation is backed
// by an active, non-revoked human_direct approval cryptographically bound to
// (plugin_id, tool_name, canonical_args_sha256, tool_schema_sha256).
type WriteApprovalVerifier interface {
	VerifyWriteApproval(ctx context.Context, check WriteApprovalCheck) error
}

// WriteApprovalVerifierFunc adapts a plain function to WriteApprovalVerifier.
type WriteApprovalVerifierFunc func(ctx context.Context, check WriteApprovalCheck) error

// VerifyWriteApproval invokes f(ctx, check).
func (f WriteApprovalVerifierFunc) VerifyWriteApproval(ctx context.Context, check WriteApprovalCheck) error {
	return f(ctx, check)
}

// ToolsBridgeOption configures optional security hooks on ToolsBridge.
type ToolsBridgeOption func(*ToolsBridge)

// WithWriteApprovalVerifier installs a cryptographic WriteApprovalVerifier and
// enables strict fail-closed write-approval enforcement (even when v is nil).
func WithWriteApprovalVerifier(v WriteApprovalVerifier) ToolsBridgeOption {
	return func(b *ToolsBridge) {
		b.approvalVerifier = v
		b.strictWriteApproval = true
	}
}

// WithStrictWriteApproval forces fail-closed rejection of agent write-tool calls
// whenever no WriteApprovalVerifier is configured.
func WithStrictWriteApproval() ToolsBridgeOption {
	return func(b *ToolsBridge) {
		b.strictWriteApproval = true
	}
}

// SetWriteApprovalVerifier installs or replaces the WriteApprovalVerifier on an
// existing ToolsBridge and enables strict fail-closed write-approval enforcement.
func (b *ToolsBridge) SetWriteApprovalVerifier(v WriteApprovalVerifier) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.approvalVerifier = v
	b.strictWriteApproval = true
	b.mu.Unlock()
}

// CanonicalToolArgsSHA256 computes the deterministic SHA-256 digest (64 lowercase hex)
// of a tool call's arguments map. Nil and empty maps normalize to "{}".
func CanonicalToolArgsSHA256(args map[string]any) (string, error) {
	if len(args) == 0 {
		sum := sha256.Sum256([]byte("{}"))
		return hex.EncodeToString(sum[:]), nil
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", fmt.Errorf("marshal canonical tool arguments: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (b *ToolsBridge) enforceWriteToolGate(
	ctx context.Context,
	pluginID, schemaSHA string,
	spec pluginapi.PluginToolSpec,
	params pluginapi.ToolCallParams,
) (pluginapi.ToolCallParams, error) {
	role := strings.ToLower(strings.TrimSpace(params.CallerRole))
	if role == "" {
		role = CallerRoleAgent
	}
	if role != CallerRoleAgent && role != CallerRoleOperator {
		return pluginapi.ToolCallParams{}, fmt.Errorf("%w: unsupported caller_role %q", ErrWriteToolApprovalRequired, params.CallerRole)
	}
	digest := strings.ToLower(strings.TrimSpace(params.BoundApprovalDigest))
	if !spec.ReadOnly && role == CallerRoleAgent {
		if !isValidSHA256Hex(digest) {
			return pluginapi.ToolCallParams{}, fmt.Errorf("%w: tool %q requires 64-hex bound_approval_digest", ErrWriteToolApprovalRequired, spec.Name)
		}
		b.mu.Lock()
		verifier, strict := b.approvalVerifier, b.strictWriteApproval
		b.mu.Unlock()
		if verifier == nil {
			if strict {
				return pluginapi.ToolCallParams{}, fmt.Errorf("%w: write approval verifier is not configured", ErrWriteToolApprovalRequired)
			}
		} else {
			argsSHA, err := CanonicalToolArgsSHA256(params.Arguments)
			if err != nil {
				return pluginapi.ToolCallParams{}, fmt.Errorf("%w: %w", ErrWriteToolApprovalRequired, err)
			}
			err = verifier.VerifyWriteApproval(ctx, WriteApprovalCheck{
				PluginID:            pluginID,
				ToolName:            spec.Name,
				ToolSchemaSHA256:    strings.ToLower(strings.TrimSpace(schemaSHA)),
				CanonicalArgsSHA256: argsSHA,
				BoundApprovalDigest: digest,
				CallerRole:          role,
			})
			if err != nil {
				if errors.Is(err, ErrWriteToolApprovalRequired) {
					return pluginapi.ToolCallParams{}, err
				}
				return pluginapi.ToolCallParams{}, fmt.Errorf("%w: %w", ErrWriteToolApprovalRequired, err)
			}
		}
	}
	out := params
	out.CallerRole = role
	out.BoundApprovalDigest = digest
	return out, nil
}

// verifyAndSanitizeSourceFileRef enforces workerScratch containment (symlink-safe via
// FileRef.OpenVerified / os.OpenRoot), size cap, and SHA-256 verification, then returns
// a sanitized FileRef stripped of arbitrary host filesystem paths.
func verifyAndSanitizeSourceFileRef(ref *pluginapi.FileRef, workerScratch string, maxBytes int64) (*pluginapi.FileRef, []string, error) {
	if ref == nil {
		return nil, nil, nil
	}
	root := strings.TrimSpace(workerScratch)
	if root == "" {
		return nil, nil, fmt.Errorf("%w: worker scratch root unavailable for file_ref", ErrInvalidToolOutput)
	}
	if maxBytes > 0 && ref.SizeBytes > maxBytes {
		return nil, nil, fmt.Errorf("%w: file size %d exceeds max_bytes %d", ErrInvalidToolOutput, ref.SizeBytes, maxBytes)
	}
	relPath, err := verifyFileRefInScratch(ref, root, maxBytes)
	if err != nil {
		return nil, nil, err
	}

	var warnings []string
	cleanRel, relWarn := SanitizeEgressText(relPath)
	warnings = append(warnings, relWarn...)
	cleanMIME, mimeWarn := SanitizeEgressText(strings.TrimSpace(ref.MIMEType))
	warnings = append(warnings, mimeWarn...)
	cleanNameRaw, nameWarn := SanitizeEgressText(ref.Filename)
	warnings = append(warnings, nameWarn...)

	cleanFilename := sanitizeBaseFilename(cleanNameRaw)
	if cleanFilename == "" {
		cleanFilename = sanitizeBaseFilename(filepath.Base(relPath))
	}
	if cleanRel == "" || strings.HasPrefix(cleanRel, "/") || strings.Contains(cleanRel, "..") || strings.ContainsAny(cleanRel, "\\\r\n\x00") {
		cleanRel = cleanFilename
	}

	sanitized := &pluginapi.FileRef{
		Path:      cleanRel,
		SHA256:    ref.SHA256,
		SizeBytes: ref.SizeBytes,
		MIMEType:  cleanMIME,
		Filename:  cleanFilename,
		Extension: strings.ToLower(strings.TrimSpace(ref.Extension)),
	}
	return sanitized, dedupeStrings(warnings), nil
}

func verifyFileRefInScratch(ref *pluginapi.FileRef, workerScratch string, maxBytes int64) (string, error) {
	absRoot, err := filepath.Abs(workerScratch)
	if err != nil {
		return "", fmt.Errorf("%w: resolve worker scratch: %w", ErrInvalidToolOutput, err)
	}
	effectiveRoot := absRoot
	rel, ok := relativePathWithinRoot(absRoot, ref.Path)
	if !ok {
		// Handle OS-level symlinked temp roots (e.g., macOS /var -> /private/var)
		// without resolving symlinks inside the worker scratch itself.
		if evalRoot, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil && evalRoot != absRoot {
			if evalRel, evalOK := relativePathWithinRoot(evalRoot, ref.Path); evalOK {
				effectiveRoot, rel, ok = evalRoot, evalRel, true
			}
		}
	}
	if !ok {
		return "", fmt.Errorf("%w: file_ref path escapes worker scratch", ErrInvalidToolOutput)
	}
	f, err := ref.OpenVerified(effectiveRoot, maxBytes)
	if err != nil {
		return "", fmt.Errorf("%w: file_ref verification failed: %w", ErrInvalidToolOutput, err)
	}
	_ = f.Close()
	return filepath.ToSlash(rel), nil
}

func relativePathWithinRoot(absRoot, targetPath string) (string, bool) {
	rel, err := filepath.Rel(absRoot, targetPath)
	if err != nil || rel == "" || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

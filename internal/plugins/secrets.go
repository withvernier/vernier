package plugins

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"vernier/internal/security"
)

const (
	// redactedSecretTag replaces active plaintext secrets in scrubbed plugin diagnostics.
	redactedSecretTag = "[REDACTED:plugin-secret]"
	// maxSecretsFD3PayloadBytes bounds the JSON payload written over fd:3.
	maxSecretsFD3PayloadBytes = 64 << 10
)

// SecretBox seals and opens plugin secrets using AES-256-GCM bound to canonical
// (project, plugin, field) AAD so ciphertext cannot be transplanted across scopes.
type SecretBox struct {
	cipher *security.SecretCipher
}

// NewSecretBox wraps cipher for plugin secret storage and retrieval.
func NewSecretBox(cipher *security.SecretCipher) (*SecretBox, error) {
	if cipher == nil {
		return nil, security.ErrInvalidSecretKey
	}
	return &SecretBox{cipher: cipher}, nil
}

// SealSecret encrypts plaintext bound to (projectID, pluginID, fieldName).
func (b *SecretBox) SealSecret(projectID, pluginID, fieldName, plaintext string) (security.EncryptedSecret, error) {
	if b == nil || b.cipher == nil {
		return security.EncryptedSecret{}, security.ErrInvalidSecretKey
	}
	aad, err := pluginSecretAAD(projectID, pluginID, fieldName)
	if err != nil {
		return security.EncryptedSecret{}, err
	}
	return b.cipher.Encrypt([]byte(plaintext), aad)
}

// OpenSecret authenticates and decrypts enc bound to (projectID, pluginID, fieldName).
func (b *SecretBox) OpenSecret(projectID, pluginID, fieldName string, enc security.EncryptedSecret) (string, error) {
	if b == nil || b.cipher == nil {
		return "", security.ErrInvalidSecretKey
	}
	aad, err := pluginSecretAAD(projectID, pluginID, fieldName)
	if err != nil {
		return "", err
	}
	plain, err := b.cipher.Decrypt(enc, aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func pluginSecretAAD(projectID, pluginID, fieldName string) ([]byte, error) {
	return security.EncodeCanonicalAAD("v1",
		security.AADField{Key: "scope", Value: "plugin"},
		security.AADField{Key: "project", Value: projectID},
		security.AADField{Key: "plugin", Value: pluginID},
		security.AADField{Key: "field", Value: fieldName},
	)
}

// NewSecretScrubber builds a Replacer that scrubs every active plaintext secret
// value (longest-first to prevent partial-prefix leaks).
func NewSecretScrubber(secrets map[string]string) *strings.Replacer {
	if len(secrets) == 0 {
		return strings.NewReplacer()
	}
	seen := make(map[string]struct{}, len(secrets))
	vals := make([]string, 0, len(secrets))
	for _, v := range secrets {
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		vals = append(vals, v)
	}
	if len(vals) == 0 {
		return strings.NewReplacer()
	}
	slices.SortFunc(vals, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	pairs := make([]string, 0, len(vals)*2)
	for _, v := range vals {
		pairs = append(pairs, v, redactedSecretTag)
	}
	return strings.NewReplacer(pairs...)
}

// ScrubSecretText applies literal secret scrubbing followed by security.Redact
// so neither active plugin secrets nor structured tokens leak into logs or stderr tails.
func ScrubSecretText(ctx context.Context, text string, scrubber *strings.Replacer) string {
	if text == "" {
		return ""
	}
	out := text
	if scrubber != nil {
		out = scrubber.Replace(out)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	redacted, _, err := security.Redact(ctx, out)
	if err != nil {
		return "[REDACTED:detector-error]"
	}
	return redacted
}

// PrepareSecretsFD3 creates an anonymous pipe, asynchronously writes a single-line
// JSON map[string]string payload on the write end and closes it, and returns the
// read end for cmd.ExtraFiles (fd:3 in the child process).
//
// The returned cleanup function closes the parent's read handle and waits for the
// writer goroutine to terminate, guaranteeing zero goroutine or fd leaks.
func PrepareSecretsFD3(secrets map[string]string) (*os.File, func(), error) {
	if len(secrets) == 0 {
		return nil, func() {}, nil
	}
	raw, err := json.Marshal(secrets)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal fd:3 secrets: %w", err)
	}
	if len(raw)+1 > maxSecretsFD3PayloadBytes {
		return nil, nil, fmt.Errorf("plugins: fd:3 secrets payload exceeds %d bytes", maxSecretsFD3PayloadBytes)
	}
	payload := make([]byte, len(raw)+1)
	copy(payload, raw)
	payload[len(raw)] = '\n'
	clear(raw)

	r, w, err := os.Pipe()
	if err != nil {
		clear(payload)
		return nil, nil, fmt.Errorf("create fd:3 pipe: %w", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer clear(payload)
		defer func() { _ = w.Close() }()
		_, _ = w.Write(payload)
	}()

	var closeOnce sync.Once
	cleanup := func() {
		closeOnce.Do(func() {
			_ = r.Close()
		})
		<-done
	}
	return r, cleanup, nil
}

// ReadSecretsFD3 reads a JSON map[string]string payload from fd:3 (for plugin helpers/tests).
func ReadSecretsFD3() (map[string]string, error) {
	if strings.TrimSpace(os.Getenv("VRN_SECRETS_FD")) != "3" {
		return nil, nil
	}
	f := os.NewFile(3, "vrn-secrets-fd3")
	if f == nil {
		return nil, errors.New("plugins: fd:3 unavailable")
	}
	defer f.Close()
	var out map[string]string
	if err := json.NewDecoder(f).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode fd:3 secrets: %w", err)
	}
	return out, nil
}

package plugins

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/renameio/v2"

	"vernier/pkg/pluginapi"
)

var (
	// ErrUntrustedPlugin indicates no approved trust pin exists for a plugin or schema.
	ErrUntrustedPlugin = errors.New("plugins: untrusted plugin (missing pin)")
	// ErrPinMismatch indicates a binary's SHA-256 digest does not match its trust pin.
	ErrPinMismatch = errors.New("plugins: binary sha256 pin mismatch")
	// ErrSchemaDrift indicates a plugin's runtime tool schema digest drifted from its pin.
	ErrSchemaDrift = errors.New("plugins: tool schema sha256 drift")
	// ErrUnsafeBinary indicates a plugin binary path is a symlink, non-regular file, or changed concurrently.
	ErrUnsafeBinary = errors.New("plugins: binary path is not a safe regular file")
)

// TrustPin records operator-approved cryptographic digests for one plugin.
type TrustPin struct {
	PluginID           string `json:"plugin_id"`
	Version            string `json:"version"`
	BinarySHA256       string `json:"binary_sha256"`
	ConfigSchemaSHA256 string `json:"config_schema_sha256,omitempty"`
	ToolSchemaSHA256   string `json:"tool_schema_sha256,omitempty"`
	PermissionsDigest  string `json:"permissions_digest,omitempty"`
}

// Validate checks structural invariants of a TrustPin.
func (p TrustPin) Validate() error {
	id := strings.TrimSpace(p.PluginID)
	if id == "" || strings.ContainsAny(id, "/\\\r\n\x00") || strings.Contains(id, "..") {
		return fmt.Errorf("%w: invalid plugin_id %q", ErrUntrustedPlugin, p.PluginID)
	}
	if !isValidSHA256Hex(p.BinarySHA256) {
		return fmt.Errorf("%w: invalid binary_sha256 for %q", ErrPinMismatch, id)
	}
	if p.ConfigSchemaSHA256 != "" && !isValidSHA256Hex(p.ConfigSchemaSHA256) {
		return fmt.Errorf("%w: invalid config_schema_sha256 for %q", ErrSchemaDrift, id)
	}
	if p.ToolSchemaSHA256 != "" && !isValidSHA256Hex(p.ToolSchemaSHA256) {
		return fmt.Errorf("%w: invalid tool_schema_sha256 for %q", ErrSchemaDrift, id)
	}
	if p.PermissionsDigest != "" && !isValidSHA256Hex(p.PermissionsDigest) {
		return fmt.Errorf("%w: invalid permissions_digest for %q", ErrPinMismatch, id)
	}
	return nil
}

// PinStore persists operator-approved TrustPins in an atomic 0600 JSON file.
type PinStore struct {
	Path string
}

// NewPinStore creates a PinStore backed by path.
func NewPinStore(path string) *PinStore {
	return &PinStore{Path: filepath.Clean(strings.TrimSpace(path))}
}

type pinFilePayload struct {
	Version int        `json:"version"`
	Pins    []TrustPin `json:"pins"`
}

// LoadPins reads all trust pins from disk. Missing files return an empty map.
func (s *PinStore) LoadPins() (map[string]TrustPin, error) {
	if s == nil || s.Path == "" {
		return nil, errors.New("plugins: pin store path is empty")
	}
	fi, err := os.Lstat(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]TrustPin{}, nil
		}
		return nil, fmt.Errorf("stat pin store: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: pin store must be a regular non-symlink file", ErrInsecurePermissions)
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return nil, fmt.Errorf("read pin store: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return map[string]TrustPin{}, nil
	}
	var payload pinFilePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("parse pin store: %w", err)
	}
	if payload.Version != 0 && payload.Version != 1 {
		return nil, fmt.Errorf("unsupported pin store version %d", payload.Version)
	}
	out := make(map[string]TrustPin, len(payload.Pins))
	for _, pin := range payload.Pins {
		pin.PluginID = strings.TrimSpace(pin.PluginID)
		pin.BinarySHA256 = strings.ToLower(strings.TrimSpace(pin.BinarySHA256))
		pin.ConfigSchemaSHA256 = strings.ToLower(strings.TrimSpace(pin.ConfigSchemaSHA256))
		pin.ToolSchemaSHA256 = strings.ToLower(strings.TrimSpace(pin.ToolSchemaSHA256))
		pin.PermissionsDigest = strings.ToLower(strings.TrimSpace(pin.PermissionsDigest))
		if err := pin.Validate(); err != nil {
			return nil, err
		}
		out[pin.PluginID] = pin
	}
	return out, nil
}

// SavePins atomically writes pins to disk with strict 0600 permissions.
func (s *PinStore) SavePins(pins map[string]TrustPin) error {
	if s == nil || s.Path == "" {
		return errors.New("plugins: pin store path is empty")
	}
	list := make([]TrustPin, 0, len(pins))
	for key, pin := range pins {
		if strings.TrimSpace(pin.PluginID) == "" {
			pin.PluginID = key
		}
		pin.PluginID = strings.TrimSpace(pin.PluginID)
		pin.BinarySHA256 = strings.ToLower(strings.TrimSpace(pin.BinarySHA256))
		pin.ConfigSchemaSHA256 = strings.ToLower(strings.TrimSpace(pin.ConfigSchemaSHA256))
		pin.ToolSchemaSHA256 = strings.ToLower(strings.TrimSpace(pin.ToolSchemaSHA256))
		pin.PermissionsDigest = strings.ToLower(strings.TrimSpace(pin.PermissionsDigest))
		if err := pin.Validate(); err != nil {
			return err
		}
		list = append(list, pin)
	}
	slices.SortFunc(list, func(a, b TrustPin) int {
		return strings.Compare(a.PluginID, b.PluginID)
	})
	raw, err := json.MarshalIndent(pinFilePayload{Version: 1, Pins: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal pins: %w", err)
	}
	raw = append(raw, '\n')

	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir pin store dir: %w", err)
	}
	return writeFileAtomic0600(s.Path, raw)
}

func writeFileAtomic0600(targetPath string, data []byte) error {
	if err := renameio.WriteFile(targetPath, data, 0o600, renameio.WithTempDir(filepath.Dir(targetPath))); err != nil {
		return fmt.Errorf("write pin file: %w", err)
	}
	return nil
}

// ComputeFileSHA256 opens path read-only, rejects symlinks and non-regular files,
// verifies os.SameFile before and after hashing (TOCTOU guard), and returns the
// lowercase hex SHA-256 digest.
func ComputeFileSHA256(path string) (string, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" || strings.ContainsAny(cleaned, "\r\n\x00") {
		return "", fmt.Errorf("%w: empty or malformed path", ErrUnsafeBinary)
	}
	beforeInfo, err := os.Lstat(cleaned)
	if err != nil {
		return "", fmt.Errorf("%w: lstat: %w", ErrUnsafeBinary, err)
	}
	if beforeInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: symlinks are forbidden (%s)", ErrUnsafeBinary, cleaned)
	}
	if !beforeInfo.Mode().IsRegular() {
		return "", fmt.Errorf("%w: not a regular file (%s)", ErrUnsafeBinary, cleaned)
	}

	f, err := os.OpenFile(cleaned, os.O_RDONLY, 0)
	if err != nil {
		return "", fmt.Errorf("%w: open: %w", ErrUnsafeBinary, err)
	}
	defer f.Close()

	openedInfo, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%w: fstat: %w", ErrUnsafeBinary, err)
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(beforeInfo, openedInfo) {
		return "", fmt.Errorf("%w: file identity changed during open (%s)", ErrUnsafeBinary, cleaned)
	}

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash binary %s: %w", cleaned, err)
	}

	afterInfo, err := os.Lstat(cleaned)
	if err != nil || afterInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(openedInfo, afterInfo) {
		return "", fmt.Errorf("%w: file changed while hashing (%s)", ErrUnsafeBinary, cleaned)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyPinnedBinary verifies binaryPath against expectedSHA256 using constant-time
// comparison. Fails closed on missing pin, unsafe binary, or digest mismatch.
func VerifyPinnedBinary(binaryPath, expectedSHA256 string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expected == "" {
		return ErrUntrustedPlugin
	}
	if !isValidSHA256Hex(expected) {
		return fmt.Errorf("%w: malformed expected sha256", ErrPinMismatch)
	}
	got, err := ComputeFileSHA256(binaryPath)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return fmt.Errorf("%w: got %s, want %s", ErrPinMismatch, got, expected)
	}
	return nil
}

// VerifyToolSchemaPin verifies a runtime tool schema SHA-256 digest against the
// pinned digest using constant-time comparison. Fails closed on drift or missing pin.
func VerifyToolSchemaPin(gotHash, expectedHash string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedHash))
	if expected == "" {
		return ErrUntrustedPlugin
	}
	got := strings.ToLower(strings.TrimSpace(gotHash))
	if !isValidSHA256Hex(expected) || !isValidSHA256Hex(got) {
		return fmt.Errorf("%w: invalid schema sha256 format", ErrSchemaDrift)
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return fmt.Errorf("%w: got %s, want %s", ErrSchemaDrift, got, expected)
	}
	return nil
}

// VerifyConfigSchemaPin verifies a manifest/config schema SHA-256 digest against the
// pinned ConfigSchemaSHA256 using constant-time comparison. Fails closed on drift or missing pin.
func VerifyConfigSchemaPin(gotHash, expectedHash string) error {
	return VerifyToolSchemaPin(gotHash, expectedHash)
}

// ComputeConfigSchemaSHA256 returns the deterministic SHA-256 digest of a JSON-serializable
// plugin manifest or config schema, kept distinct from runtime tools/list ToolSchemaSHA256.
func ComputeConfigSchemaSHA256(schema any) (string, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return "", fmt.Errorf("marshal config schema: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ComputeToolSchemaSHA256 returns the deterministic SHA-256 digest of a JSON-serializable tool schema.
func ComputeToolSchemaSHA256(schema any) (string, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return "", fmt.Errorf("marshal tool schema: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ComputePermissionsDigest returns a canonical SHA-256 digest for Manifest permissions.
func ComputePermissionsDigest(perms pluginapi.Permissions) (string, error) {
	norm := pluginapi.Permissions{
		Network:    sortedClone(perms.Network),
		FileAccess: sortedClone(perms.FileAccess),
		Secrets:    sortedClone(perms.Secrets),
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return "", fmt.Errorf("marshal permissions: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func sortedClone(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func isValidSHA256Hex(s string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(s))
	if len(trimmed) != 64 {
		return false
	}
	_, err := hex.DecodeString(trimmed)
	return err == nil
}

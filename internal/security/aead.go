package security

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	// SecretKeySize is the required AES-256 key length in bytes.
	SecretKeySize = 32
	// SecretNonceSize is the standard AES-GCM 96-bit nonce length in bytes.
	SecretNonceSize = 12
)

var (
	// ErrMissingMasterKey indicates VRN_MASTER_KEY is empty or unset.
	ErrMissingMasterKey = errors.New("master secret key is not configured")
	// ErrInvalidSecretKey indicates a missing key_id or a key that is not 32 bytes.
	ErrInvalidSecretKey = errors.New("secret key must have a non-empty key_id and a 32-byte AES-256 key")
	// ErrInvalidSecretAAD indicates missing or malformed AAD context fields.
	ErrInvalidSecretAAD = errors.New("invalid secret AAD")
	// ErrUnknownSecretKeyID indicates the sealed secret references a key_id not in the keyring.
	ErrUnknownSecretKeyID = errors.New("unknown secret key_id")
	// ErrSecretDecryptFailed indicates AEAD authentication or decryption failed.
	ErrSecretDecryptFailed = errors.New("secret decryption or authentication failed")
)

// SecretKey binds an immutable key_id to a 32-byte AES-256 key for AEAD sealing.
type SecretKey struct {
	ID  string
	Key []byte
}

// AADField represents one named field in a canonical length-prefixed AAD tuple.
type AADField struct {
	Key   string
	Value string
}

// EncryptedSecret holds an AES-256-GCM sealed payload with key_id and nonce metadata.
type EncryptedSecret struct {
	KeyID      string
	Nonce      []byte
	Ciphertext []byte
}

// SecretCipher seals and opens secrets with AES-256-GCM and supports key_id rotation.
type SecretCipher struct {
	active  SecretKey
	keyring map[string][]byte
}

// NewSecretCipher constructs a cipher with an active encryption key and optional legacy decryption keys.
func NewSecretCipher(active SecretKey, legacy ...SecretKey) (*SecretCipher, error) {
	if err := validateSecretKey(active); err != nil {
		return nil, err
	}
	activeID := strings.TrimSpace(active.ID)
	ring := make(map[string][]byte, 1+len(legacy))
	ring[activeID] = slices.Clone(active.Key)
	for _, k := range legacy {
		if err := validateSecretKey(k); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(k.ID)
		if _, dup := ring[id]; dup {
			return nil, fmt.Errorf("duplicate secret key_id %q", id)
		}
		ring[id] = slices.Clone(k.Key)
	}
	return &SecretCipher{
		active:  SecretKey{ID: activeID, Key: ring[activeID]},
		keyring: ring,
	}, nil
}

// ParseSecretCipherFromEnv parses VRN_MASTER_KEY in "k1:<hex/base64>,k2:<hex/base64>"
// or bare "<hex/base64>" (default key_id) format. The first entry is the active
// encryption key and subsequent entries are legacy decryption keys for rotation.
func ParseSecretCipherFromEnv(rawEnv string) (*SecretCipher, error) {
	trimmed := strings.TrimSpace(rawEnv)
	if trimmed == "" {
		return nil, ErrMissingMasterKey
	}
	var keys []SecretKey
	for _, entry := range strings.Split(trimmed, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		keyID := "default"
		encoded := entry
		if id, val, hasID := strings.Cut(entry, ":"); hasID {
			keyID = strings.TrimSpace(id)
			encoded = strings.TrimSpace(val)
		}
		rawKey, ok := decodeAES256SecretKey(encoded)
		if !ok || keyID == "" {
			return nil, fmt.Errorf("%w: expected 32-byte AES-256 key in hex or base64", ErrInvalidSecretKey)
		}
		keys = append(keys, SecretKey{ID: keyID, Key: rawKey})
	}
	if len(keys) == 0 {
		return nil, ErrMissingMasterKey
	}
	return NewSecretCipher(keys[0], keys[1:]...)
}

// ActiveKeyID returns the identifier of the active encryption key, or "" if c is nil.
func (c *SecretCipher) ActiveKeyID() string {
	if c == nil {
		return ""
	}
	return c.active.ID
}

// HasKeyID reports whether id is present in the cipher keyring.
func (c *SecretCipher) HasKeyID(id string) bool {
	if c == nil {
		return false
	}
	_, ok := c.keyring[strings.TrimSpace(id)]
	return ok
}

// Encrypt seals plaintext under the active key using AES-256-GCM and non-empty AAD.
func (c *SecretCipher) Encrypt(plaintext, aad []byte) (EncryptedSecret, error) {
	if c == nil || len(c.active.Key) != SecretKeySize {
		return EncryptedSecret{}, ErrInvalidSecretKey
	}
	return EncryptSecret(c.active, plaintext, aad)
}

// Decrypt authenticates and opens sealed using the key matching sealed.KeyID and non-empty AAD.
func (c *SecretCipher) Decrypt(sealed EncryptedSecret, aad []byte) ([]byte, error) {
	if c == nil {
		return nil, ErrInvalidSecretKey
	}
	keyID := strings.TrimSpace(sealed.KeyID)
	rawKey, ok := c.keyring[keyID]
	if !ok {
		return nil, ErrUnknownSecretKeyID
	}
	return DecryptSecret(SecretKey{ID: keyID, Key: rawKey}, sealed, aad)
}

// EncryptSecret seals plaintext with key using AES-256-GCM and non-empty AAD bytes.
func EncryptSecret(key SecretKey, plaintext, aad []byte) (EncryptedSecret, error) {
	if err := validateSecretKey(key); err != nil {
		return EncryptedSecret{}, err
	}
	if len(bytes.TrimSpace(aad)) == 0 {
		return EncryptedSecret{}, ErrInvalidSecretAAD
	}
	gcm, err := newAES256GCM(key.Key)
	if err != nil {
		return EncryptedSecret{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return EncryptedSecret{}, fmt.Errorf("generate secret nonce: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)
	return EncryptedSecret{
		KeyID:      strings.TrimSpace(key.ID),
		Nonce:      nonce,
		Ciphertext: ciphertext,
	}, nil
}

// DecryptSecret verifies and decrypts sealed with key and non-empty AAD bytes.
func DecryptSecret(key SecretKey, sealed EncryptedSecret, aad []byte) ([]byte, error) {
	if err := validateSecretKey(key); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sealed.KeyID) != strings.TrimSpace(key.ID) {
		return nil, ErrUnknownSecretKeyID
	}
	if len(bytes.TrimSpace(aad)) == 0 {
		return nil, ErrInvalidSecretAAD
	}
	gcm, err := newAES256GCM(key.Key)
	if err != nil {
		return nil, err
	}
	if len(sealed.Nonce) != gcm.NonceSize() || len(sealed.Ciphertext) < gcm.Overhead() {
		return nil, ErrSecretDecryptFailed
	}
	plain, err := gcm.Open(nil, sealed.Nonce, sealed.Ciphertext, aad)
	if err != nil {
		return nil, ErrSecretDecryptFailed
	}
	return plain, nil
}

// EncodeCanonicalAAD encodes a versioned, collision-resistant, length-prefixed AAD tuple:
// "<version>|<k1>=<len(v1)>:<v1>|<k2>=<len(v2)>:<v2>...".
func EncodeCanonicalAAD(version string, fields ...AADField) ([]byte, error) {
	ver := strings.TrimSpace(version)
	if ver == "" || strings.ContainsAny(ver, "\r\n\x00|=:") || len(fields) == 0 {
		return nil, ErrInvalidSecretAAD
	}
	seen := make(map[string]struct{}, len(fields))
	var b strings.Builder
	b.WriteString(ver)
	for _, f := range fields {
		key := strings.TrimSpace(f.Key)
		val := strings.TrimSpace(f.Value)
		if key == "" || val == "" || strings.ContainsAny(key, "\r\n\x00|=:") || strings.ContainsAny(val, "\r\n\x00") {
			return nil, ErrInvalidSecretAAD
		}
		if _, dup := seen[key]; dup {
			return nil, ErrInvalidSecretAAD
		}
		seen[key] = struct{}{}
		b.WriteByte('|')
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(len(val)))
		b.WriteByte(':')
		b.WriteString(val)
	}
	return []byte(b.String()), nil
}

func newAES256GCM(rawKey []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return nil, ErrInvalidSecretKey
	}
	return cipher.NewGCM(block)
}

func decodeAES256SecretKey(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == SecretKeySize*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == SecretKeySize {
			return b, true
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == SecretKeySize {
			return b, true
		}
	}
	return nil, false
}

func validateSecretKey(k SecretKey) error {
	id := strings.TrimSpace(k.ID)
	if id == "" || strings.ContainsAny(id, "\r\n\x00") || len(k.Key) != SecretKeySize {
		return ErrInvalidSecretKey
	}
	return nil
}

package prpublish

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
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
	ErrInvalidSecretAAD = errors.New("secret AAD requires non-empty actor_id, provider, and host")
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

// SecretAAD binds ciphertext to a specific (actor_id, provider, host) identity tuple.
type SecretAAD struct {
	ActorID  string
	Provider string
	Host     string
}

// EncryptedSecret holds an AES-256-GCM sealed payload with key_id and nonce metadata.
type EncryptedSecret struct {
	KeyID      string
	Nonce      []byte
	Ciphertext []byte
}

// SecretCipher seals and opens actor secrets with AES-256-GCM and supports key_id rotation.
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

// Encrypt seals plaintext under the active key using AES-256-GCM and canonical AAD.
func (c *SecretCipher) Encrypt(plaintext []byte, aad SecretAAD) (EncryptedSecret, error) {
	if c == nil || len(c.active.Key) != SecretKeySize {
		return EncryptedSecret{}, ErrInvalidSecretKey
	}
	return EncryptSecret(c.active, plaintext, aad)
}

// Decrypt authenticates and opens sealed using the key matching sealed.KeyID and canonical AAD.
func (c *SecretCipher) Decrypt(sealed EncryptedSecret, aad SecretAAD) ([]byte, error) {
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

// EncryptSecret seals plaintext with key using AES-256-GCM and AAD=(actor_id, provider, host).
func EncryptSecret(key SecretKey, plaintext []byte, aad SecretAAD) (EncryptedSecret, error) {
	if err := validateSecretKey(key); err != nil {
		return EncryptedSecret{}, err
	}
	aadBytes, err := encodeSecretAAD(aad)
	if err != nil {
		return EncryptedSecret{}, err
	}
	block, err := aes.NewCipher(key.Key)
	if err != nil {
		return EncryptedSecret{}, ErrInvalidSecretKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return EncryptedSecret{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return EncryptedSecret{}, fmt.Errorf("generate secret nonce: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, aadBytes)
	return EncryptedSecret{
		KeyID:      strings.TrimSpace(key.ID),
		Nonce:      nonce,
		Ciphertext: ciphertext,
	}, nil
}

// DecryptSecret verifies and decrypts sealed with key and AAD=(actor_id, provider, host).
func DecryptSecret(key SecretKey, sealed EncryptedSecret, aad SecretAAD) ([]byte, error) {
	if err := validateSecretKey(key); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sealed.KeyID) != strings.TrimSpace(key.ID) {
		return nil, ErrUnknownSecretKeyID
	}
	aadBytes, err := encodeSecretAAD(aad)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key.Key)
	if err != nil {
		return nil, ErrInvalidSecretKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed.Nonce) != gcm.NonceSize() || len(sealed.Ciphertext) < gcm.Overhead() {
		return nil, ErrSecretDecryptFailed
	}
	plain, err := gcm.Open(nil, sealed.Nonce, sealed.Ciphertext, aadBytes)
	if err != nil {
		return nil, ErrSecretDecryptFailed
	}
	return plain, nil
}

func validateSecretKey(k SecretKey) error {
	id := strings.TrimSpace(k.ID)
	if id == "" || strings.ContainsAny(id, "\r\n\x00") || len(k.Key) != SecretKeySize {
		return ErrInvalidSecretKey
	}
	return nil
}

func encodeSecretAAD(aad SecretAAD) ([]byte, error) {
	actor := strings.TrimSpace(aad.ActorID)
	provider := strings.ToLower(strings.TrimSpace(aad.Provider))
	host := strings.ToLower(strings.TrimSpace(aad.Host))
	if actor == "" || provider == "" || host == "" || strings.ContainsAny(actor+provider+host, "\r\n\x00") {
		return nil, ErrInvalidSecretAAD
	}
	return []byte(fmt.Sprintf("v1|actor=%d:%s|provider=%d:%s|host=%d:%s",
		len(actor), actor, len(provider), provider, len(host), host)), nil
}

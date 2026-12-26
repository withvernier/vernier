package prpublish

import (
	"strings"

	"vernier/internal/security"
)

const (
	// SecretKeySize is the required AES-256 key length in bytes.
	SecretKeySize = security.SecretKeySize
	// SecretNonceSize is the standard AES-GCM 96-bit nonce length in bytes.
	SecretNonceSize = security.SecretNonceSize
)

var (
	// ErrMissingMasterKey indicates VRN_MASTER_KEY is empty or unset.
	ErrMissingMasterKey = security.ErrMissingMasterKey
	// ErrInvalidSecretKey indicates a missing key_id or a key that is not 32 bytes.
	ErrInvalidSecretKey = security.ErrInvalidSecretKey
	// ErrInvalidSecretAAD indicates missing or malformed AAD context fields.
	ErrInvalidSecretAAD = security.ErrInvalidSecretAAD
	// ErrUnknownSecretKeyID indicates the sealed secret references a key_id not in the keyring.
	ErrUnknownSecretKeyID = security.ErrUnknownSecretKeyID
	// ErrSecretDecryptFailed indicates AEAD authentication or decryption failed.
	ErrSecretDecryptFailed = security.ErrSecretDecryptFailed
)

// SecretKey binds an immutable key_id to a 32-byte AES-256 key for AEAD sealing.
type SecretKey = security.SecretKey

// SecretAAD binds ciphertext to a specific (actor_id, provider, host) identity tuple.
type SecretAAD struct {
	ActorID  string
	Provider string
	Host     string
}

// EncryptedSecret holds an AES-256-GCM sealed payload with key_id and nonce metadata.
type EncryptedSecret = security.EncryptedSecret

// SecretCipher seals and opens actor secrets with AES-256-GCM and supports key_id rotation.
type SecretCipher struct {
	inner *security.SecretCipher
}

// NewSecretCipher constructs a cipher with an active encryption key and optional legacy decryption keys.
func NewSecretCipher(active SecretKey, legacy ...SecretKey) (*SecretCipher, error) {
	inner, err := security.NewSecretCipher(active, legacy...)
	if err != nil {
		return nil, err
	}
	return &SecretCipher{inner: inner}, nil
}

// ParseSecretCipherFromEnv parses VRN_MASTER_KEY in "k1:<hex/base64>,k2:<hex/base64>"
// or bare "<hex/base64>" (default key_id) format. The first entry is the active
// encryption key and subsequent entries are legacy decryption keys for rotation.
func ParseSecretCipherFromEnv(rawEnv string) (*SecretCipher, error) {
	inner, err := security.ParseSecretCipherFromEnv(rawEnv)
	if err != nil {
		return nil, err
	}
	return &SecretCipher{inner: inner}, nil
}

// Encrypt seals plaintext under the active key using AES-256-GCM and canonical AAD.
func (c *SecretCipher) Encrypt(plaintext []byte, aad SecretAAD) (EncryptedSecret, error) {
	if c == nil || c.inner == nil {
		return EncryptedSecret{}, ErrInvalidSecretKey
	}
	aadBytes, err := encodeSecretAAD(aad)
	if err != nil {
		return EncryptedSecret{}, err
	}
	return c.inner.Encrypt(plaintext, aadBytes)
}

// Decrypt authenticates and opens sealed using the key matching sealed.KeyID and canonical AAD.
func (c *SecretCipher) Decrypt(sealed EncryptedSecret, aad SecretAAD) ([]byte, error) {
	if c == nil || c.inner == nil {
		return nil, ErrInvalidSecretKey
	}
	aadBytes, err := encodeSecretAAD(aad)
	if err != nil {
		return nil, err
	}
	return c.inner.Decrypt(sealed, aadBytes)
}

// EncryptSecret seals plaintext with key using AES-256-GCM and AAD=(actor_id, provider, host).
func EncryptSecret(key SecretKey, plaintext []byte, aad SecretAAD) (EncryptedSecret, error) {
	aadBytes, err := encodeSecretAAD(aad)
	if err != nil {
		return EncryptedSecret{}, err
	}
	return security.EncryptSecret(key, plaintext, aadBytes)
}

// DecryptSecret verifies and decrypts sealed with key and AAD=(actor_id, provider, host).
func DecryptSecret(key SecretKey, sealed EncryptedSecret, aad SecretAAD) ([]byte, error) {
	aadBytes, err := encodeSecretAAD(aad)
	if err != nil {
		return nil, err
	}
	return security.DecryptSecret(key, sealed, aadBytes)
}

func encodeSecretAAD(aad SecretAAD) ([]byte, error) {
	actor := strings.TrimSpace(aad.ActorID)
	provider := strings.ToLower(strings.TrimSpace(aad.Provider))
	host := strings.ToLower(strings.TrimSpace(aad.Host))
	if actor == "" || provider == "" || host == "" {
		return nil, ErrInvalidSecretAAD
	}
	return security.EncodeCanonicalAAD("v1",
		security.AADField{Key: "actor", Value: actor},
		security.AADField{Key: "provider", Value: provider},
		security.AADField{Key: "host", Value: host},
	)
}

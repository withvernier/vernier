package prpublish

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
)

func mustRandomSecretKey(t *testing.T, id string) SecretKey {
	t.Helper()
	raw := make([]byte, SecretKeySize)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return SecretKey{ID: id, Key: raw}
}

func TestAEADSecretRoundTripAndNonceUniqueness(t *testing.T) {
	key := mustRandomSecretKey(t, "k-2026-01")
	aad := SecretAAD{ActorID: "usr:alice", Provider: "gitea", Host: "gitea.corp.local"}
	plaintext := []byte("gitea_scoped_pat_super_secret_value")

	s1, err := EncryptSecret(key, plaintext, aad)
	if err != nil {
		t.Fatalf("EncryptSecret(1): %v", err)
	}
	s2, err := EncryptSecret(key, plaintext, aad)
	if err != nil {
		t.Fatalf("EncryptSecret(2): %v", err)
	}
	if s1.KeyID != key.ID || len(s1.Nonce) != SecretNonceSize || len(s1.Ciphertext) <= len(plaintext) {
		t.Fatalf("unexpected sealed secret shape: key_id=%q nonce=%d ct=%d", s1.KeyID, len(s1.Nonce), len(s1.Ciphertext))
	}
	if bytes.Equal(s1.Nonce, s2.Nonce) || bytes.Equal(s1.Ciphertext, s2.Ciphertext) {
		t.Fatal("expected distinct nonce and ciphertext across independent encryptions")
	}
	if bytes.Contains(s1.Ciphertext, plaintext) {
		t.Fatal("ciphertext must not contain plaintext")
	}

	got, err := DecryptSecret(key, s1, aad)
	if err != nil {
		t.Fatalf("DecryptSecret: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted = %q, want %q", got, plaintext)
	}
}

func TestAEADSecretRejectsTamperWrongAADAndWrongKey(t *testing.T) {
	keyA := mustRandomSecretKey(t, "k1")
	keyB := mustRandomSecretKey(t, "k2")
	aad := SecretAAD{ActorID: "usr:alice", Provider: "github", Host: "github.com"}
	sealed, err := EncryptSecret(keyA, []byte("ghs_token_123"), aad)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}

	tamperedCT := EncryptedSecret{KeyID: sealed.KeyID, Nonce: bytes.Clone(sealed.Nonce), Ciphertext: bytes.Clone(sealed.Ciphertext)}
	tamperedCT.Ciphertext[0] ^= 0xFF
	if _, err := DecryptSecret(keyA, tamperedCT, aad); !errors.Is(err, ErrSecretDecryptFailed) {
		t.Fatalf("tampered ciphertext: got %v, want ErrSecretDecryptFailed", err)
	}

	tamperedNonce := EncryptedSecret{KeyID: sealed.KeyID, Nonce: bytes.Clone(sealed.Nonce), Ciphertext: bytes.Clone(sealed.Ciphertext)}
	tamperedNonce.Nonce[0] ^= 0x01
	if _, err := DecryptSecret(keyA, tamperedNonce, aad); !errors.Is(err, ErrSecretDecryptFailed) {
		t.Fatalf("tampered nonce: got %v, want ErrSecretDecryptFailed", err)
	}

	wrongAADs := []SecretAAD{
		{ActorID: "usr:bob", Provider: "github", Host: "github.com"},
		{ActorID: "usr:alice", Provider: "gitlab", Host: "github.com"},
		{ActorID: "usr:alice", Provider: "github", Host: "ghe.corp.local"},
	}
	for _, bad := range wrongAADs {
		if _, err := DecryptSecret(keyA, sealed, bad); !errors.Is(err, ErrSecretDecryptFailed) {
			t.Fatalf("wrong AAD %+v: got %v, want ErrSecretDecryptFailed", bad, err)
		}
	}

	if _, err := DecryptSecret(keyB, sealed, aad); !errors.Is(err, ErrUnknownSecretKeyID) {
		t.Fatalf("mismatched key_id: got %v, want ErrUnknownSecretKeyID", err)
	}
	wrongKeySameID := SecretKey{ID: keyA.ID, Key: keyB.Key}
	if _, err := DecryptSecret(wrongKeySameID, sealed, aad); !errors.Is(err, ErrSecretDecryptFailed) {
		t.Fatalf("wrong key material: got %v, want ErrSecretDecryptFailed", err)
	}
}

func TestAEADSecretAADDelimiterCollisionResistance(t *testing.T) {
	key := mustRandomSecretKey(t, "k1")
	aad1 := SecretAAD{ActorID: "a|b", Provider: "c", Host: "h"}
	aad2 := SecretAAD{ActorID: "a", Provider: "b|c", Host: "h"}
	sealed, err := EncryptSecret(key, []byte("secret"), aad1)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	if _, err := DecryptSecret(key, sealed, aad2); !errors.Is(err, ErrSecretDecryptFailed) {
		t.Fatalf("expected length-prefixed AAD collision rejection, got %v", err)
	}
}

func TestAEADSecretCipherRotationAndValidation(t *testing.T) {
	oldKey := mustRandomSecretKey(t, "k-old")
	newKey := mustRandomSecretKey(t, "k-new")
	aad := SecretAAD{ActorID: "usr:alice", Provider: "gitea", Host: "git.internal"}

	legacySealed, err := EncryptSecret(oldKey, []byte("old-token"), aad)
	if err != nil {
		t.Fatalf("EncryptSecret old: %v", err)
	}

	cipher, err := NewSecretCipher(newKey, oldKey)
	if err != nil {
		t.Fatalf("NewSecretCipher: %v", err)
	}
	gotLegacy, err := cipher.Decrypt(legacySealed, aad)
	if err != nil || string(gotLegacy) != "old-token" {
		t.Fatalf("decrypt legacy secret = (%q, %v), want old-token", gotLegacy, err)
	}

	freshSealed, err := cipher.Encrypt([]byte("new-token"), aad)
	if err != nil {
		t.Fatalf("Encrypt new: %v", err)
	}
	if freshSealed.KeyID != "k-new" {
		t.Fatalf("fresh KeyID = %q, want k-new", freshSealed.KeyID)
	}
	gotFresh, err := cipher.Decrypt(freshSealed, aad)
	if err != nil || string(gotFresh) != "new-token" {
		t.Fatalf("decrypt fresh secret = (%q, %v), want new-token", gotFresh, err)
	}

	if _, err := NewSecretCipher(SecretKey{ID: "short", Key: []byte("too-short")}); !errors.Is(err, ErrInvalidSecretKey) {
		t.Fatalf("short key: got %v, want ErrInvalidSecretKey", err)
	}
	if _, err := EncryptSecret(newKey, []byte("x"), SecretAAD{ActorID: "", Provider: "gitea", Host: "h"}); !errors.Is(err, ErrInvalidSecretAAD) {
		t.Fatalf("empty AAD actor: got %v, want ErrInvalidSecretAAD", err)
	}
}

func TestParseSecretCipherFromEnvFormatsAndRotation(t *testing.T) {
	for _, empty := range []string{"", "   ", " , , "} {
		if _, err := ParseSecretCipherFromEnv(empty); !errors.Is(err, ErrMissingMasterKey) {
			t.Fatalf("ParseSecretCipherFromEnv(%q): got %v, want ErrMissingMasterKey", empty, err)
		}
	}

	k1 := mustRandomSecretKey(t, "k1")
	k2 := mustRandomSecretKey(t, "k2")
	aad := SecretAAD{ActorID: "usr:alice", Provider: "github", Host: "github.com"}

	// Bare hex key uses "default" key_id.
	bareCipher, err := ParseSecretCipherFromEnv(hex.EncodeToString(k1.Key))
	if err != nil {
		t.Fatalf("ParseSecretCipherFromEnv bare hex: %v", err)
	}
	sealedBare, err := bareCipher.Encrypt([]byte("bare-secret"), aad)
	if err != nil || sealedBare.KeyID != "default" {
		t.Fatalf("bare Encrypt = (%+v, %v), want key_id=default", sealedBare, err)
	}
	if plain, err := bareCipher.Decrypt(sealedBare, aad); err != nil || string(plain) != "bare-secret" {
		t.Fatalf("bare Decrypt = (%q, %v), want bare-secret", plain, err)
	}

	// Bare raw-URL base64 key also decodes cleanly.
	b64Cipher, err := ParseSecretCipherFromEnv(base64.RawURLEncoding.EncodeToString(k1.Key))
	if err != nil {
		t.Fatalf("ParseSecretCipherFromEnv bare base64: %v", err)
	}
	if plain, err := b64Cipher.Decrypt(sealedBare, aad); err != nil || string(plain) != "bare-secret" {
		t.Fatalf("base64 Decrypt = (%q, %v), want bare-secret", plain, err)
	}

	// Multi-key rotation: k2 (hex) active, k1 (base64) legacy.
	oldSealed, err := EncryptSecret(k1, []byte("legacy-token"), aad)
	if err != nil {
		t.Fatalf("EncryptSecret k1: %v", err)
	}
	rotEnv := "k2:" + hex.EncodeToString(k2.Key) + ", k1:" + base64.StdEncoding.EncodeToString(k1.Key)
	rotCipher, err := ParseSecretCipherFromEnv(rotEnv)
	if err != nil {
		t.Fatalf("ParseSecretCipherFromEnv rotation: %v", err)
	}
	if plain, err := rotCipher.Decrypt(oldSealed, aad); err != nil || string(plain) != "legacy-token" {
		t.Fatalf("rotation decrypt legacy = (%q, %v), want legacy-token", plain, err)
	}
	newSealed, err := rotCipher.Encrypt([]byte("fresh-token"), aad)
	if err != nil || newSealed.KeyID != "k2" {
		t.Fatalf("rotation encrypt = (%+v, %v), want key_id=k2", newSealed, err)
	}
	if plain, err := rotCipher.Decrypt(newSealed, aad); err != nil || string(plain) != "fresh-token" {
		t.Fatalf("rotation decrypt fresh = (%q, %v), want fresh-token", plain, err)
	}

	// Invalid entries are rejected.
	badInputs := []string{
		"k1:not-valid-key",
		":" + hex.EncodeToString(k1.Key),
		"k1:" + hex.EncodeToString(k1.Key) + ",k1:" + hex.EncodeToString(k2.Key),
		"k1:" + hex.EncodeToString(k1.Key[:16]),
	}
	for _, bad := range badInputs {
		if _, err := ParseSecretCipherFromEnv(bad); err == nil {
			t.Fatalf("ParseSecretCipherFromEnv(%q) unexpectedly succeeded", bad)
		}
	}
}

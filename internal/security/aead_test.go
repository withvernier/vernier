package security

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

func TestEncodeCanonicalAADFormatAndCollisionResistance(t *testing.T) {
	got, err := EncodeCanonicalAAD("v1",
		AADField{Key: "actor", Value: "usr:alice"},
		AADField{Key: "provider", Value: "github"},
		AADField{Key: "host", Value: "github.com"},
	)
	if err != nil {
		t.Fatalf("EncodeCanonicalAAD: %v", err)
	}
	want := "v1|actor=9:usr:alice|provider=6:github|host=10:github.com"
	if string(got) != want {
		t.Fatalf("EncodeCanonicalAAD = %q, want %q", string(got), want)
	}

	aad1, err := EncodeCanonicalAAD("v1",
		AADField{Key: "plugin", Value: "a|b"},
		AADField{Key: "key", Value: "c"},
	)
	if err != nil {
		t.Fatalf("EncodeCanonicalAAD(1): %v", err)
	}
	aad2, err := EncodeCanonicalAAD("v1",
		AADField{Key: "plugin", Value: "a"},
		AADField{Key: "key", Value: "b|c"},
	)
	if err != nil {
		t.Fatalf("EncodeCanonicalAAD(2): %v", err)
	}
	if bytes.Equal(aad1, aad2) {
		t.Fatalf("expected distinct canonical AAD encodings, both = %q", aad1)
	}

	invalidCases := []struct {
		name    string
		version string
		fields  []AADField
	}{
		{name: "empty version", version: "", fields: []AADField{{Key: "k", Value: "v"}}},
		{name: "version delimiter", version: "v1|x", fields: []AADField{{Key: "k", Value: "v"}}},
		{name: "no fields", version: "v1"},
		{name: "empty key", version: "v1", fields: []AADField{{Key: " ", Value: "v"}}},
		{name: "empty value", version: "v1", fields: []AADField{{Key: "k", Value: " "}}},
		{name: "key delimiter", version: "v1", fields: []AADField{{Key: "k=1", Value: "v"}}},
		{name: "value control char", version: "v1", fields: []AADField{{Key: "k", Value: "v\nx"}}},
		{name: "duplicate key", version: "v1", fields: []AADField{{Key: "k", Value: "v1"}, {Key: "k", Value: "v2"}}},
	}
	for _, tc := range invalidCases {
		if _, err := EncodeCanonicalAAD(tc.version, tc.fields...); !errors.Is(err, ErrInvalidSecretAAD) {
			t.Fatalf("%s: got %v, want ErrInvalidSecretAAD", tc.name, err)
		}
	}
}

func TestSecretCipherRoundTripTamperAndRotation(t *testing.T) {
	oldKey := mustRandomSecretKey(t, "k-old")
	newKey := mustRandomSecretKey(t, "k-new")
	aad, err := EncodeCanonicalAAD("v1",
		AADField{Key: "scope", Value: "plugin"},
		AADField{Key: "plugin", Value: "vrn-plugin-jira"},
		AADField{Key: "field", Value: "api_token"},
	)
	if err != nil {
		t.Fatalf("EncodeCanonicalAAD: %v", err)
	}

	plain := []byte("sample-secret-payload")
	legacySealed, err := EncryptSecret(oldKey, plain, aad)
	if err != nil {
		t.Fatalf("EncryptSecret: %v", err)
	}
	secondSealed, err := EncryptSecret(oldKey, plain, aad)
	if err != nil {
		t.Fatalf("EncryptSecret(2): %v", err)
	}
	if len(legacySealed.Nonce) != SecretNonceSize || bytes.Equal(legacySealed.Nonce, secondSealed.Nonce) {
		t.Fatal("expected unique 12-byte nonces")
	}
	if bytes.Contains(legacySealed.Ciphertext, plain) {
		t.Fatal("ciphertext must not contain plaintext")
	}

	cipher, err := NewSecretCipher(newKey, oldKey)
	if err != nil {
		t.Fatalf("NewSecretCipher: %v", err)
	}
	if cipher.ActiveKeyID() != "k-new" || !cipher.HasKeyID("k-old") || cipher.HasKeyID("k-missing") {
		t.Fatalf("unexpected cipher metadata: active=%q hasOld=%v hasMissing=%v",
			cipher.ActiveKeyID(), cipher.HasKeyID("k-old"), cipher.HasKeyID("k-missing"))
	}

	// Mutating caller key slices must not corrupt cipher internal keyring.
	oldKey.Key[0] ^= 0xFF
	newKey.Key[0] ^= 0xFF

	gotLegacy, err := cipher.Decrypt(legacySealed, aad)
	if err != nil || !bytes.Equal(gotLegacy, plain) {
		t.Fatalf("Decrypt legacy = (%q, %v), want %q", gotLegacy, err, plain)
	}

	freshSealed, err := cipher.Encrypt([]byte("rotated-secret"), aad)
	if err != nil || freshSealed.KeyID != "k-new" {
		t.Fatalf("Encrypt fresh = (%+v, %v), want key_id=k-new", freshSealed, err)
	}
	gotFresh, err := cipher.Decrypt(freshSealed, aad)
	if err != nil || string(gotFresh) != "rotated-secret" {
		t.Fatalf("Decrypt fresh = (%q, %v), want rotated-secret", gotFresh, err)
	}

	// Empty plaintext round-trips cleanly.
	emptySealed, err := cipher.Encrypt(nil, aad)
	if err != nil {
		t.Fatalf("Encrypt empty: %v", err)
	}
	gotEmpty, err := cipher.Decrypt(emptySealed, aad)
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("Decrypt empty = (%q, %v), want empty", gotEmpty, err)
	}

	// Tampered ciphertext, nonce, wrong AAD, unknown key_id, empty AAD are rejected.
	tampered := EncryptedSecret{
		KeyID:      freshSealed.KeyID,
		Nonce:      bytes.Clone(freshSealed.Nonce),
		Ciphertext: bytes.Clone(freshSealed.Ciphertext),
	}
	tampered.Ciphertext[0] ^= 0xAA
	if _, err := cipher.Decrypt(tampered, aad); !errors.Is(err, ErrSecretDecryptFailed) {
		t.Fatalf("tampered ciphertext: got %v, want ErrSecretDecryptFailed", err)
	}

	wrongAAD, _ := EncodeCanonicalAAD("v1",
		AADField{Key: "scope", Value: "plugin"},
		AADField{Key: "plugin", Value: "vrn-plugin-other"},
		AADField{Key: "field", Value: "api_token"},
	)
	if _, err := cipher.Decrypt(freshSealed, wrongAAD); !errors.Is(err, ErrSecretDecryptFailed) {
		t.Fatalf("wrong AAD: got %v, want ErrSecretDecryptFailed", err)
	}
	if _, err := cipher.Decrypt(EncryptedSecret{KeyID: "unknown", Nonce: freshSealed.Nonce, Ciphertext: freshSealed.Ciphertext}, aad); !errors.Is(err, ErrUnknownSecretKeyID) {
		t.Fatalf("unknown key_id: got %v, want ErrUnknownSecretKeyID", err)
	}
	if _, err := cipher.Encrypt([]byte("x"), nil); !errors.Is(err, ErrInvalidSecretAAD) {
		t.Fatalf("empty AAD encrypt: got %v, want ErrInvalidSecretAAD", err)
	}
	if _, err := cipher.Decrypt(freshSealed, []byte("   ")); !errors.Is(err, ErrInvalidSecretAAD) {
		t.Fatalf("empty AAD decrypt: got %v, want ErrInvalidSecretAAD", err)
	}

	var nilCipher *SecretCipher
	if nilCipher.ActiveKeyID() != "" || nilCipher.HasKeyID("k-new") {
		t.Fatal("nil cipher metadata must be empty")
	}
	if _, err := nilCipher.Encrypt([]byte("x"), aad); !errors.Is(err, ErrInvalidSecretKey) {
		t.Fatalf("nil cipher encrypt: got %v, want ErrInvalidSecretKey", err)
	}
	if _, err := nilCipher.Decrypt(freshSealed, aad); !errors.Is(err, ErrInvalidSecretKey) {
		t.Fatalf("nil cipher decrypt: got %v, want ErrInvalidSecretKey", err)
	}
}

func TestParseSecretCipherFromEnv(t *testing.T) {
	for _, empty := range []string{"", "   ", ", ,"} {
		if _, err := ParseSecretCipherFromEnv(empty); !errors.Is(err, ErrMissingMasterKey) {
			t.Fatalf("ParseSecretCipherFromEnv(%q): got %v, want ErrMissingMasterKey", empty, err)
		}
	}

	k1 := mustRandomSecretKey(t, "k1")
	k2 := mustRandomSecretKey(t, "k2")
	aad, _ := EncodeCanonicalAAD("v1", AADField{Key: "scope", Value: "test"})

	bare, err := ParseSecretCipherFromEnv(hex.EncodeToString(k1.Key))
	if err != nil {
		t.Fatalf("bare hex: %v", err)
	}
	sealed, err := bare.Encrypt([]byte("secret-v1"), aad)
	if err != nil || sealed.KeyID != "default" {
		t.Fatalf("bare Encrypt = (%+v, %v), want key_id=default", sealed, err)
	}

	bareB64, err := ParseSecretCipherFromEnv(base64.RawURLEncoding.EncodeToString(k1.Key))
	if err != nil {
		t.Fatalf("bare base64: %v", err)
	}
	if got, err := bareB64.Decrypt(sealed, aad); err != nil || string(got) != "secret-v1" {
		t.Fatalf("bare base64 Decrypt = (%q, %v), want secret-v1", got, err)
	}

	env := "k2:" + hex.EncodeToString(k2.Key) + ", k1:" + base64.StdEncoding.EncodeToString(k1.Key)
	rot, err := ParseSecretCipherFromEnv(env)
	if err != nil {
		t.Fatalf("rotation env: %v", err)
	}
	oldSealed, err := EncryptSecret(k1, []byte("from-k1"), aad)
	if err != nil {
		t.Fatalf("EncryptSecret k1: %v", err)
	}
	if got, err := rot.Decrypt(oldSealed, aad); err != nil || string(got) != "from-k1" {
		t.Fatalf("rotation decrypt k1 = (%q, %v), want from-k1", got, err)
	}
	newSealed, err := rot.Encrypt([]byte("from-k2"), aad)
	if err != nil || newSealed.KeyID != "k2" {
		t.Fatalf("rotation encrypt k2 = (%+v, %v), want key_id=k2", newSealed, err)
	}

	for _, bad := range []string{
		"k1:not-a-key",
		":" + hex.EncodeToString(k1.Key),
		"k1:" + hex.EncodeToString(k1.Key) + ",k1:" + hex.EncodeToString(k2.Key),
		"k1:" + hex.EncodeToString(k1.Key[:16]),
	} {
		if _, err := ParseSecretCipherFromEnv(bad); err == nil {
			t.Fatalf("ParseSecretCipherFromEnv(%q) unexpectedly succeeded", bad)
		}
	}
}

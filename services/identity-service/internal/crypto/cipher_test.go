package crypto

import (
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func newTestKey(t *testing.T) string {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(key)
}

func TestCipherRoundTripAndAAD(t *testing.T) {
	c, err := NewCipher(newTestKey(t), "", "production")
	if err != nil {
		t.Fatalf("NewCipher failed: %v", err)
	}

	aad := "user-123"
	enc1, err := c.Encrypt("JBSWY3DPEHPK3PXP", aad)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if enc1 == "JBSWY3DPEHPK3PXP" {
		t.Fatal("expected encrypted output to differ from plaintext")
	}

	// повторное шифрование того же текста должно давать другой шифротекст из-за случайного nonce
	enc2, err := c.Encrypt("JBSWY3DPEHPK3PXP", aad)
	if err != nil {
		t.Fatalf("second Encrypt failed: %v", err)
	}
	if enc1 == enc2 {
		t.Fatal("expected unique nonces for identical plaintexts")
	}

	dec, err := c.Decrypt(enc1, aad)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if dec != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("Decrypt = %q, want JBSWY3DPEHPK3PXP", dec)
	}

	// неверный AAD должен отклонять расшифровку
	if _, err := c.Decrypt(enc1, "other-user"); err == nil {
		t.Fatal("expected Decrypt to fail with wrong AAD")
	}
}

func TestCipherNegativeCases(t *testing.T) {
	if _, err := NewCipher("", "some-jwt-secret", "production"); err == nil {
		t.Fatal("expected error when TOTP_ENCRYPTION_KEY is empty in production")
	}
	if _, err := NewCipher("not-valid-base64!!!", "", "production"); err == nil {
		t.Fatal("expected error for invalid base64 key")
	}
	shortKey := base64.StdEncoding.EncodeToString(make([]byte, 16))
	if _, err := NewCipher(shortKey, "", "production"); err == nil {
		t.Fatal("expected error for 16-byte key")
	}
	c, err := NewCipher("", "some-jwt-secret", "development")
	if err != nil {
		t.Fatalf("expected dev fallback to succeed, got %v", err)
	}

	if _, err := c.Decrypt("!!!not-base64!!!", "u1"); err == nil {
		t.Fatal("expected error on corrupt base64 ciphertext")
	}
	if _, err := c.Decrypt(base64.StdEncoding.EncodeToString([]byte("short")), "u1"); err == nil {
		t.Fatal("expected error on truncated ciphertext")
	}

	enc, err := c.Encrypt("secret-value", "u1")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(enc)
	raw[len(raw)-1] ^= 0xFF
	if _, err := c.Decrypt(base64.StdEncoding.EncodeToString(raw), "u1"); err == nil {
		t.Fatal("expected error on tampered ciphertext")
	}
}

func TestHMACCodeAndEqual(t *testing.T) {
	c, err := NewCipher(newTestKey(t), "", "production")
	if err != nil {
		t.Fatal(err)
	}

	mac1 := c.HMACCode("challenge-1", "123456")
	mac2 := c.HMACCode("challenge-1", "123456")
	macWrongCode := c.HMACCode("challenge-1", "654321")
	macWrongSubj := c.HMACCode("challenge-2", "123456")

	if !EqualHMAC(mac1, mac2) {
		t.Fatal("expected identical HMACs to match")
	}
	if EqualHMAC(mac1, macWrongCode) {
		t.Fatal("expected different codes to produce different HMACs")
	}
	if EqualHMAC(mac1, macWrongSubj) {
		t.Fatal("expected different subjects to produce different HMACs")
	}
}

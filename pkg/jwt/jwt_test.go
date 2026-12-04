package jwt

import (
	"errors"
	"testing"
	"time"
)

func TestAccessTokenLifecycle(t *testing.T) {
	mgr, err := NewManager("very-secret-key-for-unit-tests-32b", time.Minute)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	beforeMs := time.Now().UTC().UnixMilli()
	token, exp, err := mgr.GenerateAccessToken("user-1", "sess-1", "admin")
	if err != nil {
		t.Fatalf("GenerateAccessToken failed: %v", err)
	}
	if exp.Before(time.Now().UTC()) {
		t.Fatalf("expected future expiration, got %v", exp)
	}

	claims, err := mgr.ValidateAccessToken(token)
	if err != nil {
		t.Fatalf("ValidateAccessToken failed: %v", err)
	}
	if claims.UserID != "user-1" || claims.SessionID != "sess-1" || claims.Role != "admin" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if claims.IssuedAtMs < beforeMs || claims.IssuedAtMs > time.Now().UTC().UnixMilli()+1000 {
		t.Fatalf("unexpected IssuedAtMs: %d (before=%d)", claims.IssuedAtMs, beforeMs)
	}

	// токен, подписанный другим секретом, должен отклоняться
	otherMgr, _ := NewManager("another-secret-key-at-least-32-b!!", time.Minute)
	if _, err := otherMgr.ValidateAccessToken(token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong signature, got %v", err)
	}

	// токен с alg=none должен отклоняться
	unsigned := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJ1c2VyX2lkIjoidTEiLCJzZXNzaW9uX2lkIjoiczEiLCJpc3MiOiJub3RlbHkifQ."
	if _, err := mgr.ValidateAccessToken(unsigned); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for alg=none, got %v", err)
	}
}

func TestValidateExpiredToken(t *testing.T) {
	mgr := &Manager{
		secret:    []byte("very-secret-key-for-unit-tests-32b"),
		accessTTL: -time.Minute,
	}

	token, _, err := mgr.GenerateAccessToken("user-1", "sess-1", "user")
	if err != nil {
		t.Fatalf("GenerateAccessToken failed: %v", err)
	}

	_, err = mgr.ValidateAccessToken(token)
	if !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken, got %v", err)
	}
}

func TestShortSecretRejected(t *testing.T) {
	if _, err := NewManager("short", time.Minute); err == nil {
		t.Fatal("expected error for short jwt secret")
	}
}

func TestRefreshTokenAndHash(t *testing.T) {
	raw1, hash1, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("GenerateRefreshToken failed: %v", err)
	}
	raw2, hash2, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("GenerateRefreshToken failed: %v", err)
	}
	if raw1 == raw2 || hash1 == hash2 {
		t.Fatal("expected unique refresh tokens")
	}
	if HashToken(raw1) != hash1 {
		t.Fatal("HashToken mismatch")
	}
}

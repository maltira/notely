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

	token, exp, err := mgr.GenerateAccessToken("user-1", "sess-1", "Админ")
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
	if claims.UserID != "user-1" || claims.SessionID != "sess-1" || claims.GroupName != "Админ" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestValidateExpiredToken(t *testing.T) {
	mgr := &Manager{
		secret:    []byte("very-secret-key-for-unit-tests-32b"),
		accessTTL: -time.Minute,
	}

	token, _, err := mgr.GenerateAccessToken("user-1", "sess-1", "Пользователь")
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

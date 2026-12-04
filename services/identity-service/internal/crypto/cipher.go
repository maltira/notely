package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Cipher выполняет симметричное шифрование AES-256-GCM (с AAD) и HMAC-SHA256 для одноразовых кодов.
type Cipher struct {
	aead    cipher.AEAD
	hmacKey []byte
}

// NewCipher инициализирует AES-256-GCM из base64-ключа (32 байта); в development допускается вывод из jwtSecret.
func NewCipher(base64Key, jwtSecret, env string) (*Cipher, error) {
	var rawKey []byte
	if strings.TrimSpace(base64Key) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(base64Key))
		if err != nil {
			return nil, fmt.Errorf("decode TOTP_ENCRYPTION_KEY: %w", err)
		}
		if len(decoded) != 32 {
			return nil, fmt.Errorf("TOTP_ENCRYPTION_KEY must decode to 32 bytes, got %d", len(decoded))
		}
		rawKey = decoded
	} else {
		if !strings.EqualFold(env, "development") && !strings.EqualFold(env, "dev") {
			return nil, errors.New("TOTP_ENCRYPTION_KEY is required outside development")
		}
		sum := sha256.Sum256([]byte("notely-totp-dev-v1:" + jwtSecret))
		rawKey = sum[:]
	}

	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init gcm: %w", err)
	}

	hmacKey := sha256.Sum256(append([]byte("notely-otp-hmac-v1:"), rawKey...))
	return &Cipher{aead: aead, hmacKey: hmacKey[:]}, nil
}

// Encrypt шифрует открытую строку с привязкой к AAD (например, userID) и возвращает base64(nonce || ciphertext).
func (c *Cipher) Encrypt(plaintext, aad string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), []byte(aad))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt расшифровывает base64(nonce || ciphertext) с проверкой AAD.
func (c *Cipher) Decrypt(encoded, aad string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext: %w", err)
	}
	nonceSize := c.aead.NonceSize()
	if len(data) < nonceSize {
		return "", errors.New("ciphertext too short")
	}
	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plain, err := c.aead.Open(nil, nonce, ciphertext, []byte(aad))
	if err != nil {
		return "", fmt.Errorf("decrypt ciphertext: %w", err)
	}
	return string(plain), nil
}

// HMACCode вычисляет HMAC-SHA256 для короткого одноразового кода с привязкой к субъекту.
func (c *Cipher) HMACCode(subject, code string) string {
	mac := hmac.New(sha256.New, c.hmacKey)
	mac.Write([]byte(subject))
	mac.Write([]byte{':'})
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

// EqualHMAC выполняет constant-time сравнение двух HMAC-подписей.
func EqualHMAC(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}

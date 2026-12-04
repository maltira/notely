package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	prefix2FAChallenge = "identity:2fa:challenge:"
	prefix2FAAttempts  = "identity:2fa:attempts:"
	prefixTOTPSetup    = "identity:2fa:totp-setup:"
	prefixTOTPUsed     = "identity:2fa:totp-used:"
	prefixEmailEnable  = "identity:2fa:email-enable:"
	prefixEmailDisable = "identity:2fa:email-disable:"
	prefix2FACooldown  = "identity:2fa:cooldown:"
	prefixPwdReset     = "identity:pwd-reset:"
	prefixCacheAccess  = "cache:access:"
	prefixCacheUser    = "cache:user:"
	prefixRevokedSess  = "revoked:session:"
	prefixRevokedUser  = "revoked:user:"
)

type TwoFactorChallenge struct {
	UserID   string `json:"user_id"`
	Method   string `json:"method"`
	CodeHMAC string `json:"code_hmac,omitempty"`
}

type UserRevocation struct {
	RevokedBeforeMs int64  `json:"revoked_before_ms"`
	KeepSessionID   string `json:"keep_session_id,omitempty"`
}

var incrAttemptsScript = redis.NewScript(`
local count = redis.call("INCR", KEYS[1])
if count == 1 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return count
`)

type RedisStore struct {
	rdb *redis.Client
}

func NewRedisStore(rdb *redis.Client) *RedisStore {
	return &RedisStore{rdb: rdb}
}

func (s *RedisStore) Ping(ctx context.Context) error {
	return s.rdb.Ping(ctx).Err()
}

func (s *RedisStore) SaveTwoFactorChallenge(ctx context.Context, challengeID string, ch TwoFactorChallenge, ttl time.Duration) error {
	raw, err := json.Marshal(ch)
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, prefix2FAChallenge+challengeID, raw, ttl).Err()
}

func (s *RedisStore) GetTwoFactorChallenge(ctx context.Context, challengeID string) (*TwoFactorChallenge, error) {
	raw, err := s.rdb.Get(ctx, prefix2FAChallenge+challengeID).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get 2fa challenge: %w", err)
	}
	var ch TwoFactorChallenge
	if err := json.Unmarshal(raw, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// AtomicConsumeChallenge использует GETDEL, чтобы ровно один конкурентный запрос мог списать challenge.
func (s *RedisStore) AtomicConsumeChallenge(ctx context.Context, challengeID string) (bool, error) {
	_, err := s.rdb.GetDel(ctx, prefix2FAChallenge+challengeID).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_ = s.rdb.Del(ctx, prefix2FAAttempts+"challenge:"+challengeID).Err()
	return true, nil
}

func (s *RedisStore) DeleteTwoFactorChallenge(ctx context.Context, challengeID string) error {
	return s.rdb.Del(ctx, prefix2FAChallenge+challengeID, prefix2FAAttempts+"challenge:"+challengeID).Err()
}

// IncrementTwoFactorAttempts увеличивает счётчик неверных попыток и возвращает их число.
func (s *RedisStore) IncrementTwoFactorAttempts(ctx context.Context, scope, id string, ttl time.Duration) (int64, error) {
	key := prefix2FAAttempts + scope + ":" + id
	return incrAttemptsScript.Run(ctx, s.rdb, []string{key}, ttl.Milliseconds()).Int64()
}

// AcquireTwoFactorCooldown ограничивает частоту отправки одноразовых 2FA-кодов (SET NX с TTL).
func (s *RedisStore) AcquireTwoFactorCooldown(ctx context.Context, scope, userID string, ttl time.Duration) (bool, error) {
	return s.rdb.SetNX(ctx, prefix2FACooldown+scope+":"+userID, "1", ttl).Result()
}

// MarkTOTPCodeUsed помечает TOTP-код как использованный (SET NX) на 90с для защиты от replay.
func (s *RedisStore) MarkTOTPCodeUsed(ctx context.Context, userID, code string, ttl time.Duration) (bool, error) {
	return s.rdb.SetNX(ctx, prefixTOTPUsed+userID+":"+code, "1", ttl).Result()
}

func (s *RedisStore) SavePendingTOTPSecret(ctx context.Context, userID, secretEnc string, ttl time.Duration) error {
	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, prefixTOTPSetup+userID, secretEnc, ttl)
	pipe.Del(ctx, prefix2FAAttempts+"totp-enable:"+userID)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisStore) GetPendingTOTPSecret(ctx context.Context, userID string) (string, error) {
	v, err := s.rdb.Get(ctx, prefixTOTPSetup+userID).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *RedisStore) DeletePendingTOTPSecret(ctx context.Context, userID string) error {
	return s.rdb.Del(ctx, prefixTOTPSetup+userID, prefix2FAAttempts+"totp-enable:"+userID).Err()
}

func (s *RedisStore) SaveEmailEnableCode(ctx context.Context, userID, codeHMAC string, ttl time.Duration) error {
	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, prefixEmailEnable+userID, codeHMAC, ttl)
	pipe.Del(ctx, prefix2FAAttempts+"email-enable:"+userID)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisStore) GetEmailEnableCode(ctx context.Context, userID string) (string, error) {
	v, err := s.rdb.Get(ctx, prefixEmailEnable+userID).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *RedisStore) DeleteEmailEnableCode(ctx context.Context, userID string) error {
	return s.rdb.Del(ctx, prefixEmailEnable+userID, prefix2FAAttempts+"email-enable:"+userID).Err()
}

func (s *RedisStore) SaveEmailDisableCode(ctx context.Context, userID, codeHMAC string, ttl time.Duration) error {
	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, prefixEmailDisable+userID, codeHMAC, ttl)
	pipe.Del(ctx, prefix2FAAttempts+"email-disable:"+userID)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisStore) GetEmailDisableCode(ctx context.Context, userID string) (string, error) {
	v, err := s.rdb.Get(ctx, prefixEmailDisable+userID).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *RedisStore) DeleteEmailDisableCode(ctx context.Context, userID string) error {
	return s.rdb.Del(ctx, prefixEmailDisable+userID, prefix2FAAttempts+"email-disable:"+userID).Err()
}

func (s *RedisStore) SavePasswordResetToken(ctx context.Context, tokenHash, userID string, ttl time.Duration) error {
	return s.rdb.Set(ctx, prefixPwdReset+tokenHash, userID, ttl).Err()
}

func (s *RedisStore) ConsumePasswordResetToken(ctx context.Context, tokenHash string) (string, error) {
	v, err := s.rdb.GetDel(ctx, prefixPwdReset+tokenHash).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrNotFound
	}
	return v, err
}

// InvalidateUserCache удаляет кэш доступа и профиля пользователя (используется api-gateway).
func (s *RedisStore) InvalidateUserCache(ctx context.Context, userID string) error {
	return s.rdb.Del(ctx, prefixCacheAccess+userID, prefixCacheUser+userID).Err()
}

// MarkSessionRevoked помечает конкретную сессию отозванной на время жизни access JWT.
func (s *RedisStore) MarkSessionRevoked(ctx context.Context, sessionID string, ttl time.Duration) error {
	return s.rdb.Set(ctx, prefixRevokedSess+sessionID, "1", ttl).Err()
}

// MarkUserSessionsRevoked помечает все access-токены пользователя (выданные до now) отозванными, кроме keepSessionID.
func (s *RedisStore) MarkUserSessionsRevoked(ctx context.Context, userID, keepSessionID string, ttl time.Duration) error {
	raw, err := json.Marshal(UserRevocation{
		RevokedBeforeMs: time.Now().UTC().UnixMilli(),
		KeepSessionID:   keepSessionID,
	})
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, prefixRevokedUser+userID, raw, ttl).Err()
}

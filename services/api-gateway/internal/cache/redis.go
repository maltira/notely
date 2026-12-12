package cache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrInvalidWSTicket = errors.New("invalid or expired ws ticket")

const (
	prefixRateLimit   = "rl:"
	prefixCacheAccess = "cache:access:"
	prefixWSTicket    = "ws:ticket:"
	prefixRevokedSess = "revoked:session:"
	prefixRevokedUser = "revoked:user:"
)

// AccessState кэшируется в Redis и сбрасывается identity-service при бане или смене роли.
type AccessState struct {
	Exists  bool   `json:"exists"`
	IsBlock bool   `json:"is_block"`
	Role    string `json:"role"`
}

type userRevocation struct {
	RevokedBeforeMs int64  `json:"revoked_before_ms"`
	KeepSessionID   string `json:"keep_session_id,omitempty"`
}

// rateLimitScript атомарно инкрементирует счётчик и ставит TTL при первом обращении.
var rateLimitScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
local ttl = redis.call("PTTL", KEYS[1])
return {current, ttl}
`)

type RedisCache struct {
	rdb *redis.Client
}

func NewRedisCache(rdb *redis.Client) *RedisCache {
	return &RedisCache{rdb: rdb}
}

func (c *RedisCache) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

const redisOpTimeout = time.Second

// Allow проверяет и увеличивает счётчик rate limit, возвращая allowed и retryAfter в секундах.
func (c *RedisCache) Allow(ctx context.Context, bucket, subject string, limit int, window time.Duration) (bool, int, error) {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	key := fmt.Sprintf("%s%s:%s", prefixRateLimit, bucket, subject)
	res, err := rateLimitScript.Run(opCtx, c.rdb, []string{key}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return true, 0, fmt.Errorf("run rate limit script: %w", err)
	}
	if len(res) != 2 {
		return true, 0, nil
	}
	current, ttlMs := res[0], res[1]
	if current > int64(limit) {
		retrySec := int((ttlMs + 999) / 1000)
		if retrySec < 1 {
			retrySec = 1
		}
		return false, retrySec, nil
	}
	return true, 0, nil
}

// CheckAccessAndRevocation одним Redis pipeline проверяет отзыв сессии/пользователя и кэш доступа.
// При транспортной ошибке Redis возвращает err, чтобы middleware мог проверить сессию в identity-service.
func (c *RedisCache) CheckAccessAndRevocation(ctx context.Context, userID, sessionID string, tokenIATMs int64) (revoked bool, cached *AccessState, err error) {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	pipe := c.rdb.Pipeline()
	sessCmd := pipe.Exists(opCtx, prefixRevokedSess+sessionID)
	userRevCmd := pipe.Get(opCtx, prefixRevokedUser+userID)
	accessCmd := pipe.Get(opCtx, prefixCacheAccess+userID)
	_, execErr := pipe.Exec(opCtx)

	// redis.Nil в pipeline - нормальное отсутствие ключа, реальные ошибки транспорта пробрасываем наверх
	if execErr != nil && !errors.Is(execErr, redis.Nil) {
		return false, nil, fmt.Errorf("redis access/revocation pipeline: %w", execErr)
	}
	if sessErr := sessCmd.Err(); sessErr != nil && !errors.Is(sessErr, redis.Nil) {
		return false, nil, fmt.Errorf("redis session revocation check: %w", sessErr)
	}
	if userRevErr := userRevCmd.Err(); userRevErr != nil && !errors.Is(userRevErr, redis.Nil) {
		return false, nil, fmt.Errorf("redis user revocation check: %w", userRevErr)
	}

	if sessCmd.Val() > 0 {
		return true, nil, nil
	}
	if userRevCmd.Err() == nil {
		var rev userRevocation
		if uErr := json.Unmarshal([]byte(userRevCmd.Val()), &rev); uErr == nil {
			if rev.KeepSessionID == "" || rev.KeepSessionID != sessionID {
				if tokenIATMs <= rev.RevokedBeforeMs {
					return true, nil, nil
				}
			}
		}
	}

	if accessCmd.Err() == nil {
		var st AccessState
		if uErr := json.Unmarshal([]byte(accessCmd.Val()), &st); uErr == nil {
			cached = &st
		}
	}
	return false, cached, nil
}

func (c *RedisCache) SetAccess(ctx context.Context, userID string, st AccessState, ttl time.Duration) {
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = c.rdb.Set(ctx, prefixCacheAccess+userID, raw, ttl).Err()
}

// WSTicketData хранит привязку одноразового WS-тикета к пользователю и конкретной сессии.
type WSTicketData struct {
	UserID     string `json:"user_id"`
	SessionID  string `json:"session_id"`
	TokenIATMs int64  `json:"token_iat_ms"`
}

// IssueWSTicket создаёт криптостойкий одноразовый тикет на 30 секунд для безопасного WebSocket-подключения.
func (c *RedisCache) IssueWSTicket(ctx context.Context, data WSTicketData, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate ws ticket: %w", err)
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("marshal ws ticket data: %w", err)
	}
	ticket := hex.EncodeToString(raw[:])
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	if err := c.rdb.Set(opCtx, prefixWSTicket+ticket, payload, ttl).Err(); err != nil {
		return "", err
	}
	return ticket, nil
}

// ConsumeWSTicket атомарно извлекает и удаляет одноразовый WS-тикет.
func (c *RedisCache) ConsumeWSTicket(ctx context.Context, ticket string) (WSTicketData, error) {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	v, err := c.rdb.GetDel(opCtx, prefixWSTicket+ticket).Result()
	if errors.Is(err, redis.Nil) {
		return WSTicketData{}, ErrInvalidWSTicket
	}
	if err != nil {
		return WSTicketData{}, err
	}
	var data WSTicketData
	if uErr := json.Unmarshal([]byte(v), &data); uErr != nil || data.UserID == "" {
		return WSTicketData{}, ErrInvalidWSTicket
	}
	return data, nil
}

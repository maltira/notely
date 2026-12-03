package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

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

// Allow проверяет и увеличивает счётчик rate limit, возвращая allowed и retryAfter в секундах.
func (c *RedisCache) Allow(ctx context.Context, bucket, subject string, limit int, window time.Duration) (bool, int, error) {
	key := fmt.Sprintf("%s%s:%s", prefixRateLimit, bucket, subject)
	res, err := rateLimitScript.Run(ctx, c.rdb, []string{key}, window.Milliseconds()).Int64Slice()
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
func (c *RedisCache) CheckAccessAndRevocation(ctx context.Context, userID, sessionID string, tokenIATMs int64) (revoked bool, cached *AccessState) {
	pipe := c.rdb.Pipeline()
	sessCmd := pipe.Exists(ctx, prefixRevokedSess+sessionID)
	userRevCmd := pipe.Get(ctx, prefixRevokedUser+userID)
	accessCmd := pipe.Get(ctx, prefixCacheAccess+userID)
	_, _ = pipe.Exec(ctx)

	if sessCmd.Err() == nil && sessCmd.Val() > 0 {
		return true, nil
	}
	if userRevCmd.Err() == nil {
		var rev userRevocation
		if err := json.Unmarshal([]byte(userRevCmd.Val()), &rev); err == nil {
			if rev.KeepSessionID == "" || rev.KeepSessionID != sessionID {
				if tokenIATMs <= rev.RevokedBeforeMs {
					return true, nil
				}
			}
		}
	}

	if accessCmd.Err() == nil {
		var st AccessState
		if err := json.Unmarshal([]byte(accessCmd.Val()), &st); err == nil {
			cached = &st
		}
	}
	return false, cached
}

func (c *RedisCache) SetAccess(ctx context.Context, userID string, st AccessState, ttl time.Duration) {
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = c.rdb.Set(ctx, prefixCacheAccess+userID, raw, ttl).Err()
}

// IssueWSTicket создаёт одноразовый тикет на 30 секунд для безопасного WebSocket-подключения.
func (c *RedisCache) IssueWSTicket(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	ticket := uuid.NewString()
	if err := c.rdb.Set(ctx, prefixWSTicket+ticket, userID, ttl).Err(); err != nil {
		return "", err
	}
	return ticket, nil
}

// ConsumeWSTicket атомарно извлекает и удаляет одноразовый WS-тикет.
func (c *RedisCache) ConsumeWSTicket(ctx context.Context, ticket string) (string, error) {
	v, err := c.rdb.GetDel(ctx, prefixWSTicket+ticket).Result()
	if errors.Is(err, redis.Nil) {
		return "", errors.New("invalid or expired ws ticket")
	}
	return v, err
}

package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	pkgjwt "github.com/maltira/notely/pkg/jwt"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	"github.com/maltira/notely/services/api-gateway/internal/cache"
)

const (
	CtxUserID    = "user_id"
	CtxSessionID = "session_id"
	CtxRole      = "role"
	CtxTokenIAT  = "token_iat"
)

var validRequestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// AccessCache описывает кэш статусов доступа и отзывов сессий (реализуется cache.RedisCache).
type AccessCache interface {
	CheckAccessAndRevocation(ctx context.Context, userID, sessionID string, tokenIATMs int64) (revoked bool, cached *cache.AccessState, err error)
	SetAccess(ctx context.Context, userID string, st cache.AccessState, ttl time.Duration)
}

// RateLimiter описывает проверку бизнес rate limit (реализуется cache.RedisCache).
type RateLimiter interface {
	Allow(ctx context.Context, bucket, subject string, limit int, window time.Duration) (bool, int, error)
}

// RequestID сохраняет валидный X-Request-ID (от Nginx/клиента) или генерирует новый.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := c.GetHeader("X-Request-ID")
		if !validRequestIDRe.MatchString(reqID) {
			reqID = uuid.NewString()
		}
		ctx := logger.WithRequestID(c.Request.Context(), reqID)
		c.Request = c.Request.WithContext(ctx)
		c.Writer.Header().Set("X-Request-ID", reqID)
		c.Next()
	}
}

// LoggerAndRecovery логирует HTTP-запросы в JSON и перехватывает паники в едином формате ошибок.
func LoggerAndRecovery(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		defer func() {
			if r := recover(); r != nil {
				reqID := logger.RequestIDFromContext(c.Request.Context())
				logger.FromContext(c.Request.Context(), log).Error("http panic recovered",
					slog.String("path", c.Request.URL.Path),
					slog.Any("panic", r),
					slog.String("stack", string(debug.Stack())),
				)
				code, resp := apperr.ToHTTPResponse(apperr.Internal("Внутренняя ошибка сервера", nil), reqID)
				c.AbortWithStatusJSON(code, resp)
			}
		}()

		c.Next()

		logger.FromContext(c.Request.Context(), log).Info("http request",
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.Int("status", c.Writer.Status()),
			slog.String("ip", c.ClientIP()),
			slog.Duration("duration", time.Since(start)),
		)
	}
}

// CORS выставляет заголовки только для разрешённых origin из конфигурации.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	cleaned := cleanList(allowedOrigins)
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && slices.Contains(cleaned, origin) {
			c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
			c.Writer.Header().Set("Vary", "Origin")
			c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
			c.Writer.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID")
			c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			c.Writer.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// CheckOrigin проверяет заголовок Origin (если он передан браузером) против списка разрешённых для защиты от CSRF.
func CheckOrigin(allowedOrigins []string) gin.HandlerFunc {
	cleaned := cleanList(allowedOrigins)
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && !slices.Contains(cleaned, origin) {
			reqID := logger.RequestIDFromContext(c.Request.Context())
			code, resp := apperr.ToHTTPResponse(apperr.PermissionDenied(apperr.ReasonForbidden, "Недопустимый источник запроса"), reqID)
			c.AbortWithStatusJSON(code, resp)
			return
		}
		c.Next()
	}
}

// OptionalAuth мягко парсит Authorization Bearer для per-user rate limiting, не блокируя неавторизованных.
func OptionalAuth(jwtMgr *pkgjwt.Manager) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			tokenStr := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
			if claims, err := jwtMgr.ValidateAccessToken(tokenStr); err == nil {
				setClaimsToContext(c, claims)
			}
		}
		c.Next()
	}
}

// AuthRequired проверяет access JWT из заголовка Authorization: Bearer.
func AuthRequired(jwtMgr *pkgjwt.Manager) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString(CtxUserID) != "" {
			c.Next()
			return
		}

		reqID := logger.RequestIDFromContext(c.Request.Context())
		authHeader := c.GetHeader("Authorization")
		if !strings.HasPrefix(authHeader, "Bearer ") {
			code, resp := apperr.ToHTTPResponse(apperr.Unauthenticated(apperr.ReasonUnauthorized, "Требуется авторизация"), reqID)
			c.AbortWithStatusJSON(code, resp)
			return
		}

		tokenStr := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		claims, err := jwtMgr.ValidateAccessToken(tokenStr)
		if err != nil {
			reason := apperr.ReasonUnauthorized
			msg := "Недействительный токен"
			if errors.Is(err, pkgjwt.ErrExpiredToken) {
				reason = apperr.ReasonTokenExpired
				msg = "Срок действия токена истёк"
			}
			code, resp := apperr.ToHTTPResponse(apperr.Unauthenticated(reason, msg), reqID)
			c.AbortWithStatusJSON(code, resp)
			return
		}

		setClaimsToContext(c, claims)
		c.Next()
	}
}

func setClaimsToContext(c *gin.Context, claims *pkgjwt.Claims) {
	c.Set(CtxUserID, claims.UserID)
	c.Set(CtxSessionID, claims.SessionID)
	c.Set(CtxRole, claims.Role)
	switch {
	case claims.IssuedAtMs > 0:
		c.Set(CtxTokenIAT, claims.IssuedAtMs)
	case claims.IssuedAt != nil:
		c.Set(CtxTokenIAT, claims.IssuedAt.Time.UnixMilli())
	}
}

// AdminOnly разрешает доступ только пользователям с ролью "admin".
func AdminOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := logger.RequestIDFromContext(c.Request.Context())
		if c.GetString(CtxRole) != "admin" {
			code, resp := apperr.ToHTTPResponse(apperr.PermissionDenied(apperr.ReasonForbidden, "Требуются права администратора"), reqID)
			c.AbortWithStatusJSON(code, resp)
			return
		}
		c.Next()
	}
}

// RequireActiveUser проверяет отзыв сессии в Redis и актуальный статус (!is_block) через кэш + identity-service.
// При сбое Redis выполняет fallback-проверку активности сессии напрямую в identity-service (Postgres).
func RequireActiveUser(rds AccessCache, idClient identityv1.IdentityInternalServiceClient, timeout time.Duration, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.GetString(CtxUserID)
		reqID := logger.RequestIDFromContext(c.Request.Context())
		if userID == "" {
			code, resp := apperr.ToHTTPResponse(apperr.Unauthenticated(apperr.ReasonUnauthorized, "Требуется авторизация"), reqID)
			c.AbortWithStatusJSON(code, resp)
			return
		}

		role, err := checkActiveUser(c, rds, idClient, timeout, log)
		if err != nil {
			code, body := apperr.ToHTTPResponse(err, reqID)
			c.AbortWithStatusJSON(code, body)
			return
		}

		c.Set(CtxRole, role)
		c.Next()
	}
}

// OptionalActiveUser для публичных эндпоинтов с опциональной авторизацией (например GET /publications/:id):
// если передан JWT, проверяет отзыв сессии, блокировку и свежую роль; при неактивной сессии сбрасывает viewer в анонима.
func OptionalActiveUser(rds AccessCache, idClient identityv1.IdentityInternalServiceClient, timeout time.Duration, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString(CtxUserID) == "" {
			c.Next()
			return
		}

		role, err := checkActiveUser(c, rds, idClient, timeout, log)
		if err != nil {
			clearAuthContext(c)
			c.Next()
			return
		}

		c.Set(CtxRole, role)
		c.Next()
	}
}

func clearAuthContext(c *gin.Context) {
	c.Set(CtxUserID, "")
	c.Set(CtxSessionID, "")
	c.Set(CtxRole, "")
	c.Set(CtxTokenIAT, int64(0))
}

func checkActiveUser(c *gin.Context, rds AccessCache, idClient identityv1.IdentityInternalServiceClient, timeout time.Duration, log *slog.Logger) (string, error) {
	userID := c.GetString(CtxUserID)
	sessionID := c.GetString(CtxSessionID)
	tokenIAT := c.GetInt64(CtxTokenIAT)

	var st *cache.AccessState
	checkSessionInDB := rds == nil
	if rds != nil {
		revoked, cached, err := rds.CheckAccessAndRevocation(c.Request.Context(), userID, sessionID, tokenIAT)
		if err != nil {
			if log != nil {
				logger.FromContext(c.Request.Context(), log).Warn("redis access/revocation check failed, falling back to identity-service",
					slog.String("user_id", userID),
					slog.String("error", err.Error()),
				)
			}
			checkSessionInDB = true
		} else {
			if revoked {
				return "", apperr.Unauthenticated(apperr.ReasonUnauthorized, "Сессия была завершена")
			}
			st = cached
		}
	}

	if st == nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		req := &identityv1.CheckUserAccessRequest{UserId: userID}
		if checkSessionInDB {
			req.SessionId = sessionID
		}
		resp, err := idClient.CheckUserAccess(ctx, req)
		if err != nil {
			return "", err
		}
		if checkSessionInDB && resp.GetExists() && !resp.GetSessionActive() {
			return "", apperr.Unauthenticated(apperr.ReasonUnauthorized, "Сессия была завершена")
		}
		role := "user"
		if resp.GetRole() == identityv1.UserRole_USER_ROLE_ADMIN {
			role = "admin"
		}
		st = &cache.AccessState{
			Exists:  resp.GetExists(),
			IsBlock: resp.GetIsBlock(),
			Role:    role,
		}
		if rds != nil && !checkSessionInDB && st.Exists {
			rds.SetAccess(c.Request.Context(), userID, *st, 60*time.Second)
		}
	}

	if !st.Exists {
		return "", apperr.Unauthenticated(apperr.ReasonUnauthorized, "Пользователь не найден")
	}
	if st.IsBlock {
		return "", apperr.PermissionDenied(apperr.ReasonUserBlocked, "Пользователь заблокирован")
	}
	return st.Role, nil
}

// UserRateLimit применяет бизнес-лимит по user_id (или IP для неавторизованных) через Redis.
func UserRateLimit(rds RateLimiter, bucket string, limit int, window time.Duration, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rds == nil || limit <= 0 {
			c.Next()
			return
		}

		subject := c.GetString(CtxUserID)
		if subject == "" {
			subject = "ip:" + c.ClientIP()
		} else {
			subject = "u:" + subject
		}

		allowed, retrySec, err := rds.Allow(c.Request.Context(), bucket, subject, limit, window)
		if err != nil {
			logger.FromContext(c.Request.Context(), log).Warn("rate limit check failed, failing open",
				slog.String("bucket", bucket),
				slog.String("error", err.Error()),
			)
			c.Next()
			return
		}
		if !allowed {
			reqID := logger.RequestIDFromContext(c.Request.Context())
			c.Writer.Header().Set("Retry-After", strconv.Itoa(retrySec))
			code, resp := apperr.ToHTTPResponse(apperr.RateLimited("Превышен лимит запросов, попробуйте позже"), reqID)
			c.AbortWithStatusJSON(code, resp)
			return
		}
		c.Next()
	}
}

func cleanList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s := strings.TrimSpace(it); s != "" {
			out = append(out, s)
		}
	}
	return out
}

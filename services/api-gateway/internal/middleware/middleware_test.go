package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/maltira/notely/pkg/apperr"
	pkgjwt "github.com/maltira/notely/pkg/jwt"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	"github.com/maltira/notely/services/api-gateway/internal/cache"
	"google.golang.org/grpc"
)

type fakeInternalClient struct {
	identityv1.IdentityInternalServiceClient
	access        *identityv1.CheckUserAccessResponse
	lastSessionID string
}

func (f *fakeInternalClient) CheckUserAccess(_ context.Context, req *identityv1.CheckUserAccessRequest, _ ...grpc.CallOption) (*identityv1.CheckUserAccessResponse, error) {
	f.lastSessionID = req.GetSessionId()
	return f.access, nil
}

type fakeAccessCache struct {
	revoked bool
	cached  *cache.AccessState
	err     error
}

func (f *fakeAccessCache) CheckAccessAndRevocation(_ context.Context, _, _ string, _ int64) (bool, *cache.AccessState, error) {
	return f.revoked, f.cached, f.err
}

func (f *fakeAccessCache) SetAccess(_ context.Context, _ string, st cache.AccessState, _ time.Duration) {
	cp := st
	f.cached = &cp
}

type fakeRateLimiter struct {
	counts map[string]int
	err    error
}

func (f *fakeRateLimiter) Allow(_ context.Context, bucket, subject string, limit int, _ time.Duration) (bool, int, error) {
	if f.err != nil {
		return true, 0, f.err
	}
	key := bucket + ":" + subject
	f.counts[key]++
	if f.counts[key] > limit {
		return false, 30, nil
	}
	return true, 0, nil
}

func TestAuthAndAdminAndActiveUserMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtMgr, err := pkgjwt.NewManager("gateway-unit-test-secret-32bytes!", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))

	userToken, _, _ := jwtMgr.GenerateAccessToken("u-1", "s-1", "user")
	adminToken, _, _ := jwtMgr.GenerateAccessToken("u-2", "s-2", "admin")

	// 1. Без заголовка Authorization -> 401
	r := gin.New()
	r.Use(RequestID())
	r.GET("/me", AuthRequired(jwtMgr), func(c *gin.Context) { c.Status(http.StatusOK) })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", rec.Code)
	}

	// 2. Обычный пользователь на /admin -> 403
	rAdmin := gin.New()
	rAdmin.Use(RequestID())
	rAdmin.GET("/admin", AuthRequired(jwtMgr), AdminOnly(), func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	rec = httptest.NewRecorder()
	rAdmin.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("regular user on /admin = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec = httptest.NewRecorder()
	rAdmin.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin user on /admin = %d, want 200", rec.Code)
	}

	// 3. Заблокированный пользователь -> 403 USER_BLOCKED
	rBlocked := gin.New()
	rBlocked.Use(RequestID())
	rBlocked.GET("/write", AuthRequired(jwtMgr), RequireActiveUser(nil, &fakeInternalClient{
		access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: true, Role: identityv1.UserRole_USER_ROLE_USER, SessionActive: true},
	}, time.Second, log), func(c *gin.Context) { c.Status(http.StatusOK) })

	req = httptest.NewRequest(http.MethodGet, "/write", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-Request-ID", "req-block-check")
	rec = httptest.NewRecorder()
	rBlocked.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("blocked user status = %d, want 403", rec.Code)
	}
	var body apperr.HTTPResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Reason != apperr.ReasonUserBlocked || body.RequestID != "req-block-check" {
		t.Fatalf("unexpected blocked error body: %+v", body)
	}

	// 4. Отозванная сессия в Redis -> 401 UNAUTHORIZED
	rRevoked := gin.New()
	rRevoked.Use(RequestID())
	rRevoked.GET("/me", AuthRequired(jwtMgr), RequireActiveUser(&fakeAccessCache{revoked: true}, &fakeInternalClient{
		access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: false, Role: identityv1.UserRole_USER_ROLE_USER, SessionActive: true},
	}, time.Second, log), func(c *gin.Context) { c.Status(http.StatusOK) })

	req = httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	rec = httptest.NewRecorder()
	rRevoked.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session status = %d, want 401", rec.Code)
	}

	// 5. При ошибке Redis middleware выполняет fallback в identity-service с session_id и отклоняет неактивную сессию (401)
	idClient := &fakeInternalClient{
		access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: false, Role: identityv1.UserRole_USER_ROLE_USER, SessionActive: false},
	}
	rFallback := gin.New()
	rFallback.Use(RequestID())
	rFallback.GET("/me", AuthRequired(jwtMgr), RequireActiveUser(&fakeAccessCache{err: errors.New("redis down")}, idClient, time.Second, log), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req = httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	rec = httptest.NewRecorder()
	rFallback.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("redis fallback revoked session status = %d, want 401", rec.Code)
	}
	if idClient.lastSessionID != "s-1" {
		t.Fatalf("expected session_id s-1 passed on redis fallback, got %q", idClient.lastSessionID)
	}
}

func TestOptionalAuthPerUserRateLimitAndFailOpen(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtMgr, err := pkgjwt.NewManager("gateway-unit-test-secret-32bytes!", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tok1, _, _ := jwtMgr.GenerateAccessToken("user-1", "s-1", "user")
	tok2, _, _ := jwtMgr.GenerateAccessToken("user-2", "s-2", "user")

	limiter := &fakeRateLimiter{counts: make(map[string]int)}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))

	r := gin.New()
	r.Use(RequestID(), OptionalAuth(jwtMgr), UserRateLimit(limiter, "api", 1, time.Minute, log))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	// user-1: 1-й запрос проходит, 2-й получает 429 с Retry-After
	req1 := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req1.Header.Set("Authorization", "Bearer "+tok1)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req1)
	if rec.Code != http.StatusOK {
		t.Fatalf("user-1 first request = %d, want 200", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req2.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req2)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("user-1 second request = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") != "30" {
		t.Fatalf("Retry-After = %q, want 30", rec.Header().Get("Retry-After"))
	}

	// user-2 с того же IP имеет собственный бакет u:user-2 и проходит
	req3 := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req3.Header.Set("Authorization", "Bearer "+tok2)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req3)
	if rec.Code != http.StatusOK {
		t.Fatalf("user-2 first request = %d, want 200", rec.Code)
	}
	if limiter.counts["api:u:user-1"] != 2 || limiter.counts["api:u:user-2"] != 1 {
		t.Fatalf("unexpected rate limit buckets: %+v", limiter.counts)
	}

	// при ошибке Redis rate limiter работает в режиме fail-open
	limiter.err = errors.New("redis down")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("fail-open status = %d, want 200", rec.Code)
	}
}

func TestCORSAndCheckOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	allowed := []string{" http://localhost:8080 ", "https://notely.app"}

	r := gin.New()
	r.Use(RequestID(), CORS(allowed))
	r.POST("/refresh", CheckOrigin(allowed), func(c *gin.Context) { c.Status(http.StatusOK) })

	// чужой origin -> 403 без ACAO
	req := httptest.NewRequest(http.MethodPost, "/refresh", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin status = %d, want 403", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected ACAO header for foreign origin: %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// разрешённый origin (с пробелами в конфиге) -> 200 с ACAO
	req = httptest.NewRequest(http.MethodPost, "/refresh", nil)
	req.Header.Set("Origin", "http://localhost:8080")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed origin status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:8080" {
		t.Fatalf("ACAO = %q, want http://localhost:8080", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// preflight OPTIONS -> 204
	req = httptest.NewRequest(http.MethodOptions, "/refresh", nil)
	req.Header.Set("Origin", "https://notely.app")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", rec.Code)
	}
}

func TestOptionalActiveUserMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtMgr, err := pkgjwt.NewManager("gateway-unit-test-secret-32bytes!", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	adminToken, _, _ := jwtMgr.GenerateAccessToken("u-admin", "s-1", "admin")

	var gotUserID, gotRole string
	capture := func(c *gin.Context) {
		gotUserID = c.GetString(CtxUserID)
		gotRole = c.GetString(CtxRole)
		c.Status(http.StatusOK)
	}

	// 1. Разжалованный админ (в JWT role=admin, в identity role=user) получает свежую роль "user"
	rDemoted := gin.New()
	rDemoted.Use(RequestID(), OptionalAuth(jwtMgr), OptionalActiveUser(nil, &fakeInternalClient{
		access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: false, Role: identityv1.UserRole_USER_ROLE_USER, SessionActive: true},
	}, time.Second, log))
	rDemoted.GET("/pub", capture)

	req := httptest.NewRequest(http.MethodGet, "/pub", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	rDemoted.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotUserID != "u-admin" || gotRole != "user" {
		t.Fatalf("demoted admin unexpected: code=%d uid=%q role=%q", rec.Code, gotUserID, gotRole)
	}

	// 2. Отозванная сессия сбрасывает viewer в анонима (не отдаёт привилегии)
	rRevoked := gin.New()
	rRevoked.Use(RequestID(), OptionalAuth(jwtMgr), OptionalActiveUser(&fakeAccessCache{revoked: true}, &fakeInternalClient{
		access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: false, Role: identityv1.UserRole_USER_ROLE_ADMIN, SessionActive: true},
	}, time.Second, log))
	rRevoked.GET("/pub", capture)

	req = httptest.NewRequest(http.MethodGet, "/pub", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec = httptest.NewRecorder()
	rRevoked.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotUserID != "" || gotRole != "" {
		t.Fatalf("revoked session must downgrade to anonymous: code=%d uid=%q role=%q", rec.Code, gotUserID, gotRole)
	}

	// 3. Заблокированный пользователь также сбрасывается в анонима
	rBlocked := gin.New()
	rBlocked.Use(RequestID(), OptionalAuth(jwtMgr), OptionalActiveUser(nil, &fakeInternalClient{
		access: &identityv1.CheckUserAccessResponse{Exists: true, IsBlock: true, Role: identityv1.UserRole_USER_ROLE_ADMIN, SessionActive: true},
	}, time.Second, log))
	rBlocked.GET("/pub", capture)

	req = httptest.NewRequest(http.MethodGet, "/pub", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec = httptest.NewRecorder()
	rBlocked.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotUserID != "" || gotRole != "" {
		t.Fatalf("blocked user must downgrade to anonymous: code=%d uid=%q role=%q", rec.Code, gotUserID, gotRole)
	}
}

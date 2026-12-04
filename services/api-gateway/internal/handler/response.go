package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	commonv1 "github.com/maltira/notely/proto/gen/go/common/v1"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
)

const refreshCookieName = "refresh_token"
const refreshCookiePath = "/api/v1/auth"

type UserDTO struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Description     *string   `json:"description,omitempty"`
	AvatarURL       *string   `json:"avatar_url,omitempty"`
	Email           string    `json:"email,omitempty"`
	Role            string    `json:"role"`
	IsBlock         bool      `json:"is_block"`
	TwoFactorMethod string    `json:"two_factor_method,omitempty"`
	LastVisitAt     time.Time `json:"last_visit_at"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type SessionDTO struct {
	ID         string    `json:"id"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	DeviceName string    `json:"device_name"`
	IsCurrent  bool      `json:"is_current"`
	LastUsedAt time.Time `json:"last_used_at"`
	CreatedAt  time.Time `json:"created_at"`
}

type PaginationDTO struct {
	Page       int32 `json:"page"`
	Limit      int32 `json:"limit"`
	Total      int64 `json:"total"`
	TotalPages int32 `json:"total_pages"`
}

func writeError(c *gin.Context, err error) {
	reqID := logger.RequestIDFromContext(c.Request.Context())
	code, resp := apperr.ToHTTPResponse(err, reqID)
	c.JSON(code, resp)
}

func setRefreshCookie(c *gin.Context, rawToken string, expiresAt time.Time, env string) {
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	secure := isSecureRequest(c, env)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(refreshCookieName, rawToken, maxAge, refreshCookiePath, "", secure, true)
}

func clearRefreshCookie(c *gin.Context, env string) {
	secure := isSecureRequest(c, env)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(refreshCookieName, "", -1, refreshCookiePath, "", secure, true)
}

func isSecureRequest(c *gin.Context, env string) bool {
	if c.Request.TLS != nil {
		return true
	}
	if strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		return true
	}
	return !strings.EqualFold(env, "development") && !strings.EqualFold(env, "dev")
}

func clientMetaFromGin(c *gin.Context) *identityv1.ClientMeta {
	return &identityv1.ClientMeta{
		Ip:        c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
	}
}

func parsePagination(c *gin.Context) *commonv1.PaginationRequest {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	return &commonv1.PaginationRequest{
		Page:  int32(page),
		Limit: int32(limit),
	}
}

func grpcCtx(c *gin.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Request.Context(), timeout)
}

func mapRole(r identityv1.UserRole) string {
	if r == identityv1.UserRole_USER_ROLE_ADMIN {
		return "admin"
	}
	return "user"
}

func toProtoRole(r string) (identityv1.UserRole, bool) {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "user":
		return identityv1.UserRole_USER_ROLE_USER, true
	case "admin":
		return identityv1.UserRole_USER_ROLE_ADMIN, true
	default:
		return identityv1.UserRole_USER_ROLE_UNSPECIFIED, false
	}
}

func mapUser(u *identityv1.User, includePrivate bool) UserDTO {
	dto := UserDTO{
		ID:          u.GetId(),
		Name:        u.GetName(),
		Description: u.Description,
		AvatarURL:   u.AvatarUrl,
		Role:        mapRole(u.GetRole()),
		IsBlock:     u.GetIsBlock(),
		LastVisitAt: u.GetLastVisitAt().AsTime(),
		CreatedAt:   u.GetCreatedAt().AsTime(),
		UpdatedAt:   u.GetUpdatedAt().AsTime(),
	}
	if includePrivate {
		dto.Email = u.GetEmail()
		dto.TwoFactorMethod = map2FA(u.GetTwoFactorMethod())
	}
	return dto
}

func mapPagination(p *commonv1.PaginationResponse) PaginationDTO {
	if p == nil {
		return PaginationDTO{}
	}
	return PaginationDTO{
		Page:       p.GetPage(),
		Limit:      p.GetLimit(),
		Total:      p.GetTotal(),
		TotalPages: p.GetTotalPages(),
	}
}

func map2FA(m identityv1.TwoFactorMethod) string {
	switch m {
	case identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_EMAIL:
		return "email"
	case identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_TOTP:
		return "totp"
	default:
		return "none"
	}
}

func toProto2FA(m string) identityv1.TwoFactorMethod {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "email":
		return identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_EMAIL
	case "totp":
		return identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_TOTP
	default:
		return identityv1.TwoFactorMethod_TWO_FACTOR_METHOD_NONE
	}
}

package handler

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/maltira/notely/pkg/apperr"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type AuthHandler struct {
	identity identityv1.IdentityServiceClient
	timeout  time.Duration
	env      string
}

func NewAuthHandler(identity identityv1.IdentityServiceClient, timeout time.Duration, env string) *AuthHandler {
	return &AuthHandler{identity: identity, timeout: timeout, env: env}
}

type registerReq struct {
	Name     string `json:"name" binding:"required"`
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func (h *AuthHandler) Register(c *gin.Context) {
	var req registerReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Переданы некорректные данные"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.Register(ctx, &identityv1.RegisterRequest{
		Name:     req.Name,
		Email:    req.Email,
		Password: req.Password,
		Client:   clientMetaFromGin(c),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	setRefreshCookie(c, resp.GetTokens().GetRefreshToken(), resp.GetTokens().GetRefreshExpiresAt().AsTime(), h.env)
	c.JSON(http.StatusCreated, gin.H{
		"user":              mapUser(resp.GetUser(), true),
		"access_token":      resp.GetTokens().GetAccessToken(),
		"access_expires_at": resp.GetTokens().GetAccessExpiresAt().AsTime(),
	})
}

type loginReq struct {
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req loginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите email и пароль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.Login(ctx, &identityv1.LoginRequest{
		Email:    req.Email,
		Password: req.Password,
		Client:   clientMetaFromGin(c),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	if resp.GetTwoFactorRequired() {
		c.JSON(http.StatusOK, gin.H{
			"two_factor_required": true,
			"challenge_id":        resp.GetChallengeId(),
			"two_factor_method":   map2FA(resp.GetTwoFactorMethod()),
		})
		return
	}

	setRefreshCookie(c, resp.GetTokens().GetRefreshToken(), resp.GetTokens().GetRefreshExpiresAt().AsTime(), h.env)
	c.JSON(http.StatusOK, gin.H{
		"two_factor_required": false,
		"user":                mapUser(resp.GetUser(), true),
		"access_token":        resp.GetTokens().GetAccessToken(),
		"access_expires_at":   resp.GetTokens().GetAccessExpiresAt().AsTime(),
	})
}

type verify2FAReq struct {
	ChallengeID string `json:"challenge_id" binding:"required"`
	Code        string `json:"code" binding:"required"`
}

func (h *AuthHandler) VerifyTwoFactor(c *gin.Context) {
	var req verify2FAReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidTwoFactorCode, "Укажите challenge_id и код"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.VerifyTwoFactor(ctx, &identityv1.VerifyTwoFactorRequest{
		ChallengeId: req.ChallengeID,
		Code:        req.Code,
		Client:      clientMetaFromGin(c),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	setRefreshCookie(c, resp.GetTokens().GetRefreshToken(), resp.GetTokens().GetRefreshExpiresAt().AsTime(), h.env)
	c.JSON(http.StatusOK, gin.H{
		"user":              mapUser(resp.GetUser(), true),
		"access_token":      resp.GetTokens().GetAccessToken(),
		"access_expires_at": resp.GetTokens().GetAccessExpiresAt().AsTime(),
	})
}

func (h *AuthHandler) Refresh(c *gin.Context) {
	rawRefresh, err := c.Cookie(refreshCookieName)
	if err != nil || rawRefresh == "" {
		writeError(c, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Refresh-токен отсутствует"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.Refresh(ctx, &identityv1.RefreshRequest{
		RefreshToken: rawRefresh,
		Client:       clientMetaFromGin(c),
	})
	if err != nil {
		// очищаем cookie только при отказе аутентификации/блокировке, но не при временном 503 или таймауте
		if st, ok := status.FromError(err); ok {
			if st.Code() == codes.Unauthenticated || st.Code() == codes.PermissionDenied {
				clearRefreshCookie(c, h.env)
			}
		}
		writeError(c, err)
		return
	}

	setRefreshCookie(c, resp.GetTokens().GetRefreshToken(), resp.GetTokens().GetRefreshExpiresAt().AsTime(), h.env)
	c.JSON(http.StatusOK, gin.H{
		"user":              mapUser(resp.GetUser(), true),
		"access_token":      resp.GetTokens().GetAccessToken(),
		"access_expires_at": resp.GetTokens().GetAccessExpiresAt().AsTime(),
	})
}

func (h *AuthHandler) Logout(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	_, err := h.identity.Logout(ctx, &identityv1.LogoutRequest{
		UserId:    c.GetString(middleware.CtxUserID),
		SessionId: c.GetString(middleware.CtxSessionID),
	})
	clearRefreshCookie(c, h.env)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Выход выполнен"})
}

func (h *AuthHandler) Status(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.GetProfile(ctx, &identityv1.GetProfileRequest{
		UserId: c.GetString(middleware.CtxUserID),
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user": mapUser(resp.GetUser(), true),
	})
}

type passwordResetRequestReq struct {
	Email string `json:"email" binding:"required"`
}

func (h *AuthHandler) RequestPasswordReset(c *gin.Context) {
	var req passwordResetRequestReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите email"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.RequestPasswordReset(ctx, &identityv1.RequestPasswordResetRequest{
		Email: req.Email,
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Если аккаунт существует, инструкция отправлена на почту"})
}

type passwordResetConfirmReq struct {
	Token       string `json:"token" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}

func (h *AuthHandler) ConfirmPasswordReset(c *gin.Context) {
	var req passwordResetConfirmReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите токен и новый пароль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.ConfirmPasswordReset(ctx, &identityv1.ConfirmPasswordResetRequest{
		Token:       req.Token,
		NewPassword: req.NewPassword,
	}); err != nil {
		writeError(c, err)
		return
	}
	clearRefreshCookie(c, h.env)
	c.JSON(http.StatusOK, gin.H{"message": "Пароль обновлён, все активные сессии завершены"})
}

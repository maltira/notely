package handler

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	mediav1 "github.com/maltira/notely/proto/gen/go/media/v1"
	notificationv1 "github.com/maltira/notely/proto/gen/go/notification/v1"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
)

type SettingsHandler struct {
	identity      identityv1.IdentityServiceClient
	mediaInternal mediav1.MediaInternalServiceClient
	notifs        notificationv1.NotificationServiceClient
	timeout       time.Duration
	env           string
	log           *slog.Logger
}

func NewSettingsHandler(
	identity identityv1.IdentityServiceClient,
	mediaInternal mediav1.MediaInternalServiceClient,
	notifs notificationv1.NotificationServiceClient,
	timeout time.Duration,
	env string,
	log *slog.Logger,
) *SettingsHandler {
	if log == nil {
		log = slog.Default()
	}
	return &SettingsHandler{
		identity:      identity,
		mediaInternal: mediaInternal,
		notifs:        notifs,
		timeout:       timeout,
		env:           env,
		log:           log,
	}
}

func (h *SettingsHandler) GetAll(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	userID := c.GetString(middleware.CtxUserID)
	var (
		wg       sync.WaitGroup
		profResp *identityv1.GetProfileResponse
		profErr  error
		prefsDTO *NotificationPreferencesDTO
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		profResp, profErr = h.identity.GetProfile(ctx, &identityv1.GetProfileRequest{UserId: userID})
	}()

	if h.notifs != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nResp, nErr := h.notifs.GetPreferences(ctx, &notificationv1.GetPreferencesRequest{UserId: userID})
			if nErr != nil {
				logger.FromContext(ctx, h.log).Warn("failed to fetch notification preferences for settings", slog.String("error", nErr.Error()))
				return
			}
			mapped := mapNotificationPreferences(nResp.GetPreferences())
			prefsDTO = &mapped
		}()
	}
	wg.Wait()

	if profErr != nil {
		writeError(c, profErr)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user":                     mapUser(profResp.GetUser(), true),
		"notification_preferences": prefsDTO,
	})
}

type updateProfileReq struct {
	Name          *string `json:"name"`
	Description   *string `json:"description"`
	AvatarURL     *string `json:"avatar_url"`
	AvatarMediaID *string `json:"avatar_media_id"`
}

func (h *SettingsHandler) UpdateProfile(c *gin.Context) {
	var req updateProfileReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректные данные профиля"))
		return
	}
	var newAvatarMediaID string
	if req.AvatarMediaID != nil && strings.TrimSpace(*req.AvatarMediaID) != "" {
		parsed, err := uuid.Parse(strings.TrimSpace(*req.AvatarMediaID))
		if err != nil {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID в поле avatar_media_id"))
			return
		}
		newAvatarMediaID = parsed.String()
		req.AvatarMediaID = &newAvatarMediaID
	}

	// запрещаем подставлять управляемый /media/... URL без соответствующего avatar_media_id
	if req.AvatarURL != nil {
		trimmedURL := strings.TrimSpace(*req.AvatarURL)
		if trimmedURL == "" && newAvatarMediaID != "" {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Нельзя указать avatar_media_id при очистке avatar_url"))
			return
		}
		if strings.HasPrefix(trimmedURL, "/media/") && newAvatarMediaID == "" {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Для загруженного аватара необходимо указать avatar_media_id"))
			return
		}
	}

	userID := c.GetString(middleware.CtxUserID)
	// привязываем и проверяем новый аватар ДО сохранения в identity-service, чтобы отсечь чужой/неверный purpose и сверить URL
	if newAvatarMediaID != "" && h.mediaInternal != nil {
		attachCtx, attachCancel := grpcCtx(c, h.timeout)
		attachResp, err := h.mediaInternal.AttachMedia(attachCtx, &mediav1.AttachMediaRequest{
			OwnerId:       userID,
			EntityOwnerId: userID,
			EntityId:      userID,
			Purpose:       mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR,
			MediaIds:      []string{newAvatarMediaID},
		})
		attachCancel()
		if err != nil {
			writeError(c, err)
			return
		}
		canonicalURL := attachResp.GetUrls()[newAvatarMediaID]
		if canonicalURL == "" {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Медиафайл аватара недоступен"))
			return
		}
		if req.AvatarURL != nil && strings.TrimSpace(*req.AvatarURL) != canonicalURL {
			writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "avatar_url не соответствует указанному avatar_media_id"))
			return
		}
		req.AvatarURL = &canonicalURL
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.UpdateProfile(ctx, &identityv1.UpdateProfileRequest{
		UserId:        userID,
		Name:          req.Name,
		Description:   req.Description,
		AvatarUrl:     req.AvatarURL,
		AvatarMediaId: req.AvatarMediaID,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	if prev := resp.GetPreviousAvatarMediaId(); prev != "" && prev != newAvatarMediaID && h.mediaInternal != nil {
		detachCtx, detachCancel := grpcCtx(c, h.timeout)
		if _, err := h.mediaInternal.DetachMedia(detachCtx, &mediav1.DetachMediaRequest{
			OwnerId:  userID,
			EntityId: userID,
			Purpose:  mediav1.MediaPurpose_MEDIA_PURPOSE_AVATAR,
			MediaIds: []string{prev},
		}); err != nil {
			logger.FromContext(detachCtx, h.log).Warn("failed to detach previous avatar media",
				slog.String("media_id", prev),
				slog.String("error", err.Error()),
			)
		}
		detachCancel()
	}
	c.JSON(http.StatusOK, gin.H{"user": mapUser(resp.GetUser(), true)})
}

type changeEmailReq struct {
	NewEmail        string `json:"new_email" binding:"required"`
	CurrentPassword string `json:"current_password" binding:"required"`
}

func (h *SettingsHandler) ChangeEmail(c *gin.Context) {
	var req changeEmailReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите новый email и текущий пароль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.ChangeEmail(ctx, &identityv1.ChangeEmailRequest{
		UserId:          c.GetString(middleware.CtxUserID),
		NewEmail:        req.NewEmail,
		CurrentPassword: req.CurrentPassword,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": mapUser(resp.GetUser(), true)})
}

type changePasswordReq struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required"`
}

func (h *SettingsHandler) ChangePassword(c *gin.Context) {
	var req changePasswordReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите текущий и новый пароль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.ChangePassword(ctx, &identityv1.ChangePasswordRequest{
		UserId:           c.GetString(middleware.CtxUserID),
		CurrentPassword:  req.CurrentPassword,
		NewPassword:      req.NewPassword,
		CurrentSessionId: c.GetString(middleware.CtxSessionID),
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Пароль обновлён"})
}

func (h *SettingsHandler) SetupTOTP(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.SetupTOTP(ctx, &identityv1.SetupTOTPRequest{
		UserId: c.GetString(middleware.CtxUserID),
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"secret":      resp.GetSecret(),
		"otpauth_url": resp.GetOtpauthUrl(),
	})
}

type enable2FAReq struct {
	Method string `json:"method" binding:"required"`
	Code   string `json:"code"`
}

func (h *SettingsHandler) EnableTwoFactor(c *gin.Context) {
	var req enable2FAReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите метод 2FA"))
		return
	}

	method := strings.ToLower(strings.TrimSpace(req.Method))
	code := strings.TrimSpace(req.Code)

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.EnableTwoFactor(ctx, &identityv1.EnableTwoFactorRequest{
		UserId: c.GetString(middleware.CtxUserID),
		Method: toProto2FA(method),
		Code:   code,
	}); err != nil {
		writeError(c, err)
		return
	}
	msg := "Двухфакторная аутентификация включена"
	if method == "email" && code == "" {
		msg = "Код подтверждения отправлен на почту"
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

type disable2FAReq struct {
	Password string `json:"password" binding:"required"`
	Code     string `json:"code"`
}

func (h *SettingsHandler) DisableTwoFactor(c *gin.Context) {
	var req disable2FAReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите пароль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.DisableTwoFactor(ctx, &identityv1.DisableTwoFactorRequest{
		UserId:   c.GetString(middleware.CtxUserID),
		Password: req.Password,
		Code:     strings.TrimSpace(req.Code),
	})
	if err != nil {
		writeError(c, err)
		return
	}
	if resp.GetCodeSent() {
		c.JSON(http.StatusOK, gin.H{"message": "Код подтверждения отправлен на почту"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Двухфакторная аутентификация отключена"})
}

func (h *SettingsHandler) ListSessions(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.identity.ListSessions(ctx, &identityv1.ListSessionsRequest{
		UserId:           c.GetString(middleware.CtxUserID),
		CurrentSessionId: c.GetString(middleware.CtxSessionID),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	sessions := make([]SessionDTO, 0, len(resp.GetSessions()))
	for _, s := range resp.GetSessions() {
		sessions = append(sessions, SessionDTO{
			ID:         s.GetId(),
			IP:         s.GetIp(),
			UserAgent:  s.GetUserAgent(),
			DeviceName: s.GetDeviceName(),
			IsCurrent:  s.GetIsCurrent(),
			LastUsedAt: s.GetLastUsedAt().AsTime(),
			CreatedAt:  s.GetCreatedAt().AsTime(),
		})
	}
	c.JSON(http.StatusOK, gin.H{"sessions": sessions})
}

func (h *SettingsHandler) RevokeSession(c *gin.Context) {
	sessionID := c.Param("id")
	if _, err := uuid.Parse(sessionID); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID сессии"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.RevokeSession(ctx, &identityv1.RevokeSessionRequest{
		UserId:    c.GetString(middleware.CtxUserID),
		SessionId: sessionID,
	}); err != nil {
		writeError(c, err)
		return
	}
	if sessionID == c.GetString(middleware.CtxSessionID) {
		clearRefreshCookie(c, h.env)
	}
	c.JSON(http.StatusOK, gin.H{"message": "Сессия завершена"})
}

func (h *SettingsHandler) RevokeOtherSessions(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.RevokeOtherSessions(ctx, &identityv1.RevokeOtherSessionsRequest{
		UserId:           c.GetString(middleware.CtxUserID),
		CurrentSessionId: c.GetString(middleware.CtxSessionID),
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Все остальные сессии завершены"})
}

func (h *SettingsHandler) RevokeAllSessions(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.RevokeAllSessions(ctx, &identityv1.RevokeAllSessionsRequest{
		UserId: c.GetString(middleware.CtxUserID),
	}); err != nil {
		writeError(c, err)
		return
	}
	clearRefreshCookie(c, h.env)
	c.JSON(http.StatusOK, gin.H{"message": "Все сессии завершены"})
}

type deleteAccountReq struct {
	Password string `json:"password" binding:"required"`
}

func (h *SettingsHandler) DeleteAccount(c *gin.Context) {
	var req deleteAccountReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Укажите пароль"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.identity.DeleteAccount(ctx, &identityv1.DeleteAccountRequest{
		UserId:   c.GetString(middleware.CtxUserID),
		Password: req.Password,
	}); err != nil {
		writeError(c, err)
		return
	}
	clearRefreshCookie(c, h.env)
	c.JSON(http.StatusOK, gin.H{"message": "Аккаунт удалён"})
}

package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	notificationv1 "github.com/maltira/notely/proto/gen/go/notification/v1"
	"github.com/maltira/notely/services/api-gateway/internal/cache"
	"github.com/maltira/notely/services/api-gateway/internal/middleware"
)

const (
	wsTicketTTL            = 30 * time.Second
	headerInternalUserID   = "X-Notely-User-ID"
	headerInternalSecret   = "X-Notely-Internal-Secret"
)

type WSTicketStore interface {
	IssueWSTicket(ctx context.Context, userID string, ttl time.Duration) (string, error)
	ConsumeWSTicket(ctx context.Context, ticket string) (string, error)
}

type NotificationPreferencesDTO struct {
	OnNewSubscriber        bool `json:"on_new_subscriber"`
	OnNewPublication       bool `json:"on_new_publication"`
	OnPublicationFavorited bool `json:"on_publication_favorited"`
	SoundEnabled           bool `json:"sound_enabled"`
}

type NotificationDTO struct {
	ID          string            `json:"id"`
	RecipientID string            `json:"recipient_id"`
	ActorID     string            `json:"actor_id"`
	Actor       *AuthorSummaryDTO `json:"actor,omitempty"`
	Type        string            `json:"type"`
	EntityID    string            `json:"entity_id"`
	Payload     json.RawMessage   `json:"payload"`
	IsRead      bool              `json:"is_read"`
	CreatedAt   time.Time         `json:"created_at"`
}

type NotificationsHandler struct {
	notifs     notificationv1.NotificationServiceClient
	idInternal identityv1.IdentityInternalServiceClient
	tickets    WSTicketStore
	wsProxy    *httputil.ReverseProxy
	wsSecret   string
	timeout    time.Duration
	log        *slog.Logger
}

func NewNotificationsHandler(
	notifs notificationv1.NotificationServiceClient,
	idInternal identityv1.IdentityInternalServiceClient,
	tickets WSTicketStore,
	wsTargetURL string,
	wsSecret string,
	timeout time.Duration,
	log *slog.Logger,
) (*NotificationsHandler, error) {
	if log == nil {
		log = slog.Default()
	}
	var proxy *httputil.ReverseProxy
	if strings.TrimSpace(wsTargetURL) != "" {
		parsed, err := url.Parse(wsTargetURL)
		if err != nil {
			return nil, err
		}
		proxy = &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(parsed)
				pr.Out.URL.Path = "/ws"
				pr.Out.URL.RawQuery = ""
				pr.Out.Host = parsed.Host
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				logger.FromContext(r.Context(), log).Warn("websocket proxy error", slog.String("error", err.Error()))
				w.WriteHeader(http.StatusBadGateway)
			},
		}
	}
	return &NotificationsHandler{
		notifs:     notifs,
		idInternal: idInternal,
		tickets:    tickets,
		wsProxy:    proxy,
		wsSecret:   wsSecret,
		timeout:    timeout,
		log:        log,
	}, nil
}

func (h *NotificationsHandler) ListNotifications(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.notifs.ListNotifications(ctx, &notificationv1.ListNotificationsRequest{
		UserId:     c.GetString(middleware.CtxUserID),
		Pagination: parsePagination(c),
		UnreadOnly: c.Query("unread_only") == "true",
	})
	if err != nil {
		writeError(c, err)
		return
	}

	items := resp.GetNotifications()
	actorSet := make(map[string]struct{}, len(items))
	for _, n := range items {
		actorSet[n.GetActorId()] = struct{}{}
	}
	actorIDs := make([]string, 0, len(actorSet))
	for aid := range actorSet {
		actorIDs = append(actorIDs, aid)
	}

	var actors map[string]*identityv1.UserSummary
	if h.idInternal != nil && len(actorIDs) > 0 {
		uResp, uErr := h.idInternal.GetUsersByIDs(ctx, &identityv1.GetUsersByIDsRequest{UserIds: actorIDs})
		if uErr != nil {
			logger.FromContext(ctx, h.log).Warn("failed to enrich notification actors", slog.String("error", uErr.Error()))
		} else {
			actors = uResp.GetUsers()
		}
	}

	dtos := make([]NotificationDTO, 0, len(items))
	for _, n := range items {
		payload := json.RawMessage(n.GetPayloadJson())
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		dto := NotificationDTO{
			ID:          n.GetId(),
			RecipientID: n.GetRecipientId(),
			ActorID:     n.GetActorId(),
			Type:        mapNotificationType(n.GetType()),
			EntityID:    n.GetEntityId(),
			Payload:     payload,
			IsRead:      n.GetIsRead(),
			CreatedAt:   n.GetCreatedAt().AsTime(),
		}
		if a := actors[n.GetActorId()]; a != nil {
			dto.Actor = mapAuthorSummary(a)
		}
		dtos = append(dtos, dto)
	}

	c.JSON(http.StatusOK, gin.H{
		"notifications": dtos,
		"pagination":    mapPagination(resp.GetPagination()),
		"unread_count":  resp.GetUnreadCount(),
	})
}

func (h *NotificationsHandler) GetUnreadCount(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.notifs.GetUnreadCount(ctx, &notificationv1.GetUnreadCountRequest{
		UserId: c.GetString(middleware.CtxUserID),
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"unread_count": resp.GetUnreadCount()})
}

func (h *NotificationsHandler) MarkAsRead(c *gin.Context) {
	parsed, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректный UUID уведомления"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.notifs.MarkAsRead(ctx, &notificationv1.MarkAsReadRequest{
		UserId:         c.GetString(middleware.CtxUserID),
		NotificationId: parsed.String(),
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Уведомление отмечено прочитанным"})
}

func (h *NotificationsHandler) MarkAllAsRead(c *gin.Context) {
	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	if _, err := h.notifs.MarkAllAsRead(ctx, &notificationv1.MarkAllAsReadRequest{
		UserId: c.GetString(middleware.CtxUserID),
	}); err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Все уведомления отмечены прочитанными"})
}

type updateNotifPrefsReq struct {
	OnNewSubscriber        *bool `json:"on_new_subscriber"`
	OnNewPublication       *bool `json:"on_new_publication"`
	OnPublicationFavorited *bool `json:"on_publication_favorited"`
	SoundEnabled           *bool `json:"sound_enabled"`
}

func (h *NotificationsHandler) UpdatePreferences(c *gin.Context) {
	var req updateNotifPrefsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Некорректные настройки уведомлений"))
		return
	}

	ctx, cancel := grpcCtx(c, h.timeout)
	defer cancel()

	resp, err := h.notifs.UpdatePreferences(ctx, &notificationv1.UpdatePreferencesRequest{
		UserId:                 c.GetString(middleware.CtxUserID),
		OnNewSubscriber:        req.OnNewSubscriber,
		OnNewPublication:       req.OnNewPublication,
		OnPublicationFavorited: req.OnPublicationFavorited,
		SoundEnabled:           req.SoundEnabled,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"preferences": mapNotificationPreferences(resp.GetPreferences())})
}

func (h *NotificationsHandler) IssueWSTicket(c *gin.Context) {
	if h.tickets == nil {
		writeError(c, apperr.Unavailable("Сервис WebSocket-тикетов недоступен", nil))
		return
	}
	ticket, err := h.tickets.IssueWSTicket(c.Request.Context(), c.GetString(middleware.CtxUserID), wsTicketTTL)
	if err != nil {
		writeError(c, apperr.Unavailable("Не удалось выдать тикет WebSocket", err))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ticket":     ticket,
		"expires_in": int(wsTicketTTL.Seconds()),
	})
}

func (h *NotificationsHandler) ProxyWS(c *gin.Context) {
	if h.tickets == nil || h.wsProxy == nil {
		writeError(c, apperr.Unavailable("Сервис WebSocket недоступен", nil))
		return
	}

	ticket := strings.TrimSpace(c.Query("ticket"))
	if ticket == "" {
		writeError(c, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Требуется одноразовый WS-тикет"))
		return
	}

	userID, err := h.tickets.ConsumeWSTicket(c.Request.Context(), ticket)
	if err != nil {
		if errors.Is(err, cache.ErrInvalidWSTicket) {
			writeError(c, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Недействительный или истёкший WS-тикет"))
			return
		}
		writeError(c, apperr.Unavailable("Не удалось проверить WS-тикет", err))
		return
	}

	if h.idInternal != nil {
		ctx, cancel := grpcCtx(c, h.timeout)
		access, err := h.idInternal.CheckUserAccess(ctx, &identityv1.CheckUserAccessRequest{UserId: userID})
		cancel()
		if err != nil {
			writeError(c, err)
			return
		}
		if !access.GetExists() {
			writeError(c, apperr.Unauthenticated(apperr.ReasonUnauthorized, "Пользователь не найден"))
			return
		}
		if access.GetIsBlock() {
			writeError(c, apperr.PermissionDenied(apperr.ReasonUserBlocked, "Пользователь заблокирован"))
			return
		}
	}

	// вырезаем любые внешние внутренние заголовки и проставляем аутентифицированный user_id
	c.Request.Header.Del(headerInternalUserID)
	c.Request.Header.Del(headerInternalSecret)
	c.Request.Header.Set(headerInternalUserID, userID)
	if h.wsSecret != "" {
		c.Request.Header.Set(headerInternalSecret, h.wsSecret)
	}
	if reqID := logger.RequestIDFromContext(c.Request.Context()); reqID != "" {
		c.Request.Header.Set("X-Request-ID", reqID)
	}

	h.wsProxy.ServeHTTP(&wsResponseWriter{rw: c.Writer}, c.Request)
}

// wsResponseWriter пробрасывает Hijack/Flush к gin.ResponseWriter без устаревшего http.CloseNotifier,
// на котором gin паникует при работе поверх ResponseWriter без CloseNotify.
type wsResponseWriter struct {
	rw gin.ResponseWriter
}

func (w *wsResponseWriter) Header() http.Header         { return w.rw.Header() }
func (w *wsResponseWriter) Write(b []byte) (int, error) { return w.rw.Write(b) }
func (w *wsResponseWriter) WriteHeader(code int)        { w.rw.WriteHeader(code) }
func (w *wsResponseWriter) Flush()                      { w.rw.Flush() }
func (w *wsResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.rw.Hijack()
}

func mapNotificationPreferences(p *notificationv1.NotificationPreferences) NotificationPreferencesDTO {
	if p == nil {
		return NotificationPreferencesDTO{
			OnNewSubscriber:        true,
			OnNewPublication:       true,
			OnPublicationFavorited: true,
			SoundEnabled:           true,
		}
	}
	return NotificationPreferencesDTO{
		OnNewSubscriber:        p.GetOnNewSubscriber(),
		OnNewPublication:       p.GetOnNewPublication(),
		OnPublicationFavorited: p.GetOnPublicationFavorited(),
		SoundEnabled:           p.GetSoundEnabled(),
	}
}

func mapNotificationType(t notificationv1.NotificationType) string {
	switch t {
	case notificationv1.NotificationType_NOTIFICATION_TYPE_NEW_SUBSCRIBER:
		return "new_subscriber"
	case notificationv1.NotificationType_NOTIFICATION_TYPE_NEW_PUBLICATION:
		return "new_publication"
	case notificationv1.NotificationType_NOTIFICATION_TYPE_PUBLICATION_FAVORITED:
		return "publication_favorited"
	default:
		return ""
	}
}

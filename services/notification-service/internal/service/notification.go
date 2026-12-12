package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/logger"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/notification-service/internal/domain"
	"github.com/maltira/notely/services/notification-service/internal/repository"
	"google.golang.org/grpc"
)

const subscriberPageLimit = 1000

type NotificationRepository interface {
	CreateIfNotExists(ctx context.Context, n *domain.Notification) (*domain.Notification, bool, error)
	CreateBatchIfNotExists(ctx context.Context, eventID, actorID, entityID string, nType domain.NotificationType, payloadJSON []byte, recipientIDs []string) ([]domain.Notification, error)
	List(ctx context.Context, userID string, page, limit int, unreadOnly bool) ([]domain.Notification, int64, int64, error)
	GetUnreadCount(ctx context.Context, userID string) (int64, error)
	MarkAsRead(ctx context.Context, userID, notificationID string) error
	MarkAllAsRead(ctx context.Context, userID string) error
	GetPreferences(ctx context.Context, userID string) (domain.Preferences, error)
	UpdatePreferences(ctx context.Context, userID string, patch domain.PreferencesPatch) (domain.Preferences, error)
	GetDisabledUsersForPublication(ctx context.Context, userIDs []string) (map[string]bool, error)
	DeleteByPublicationID(ctx context.Context, pubID string) error
	DeleteByUserID(ctx context.Context, userID string) error
}

type SubscriberLookup interface {
	GetSubscriberIDs(ctx context.Context, in *subscriptionv1.GetSubscriberIDsRequest, opts ...grpc.CallOption) (*subscriptionv1.GetSubscriberIDsResponse, error)
}

type UserLookup interface {
	GetUsersByIDs(ctx context.Context, in *identityv1.GetUsersByIDsRequest, opts ...grpc.CallOption) (*identityv1.GetUsersByIDsResponse, error)
}

type PushHub interface {
	HasOnlineUser(userID string) bool
	SendToUser(userID string, payload []byte)
	DisconnectUser(userID string)
}

type NotificationService struct {
	repo        NotificationRepository
	subs        SubscriberLookup
	users       UserLookup
	hub         PushHub
	grpcTimeout time.Duration
	log         *slog.Logger
}

func NewNotificationService(
	repo NotificationRepository,
	subs SubscriberLookup,
	users UserLookup,
	hub PushHub,
	grpcTimeout time.Duration,
	log *slog.Logger,
) *NotificationService {
	if log == nil {
		log = slog.Default()
	}
	if grpcTimeout <= 0 {
		grpcTimeout = 5 * time.Second
	}
	return &NotificationService{
		repo:        repo,
		subs:        subs,
		users:       users,
		hub:         hub,
		grpcTimeout: grpcTimeout,
		log:         log,
	}
}

func (s *NotificationService) ListNotifications(ctx context.Context, userID string, page, limit int, unreadOnly bool) ([]domain.Notification, int64, int64, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, 0, 0, err
	}
	page, limit = normalizePagination(page, limit)
	items, total, unread, err := s.repo.List(ctx, uid, page, limit, unreadOnly)
	if err != nil {
		return nil, 0, 0, apperr.Internal("Не удалось получить список уведомлений", err)
	}
	return items, total, unread, nil
}

func (s *NotificationService) GetUnreadCount(ctx context.Context, userID string) (int64, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return 0, err
	}
	cnt, err := s.repo.GetUnreadCount(ctx, uid)
	if err != nil {
		return 0, apperr.Internal("Не удалось получить количество непрочитанных уведомлений", err)
	}
	return cnt, nil
}

func (s *NotificationService) MarkAsRead(ctx context.Context, userID, notificationID string) error {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return err
	}
	nid, err := parseUUID(notificationID, "notification_id")
	if err != nil {
		return err
	}
	if err := s.repo.MarkAsRead(ctx, uid, nid); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return apperr.NotFound(apperr.ReasonNotFound, "Уведомление не найдено")
		}
		return apperr.Internal("Не удалось пометить уведомление прочитанным", err)
	}
	if s.hub != nil && s.hub.HasOnlineUser(uid) {
		if unread, cntErr := s.repo.GetUnreadCount(ctx, uid); cntErr == nil {
			s.pushUnreadCount(uid, unread)
		}
	}
	return nil
}

func (s *NotificationService) MarkAllAsRead(ctx context.Context, userID string) error {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return err
	}
	if err := s.repo.MarkAllAsRead(ctx, uid); err != nil {
		return apperr.Internal("Не удалось пометить уведомления прочитанными", err)
	}
	if s.hub != nil && s.hub.HasOnlineUser(uid) {
		s.pushUnreadCount(uid, 0)
	}
	return nil
}

func (s *NotificationService) GetPreferences(ctx context.Context, userID string) (domain.Preferences, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return domain.Preferences{}, err
	}
	prefs, err := s.repo.GetPreferences(ctx, uid)
	if err != nil {
		return domain.Preferences{}, apperr.Internal("Не удалось получить настройки уведомлений", err)
	}
	return prefs, nil
}

func (s *NotificationService) UpdatePreferences(ctx context.Context, userID string, patch domain.PreferencesPatch) (domain.Preferences, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return domain.Preferences{}, err
	}
	prefs, err := s.repo.UpdatePreferences(ctx, uid, patch)
	if err != nil {
		return domain.Preferences{}, apperr.Internal("Не удалось обновить настройки уведомлений", err)
	}
	return prefs, nil
}

func (s *NotificationService) HandleSubscriptionCreated(ctx context.Context, eventID, subscriberID, targetID string) error {
	eid, ok := parseEventUUID(ctx, s.log, eventID, "event_id")
	if !ok {
		return nil
	}
	subID, ok := parseEventUUID(ctx, s.log, subscriberID, "subscriber_id")
	if !ok {
		return nil
	}
	tgtID, ok := parseEventUUID(ctx, s.log, targetID, "target_id")
	if !ok || subID == tgtID {
		return nil
	}

	prefs, err := s.repo.GetPreferences(ctx, tgtID)
	if err != nil {
		return err
	}
	if !prefs.OnNewSubscriber {
		return nil
	}

	created, inserted, err := s.repo.CreateIfNotExists(ctx, &domain.Notification{
		EventID:     eid,
		RecipientID: tgtID,
		ActorID:     subID,
		Type:        domain.TypeNewSubscriber,
		EntityID:    subID,
		PayloadJSON: []byte("{}"),
	})
	if err != nil || !inserted {
		return err
	}

	if s.hub != nil && s.hub.HasOnlineUser(tgtID) {
		actor := s.fetchActorSummary(ctx, subID)
		s.pushNotification(created, actor)
	}
	return nil
}

func (s *NotificationService) HandlePublicationFavorited(ctx context.Context, eventID, pubID, authorID, actorID, title string) error {
	eid, ok := parseEventUUID(ctx, s.log, eventID, "event_id")
	if !ok {
		return nil
	}
	pid, ok := parseEventUUID(ctx, s.log, pubID, "publication_id")
	if !ok {
		return nil
	}
	aid, ok := parseEventUUID(ctx, s.log, authorID, "author_id")
	if !ok {
		return nil
	}
	actID, ok := parseEventUUID(ctx, s.log, actorID, "actor_id")
	if !ok || aid == actID {
		return nil
	}

	prefs, err := s.repo.GetPreferences(ctx, aid)
	if err != nil {
		return err
	}
	if !prefs.OnPublicationFavorited {
		return nil
	}

	payload, _ := json.Marshal(map[string]string{"title": title})
	created, inserted, err := s.repo.CreateIfNotExists(ctx, &domain.Notification{
		EventID:     eid,
		RecipientID: aid,
		ActorID:     actID,
		Type:        domain.TypePublicationFavorited,
		EntityID:    pid,
		PayloadJSON: payload,
	})
	if err != nil || !inserted {
		return err
	}

	if s.hub != nil && s.hub.HasOnlineUser(aid) {
		actor := s.fetchActorSummary(ctx, actID)
		s.pushNotification(created, actor)
	}
	return nil
}

func (s *NotificationService) HandlePublicationPublished(ctx context.Context, eventID, pubID, authorID, title string) error {
	eid, ok := parseEventUUID(ctx, s.log, eventID, "event_id")
	if !ok {
		return nil
	}
	pid, ok := parseEventUUID(ctx, s.log, pubID, "publication_id")
	if !ok {
		return nil
	}
	aid, ok := parseEventUUID(ctx, s.log, authorID, "author_id")
	if !ok {
		return nil
	}
	if s.subs == nil {
		return nil
	}

	payload, _ := json.Marshal(map[string]string{"title": title})
	var (
		cursor       string
		actorFetched bool
		actor        *wsActorSummary
	)

	for {
		subCtx, cancel := context.WithTimeout(ctx, s.grpcTimeout)
		resp, err := s.subs.GetSubscriberIDs(subCtx, &subscriptionv1.GetSubscriberIDsRequest{
			AuthorId: aid,
			Cursor:   cursor,
			Limit:    subscriberPageLimit,
		})
		cancel()
		if err != nil {
			return fmt.Errorf("fetch subscriber ids: %w", err)
		}

		rawIDs := resp.GetSubscriberIds()
		if len(rawIDs) > 0 {
			candidates := make([]string, 0, len(rawIDs))
			for _, raw := range rawIDs {
				if u, pErr := uuid.Parse(raw); pErr == nil {
					cid := u.String()
					if cid != aid {
						candidates = append(candidates, cid)
					}
				}
			}
			if len(candidates) > 0 {
				disabled, err := s.repo.GetDisabledUsersForPublication(ctx, candidates)
				if err != nil {
					return err
				}
				recipients := make([]string, 0, len(candidates))
				for _, cid := range candidates {
					if !disabled[cid] {
						recipients = append(recipients, cid)
					}
				}
				inserted, err := s.repo.CreateBatchIfNotExists(ctx, eid, aid, pid, domain.TypeNewPublication, payload, recipients)
				if err != nil {
					return err
				}
				if s.hub != nil && len(inserted) > 0 {
					for i := range inserted {
						if !s.hub.HasOnlineUser(inserted[i].RecipientID) {
							continue
						}
						if !actorFetched {
							actor = s.fetchActorSummary(ctx, aid)
							actorFetched = true
						}
						s.pushNotification(&inserted[i], actor)
					}
				}
			}
		}

		if !resp.GetHasMore() || resp.GetNextCursor() == "" || resp.GetNextCursor() == cursor {
			break
		}
		cursor = resp.GetNextCursor()
	}
	return nil
}

func (s *NotificationService) HandlePublicationDeleted(ctx context.Context, pubID string) error {
	pid, ok := parseEventUUID(ctx, s.log, pubID, "publication_id")
	if !ok {
		return nil
	}
	return s.repo.DeleteByPublicationID(ctx, pid)
}

func (s *NotificationService) HandleUserDeleted(ctx context.Context, userID string) error {
	uid, ok := parseEventUUID(ctx, s.log, userID, "user_id")
	if !ok {
		return nil
	}
	if err := s.repo.DeleteByUserID(ctx, uid); err != nil {
		return err
	}
	if s.hub != nil {
		s.hub.DisconnectUser(uid)
	}
	return nil
}

type wsActorSummary struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	AvatarURL   *string `json:"avatar_url,omitempty"`
	Role        string  `json:"role"`
	IsBlock     bool    `json:"is_block"`
}

type wsNotificationDTO struct {
	ID          string                  `json:"id"`
	RecipientID string                  `json:"recipient_id"`
	ActorID     string                  `json:"actor_id"`
	Actor       *wsActorSummary         `json:"actor,omitempty"`
	Type        domain.NotificationType `json:"type"`
	EntityID    string                  `json:"entity_id"`
	Payload     json.RawMessage         `json:"payload"`
	IsRead      bool                    `json:"is_read"`
	CreatedAt   time.Time               `json:"created_at"`
}

func (s *NotificationService) fetchActorSummary(ctx context.Context, actorID string) *wsActorSummary {
	if s.users == nil {
		return nil
	}
	uCtx, cancel := context.WithTimeout(ctx, s.grpcTimeout)
	defer cancel()
	resp, err := s.users.GetUsersByIDs(uCtx, &identityv1.GetUsersByIDsRequest{UserIds: []string{actorID}})
	if err != nil {
		logger.FromContext(ctx, s.log).Warn("failed to fetch actor summary for ws push",
			slog.String("actor_id", actorID),
			slog.String("error", err.Error()),
		)
		return nil
	}
	u := resp.GetUsers()[actorID]
	if u == nil {
		return nil
	}
	role := "user"
	if u.GetRole() == identityv1.UserRole_USER_ROLE_ADMIN {
		role = "admin"
	}
	return &wsActorSummary{
		ID:          u.GetId(),
		Name:        u.GetName(),
		Description: u.Description,
		AvatarURL:   u.AvatarUrl,
		Role:        role,
		IsBlock:     u.GetIsBlock(),
	}
}

func (s *NotificationService) pushUnreadCount(userID string, unread int64) {
	if s.hub == nil {
		return
	}
	msg, err := json.Marshal(map[string]any{
		"type":         "unread_count",
		"unread_count": unread,
	})
	if err != nil {
		return
	}
	s.hub.SendToUser(userID, msg)
}

func (s *NotificationService) pushNotification(n *domain.Notification, actor *wsActorSummary) {
	if s.hub == nil || n == nil {
		return
	}
	payload := json.RawMessage(n.PayloadJSON)
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	msg, err := json.Marshal(map[string]any{
		"type": "notification",
		"notification": wsNotificationDTO{
			ID:          n.ID,
			RecipientID: n.RecipientID,
			ActorID:     n.ActorID,
			Actor:       actor,
			Type:        n.Type,
			EntityID:    n.EntityID,
			Payload:     payload,
			IsRead:      n.IsRead,
			CreatedAt:   n.CreatedAt,
		},
	})
	if err != nil {
		return
	}
	s.hub.SendToUser(n.RecipientID, msg)
}

func parseUUID(val, field string) (string, error) {
	u, err := uuid.Parse(val)
	if err != nil {
		return "", apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return u.String(), nil
}

func parseEventUUID(ctx context.Context, log *slog.Logger, val, field string) (string, bool) {
	u, err := uuid.Parse(val)
	if err != nil {
		logger.FromContext(ctx, log).Warn("skipping kafka event with invalid uuid",
			slog.String("field", field),
			slog.String("value", val),
		)
		return "", false
	}
	return u.String(), true
}

func normalizePagination(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	return page, limit
}

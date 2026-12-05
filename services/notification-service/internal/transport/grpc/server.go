package grpc

import (
	"context"
	"math"

	"github.com/maltira/notely/pkg/apperr"
	commonv1 "github.com/maltira/notely/proto/gen/go/common/v1"
	notificationv1 "github.com/maltira/notely/proto/gen/go/notification/v1"
	"github.com/maltira/notely/services/notification-service/internal/domain"
	"github.com/maltira/notely/services/notification-service/internal/service"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Server struct {
	notificationv1.UnimplementedNotificationServiceServer
	svc *service.NotificationService
}

func NewServer(svc *service.NotificationService) *Server {
	return &Server{svc: svc}
}

func (s *Server) ListNotifications(ctx context.Context, req *notificationv1.ListNotificationsRequest) (*notificationv1.ListNotificationsResponse, error) {
	page, limit := extractPagination(req.GetPagination())
	items, total, unread, err := s.svc.ListNotifications(ctx, req.GetUserId(), page, limit, req.GetUnreadOnly())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	out := make([]*notificationv1.Notification, 0, len(items))
	for i := range items {
		out = append(out, toProtoNotification(&items[i]))
	}
	return &notificationv1.ListNotificationsResponse{
		Notifications: out,
		Pagination:    buildPagination(page, limit, total),
		UnreadCount:   unread,
	}, nil
}

func (s *Server) GetUnreadCount(ctx context.Context, req *notificationv1.GetUnreadCountRequest) (*notificationv1.GetUnreadCountResponse, error) {
	cnt, err := s.svc.GetUnreadCount(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &notificationv1.GetUnreadCountResponse{UnreadCount: cnt}, nil
}

func (s *Server) MarkAsRead(ctx context.Context, req *notificationv1.MarkAsReadRequest) (*notificationv1.MarkAsReadResponse, error) {
	if err := s.svc.MarkAsRead(ctx, req.GetUserId(), req.GetNotificationId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &notificationv1.MarkAsReadResponse{}, nil
}

func (s *Server) MarkAllAsRead(ctx context.Context, req *notificationv1.MarkAllAsReadRequest) (*notificationv1.MarkAllAsReadResponse, error) {
	if err := s.svc.MarkAllAsRead(ctx, req.GetUserId()); err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &notificationv1.MarkAllAsReadResponse{}, nil
}

func (s *Server) GetPreferences(ctx context.Context, req *notificationv1.GetPreferencesRequest) (*notificationv1.GetPreferencesResponse, error) {
	prefs, err := s.svc.GetPreferences(ctx, req.GetUserId())
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &notificationv1.GetPreferencesResponse{Preferences: toProtoPreferences(prefs)}, nil
}

func (s *Server) UpdatePreferences(ctx context.Context, req *notificationv1.UpdatePreferencesRequest) (*notificationv1.UpdatePreferencesResponse, error) {
	prefs, err := s.svc.UpdatePreferences(ctx, req.GetUserId(), domain.PreferencesPatch{
		OnNewSubscriber:        req.OnNewSubscriber,
		OnNewPublication:       req.OnNewPublication,
		OnPublicationFavorited: req.OnPublicationFavorited,
		SoundEnabled:           req.SoundEnabled,
	})
	if err != nil {
		return nil, apperr.ToGRPC(err)
	}
	return &notificationv1.UpdatePreferencesResponse{Preferences: toProtoPreferences(prefs)}, nil
}

func toProtoNotification(n *domain.Notification) *notificationv1.Notification {
	return &notificationv1.Notification{
		Id:          n.ID,
		RecipientId: n.RecipientID,
		ActorId:     n.ActorID,
		Type:        toProtoType(n.Type),
		EntityId:    n.EntityID,
		PayloadJson: n.PayloadJSON,
		IsRead:      n.IsRead,
		CreatedAt:   timestamppb.New(n.CreatedAt),
	}
}

func toProtoType(t domain.NotificationType) notificationv1.NotificationType {
	switch t {
	case domain.TypeNewSubscriber:
		return notificationv1.NotificationType_NOTIFICATION_TYPE_NEW_SUBSCRIBER
	case domain.TypeNewPublication:
		return notificationv1.NotificationType_NOTIFICATION_TYPE_NEW_PUBLICATION
	case domain.TypePublicationFavorited:
		return notificationv1.NotificationType_NOTIFICATION_TYPE_PUBLICATION_FAVORITED
	default:
		return notificationv1.NotificationType_NOTIFICATION_TYPE_UNSPECIFIED
	}
}

func toProtoPreferences(p domain.Preferences) *notificationv1.NotificationPreferences {
	return &notificationv1.NotificationPreferences{
		OnNewSubscriber:        p.OnNewSubscriber,
		OnNewPublication:       p.OnNewPublication,
		OnPublicationFavorited: p.OnPublicationFavorited,
		SoundEnabled:           p.SoundEnabled,
	}
}

func extractPagination(p *commonv1.PaginationRequest) (int, int) {
	page, limit := 1, 20
	if p != nil {
		if p.GetPage() > 0 {
			page = int(p.GetPage())
		}
		if p.GetLimit() > 0 && p.GetLimit() <= 100 {
			limit = int(p.GetLimit())
		}
	}
	return page, limit
}

func buildPagination(page, limit int, total int64) *commonv1.PaginationResponse {
	return &commonv1.PaginationResponse{
		Page:       int32(page),
		Limit:      int32(limit),
		Total:      total,
		TotalPages: int32(math.Ceil(float64(total) / float64(limit))),
	}
}

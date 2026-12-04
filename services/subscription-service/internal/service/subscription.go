package service

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/subscription-service/internal/domain"
)

type SubscriptionRepository interface {
	CreateSubscription(ctx context.Context, userID, targetID string) (bool, error)
	DeleteSubscription(ctx context.Context, userID, targetID string) error
	ListSubscriptions(ctx context.Context, userID string, page, limit int) ([]domain.Subscription, int64, error)
	ListSubscribers(ctx context.Context, targetID string, page, limit int) ([]domain.Subscription, int64, error)
	CheckBatchSubscribed(ctx context.Context, userID string, targetIDs []string) (map[string]bool, error)
	GetStats(ctx context.Context, userID string) (domain.Stats, error)
	GetFollowingIDs(ctx context.Context, userID string) ([]string, error)
	GetSubscriberIDs(ctx context.Context, authorID string) ([]string, error)
	DeleteByUserID(ctx context.Context, userID string) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic, key string, event any) error
}

type SubscriptionService struct {
	repo      SubscriptionRepository
	publisher EventPublisher
	log       *slog.Logger
}

func NewSubscriptionService(repo SubscriptionRepository, publisher EventPublisher, log *slog.Logger) *SubscriptionService {
	return &SubscriptionService{
		repo:      repo,
		publisher: publisher,
		log:       log,
	}
}

func (s *SubscriptionService) Subscribe(ctx context.Context, userID, targetID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	if err := validateUUID(targetID, "target_id"); err != nil {
		return err
	}
	if userID == targetID {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, "Нельзя подписаться на самого себя")
	}

	created, err := s.repo.CreateSubscription(ctx, userID, targetID)
	if err != nil {
		return apperr.Internal("Не удалось оформить подписку", err)
	}

	// публикуем событие только при создании новой подписки, чтобы повторные вызовы не дублировали уведомления
	if created && s.publisher != nil {
		env := kafka.NewEnvelope(
			kafka.TopicSubscriptionCreated,
			logger.RequestIDFromContext(ctx),
			kafka.SubscriptionCreatedPayload{
				SubscriberID: userID,
				TargetID:     targetID,
			},
		)
		if err := s.publisher.Publish(ctx, kafka.TopicSubscriptionCreated, targetID, env); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to publish subscription.created event",
				slog.String("user_id", userID),
				slog.String("target_id", targetID),
				slog.String("error", err.Error()),
			)
		}
	}
	return nil
}

func (s *SubscriptionService) Unsubscribe(ctx context.Context, userID, targetID string) error {
	if err := validateUUID(userID, "user_id"); err != nil {
		return err
	}
	if err := validateUUID(targetID, "target_id"); err != nil {
		return err
	}
	if err := s.repo.DeleteSubscription(ctx, userID, targetID); err != nil {
		return apperr.Internal("Не удалось отменить подписку", err)
	}
	return nil
}

func (s *SubscriptionService) ListSubscriptions(ctx context.Context, userID string, page, limit int) ([]domain.Subscription, int64, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	items, total, err := s.repo.ListSubscriptions(ctx, userID, page, limit)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить список подписок", err)
	}
	return items, total, nil
}

func (s *SubscriptionService) ListSubscribers(ctx context.Context, targetID string, page, limit int) ([]domain.Subscription, int64, error) {
	if err := validateUUID(targetID, "user_id"); err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	items, total, err := s.repo.ListSubscribers(ctx, targetID, page, limit)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить список подписчиков", err)
	}
	return items, total, nil
}

func (s *SubscriptionService) CheckBatchSubscribed(ctx context.Context, userID string, targetIDs []string) (map[string]bool, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	valid := make([]string, 0, len(targetIDs))
	for _, id := range targetIDs {
		if _, err := uuid.Parse(id); err == nil {
			valid = append(valid, id)
		}
	}
	res, err := s.repo.CheckBatchSubscribed(ctx, userID, valid)
	if err != nil {
		return nil, apperr.Internal("Не удалось проверить подписки", err)
	}
	return res, nil
}

func (s *SubscriptionService) GetStats(ctx context.Context, userID string) (domain.Stats, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return domain.Stats{}, err
	}
	st, err := s.repo.GetStats(ctx, userID)
	if err != nil {
		return domain.Stats{}, apperr.Internal("Не удалось получить статистику подписок", err)
	}
	return st, nil
}

func (s *SubscriptionService) GetFollowingIDs(ctx context.Context, userID string) ([]string, error) {
	if err := validateUUID(userID, "user_id"); err != nil {
		return nil, err
	}
	ids, err := s.repo.GetFollowingIDs(ctx, userID)
	if err != nil {
		return nil, apperr.Internal("Не удалось получить список подписок", err)
	}
	return ids, nil
}

func (s *SubscriptionService) GetSubscriberIDs(ctx context.Context, authorID string) ([]string, error) {
	if err := validateUUID(authorID, "author_id"); err != nil {
		return nil, err
	}
	ids, err := s.repo.GetSubscriberIDs(ctx, authorID)
	if err != nil {
		return nil, apperr.Internal("Не удалось получить список подписчиков", err)
	}
	return ids, nil
}

func (s *SubscriptionService) HandleUserDeleted(ctx context.Context, userID string) error {
	if _, err := uuid.Parse(userID); err != nil {
		return nil
	}
	return s.repo.DeleteByUserID(ctx, userID)
}

func validateUUID(val, field string) error {
	if _, err := uuid.Parse(val); err != nil {
		return apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return nil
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

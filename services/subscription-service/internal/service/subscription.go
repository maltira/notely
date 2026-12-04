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

const (
	defaultIDsLimit = 500
	maxIDsLimit     = 1000
)

type SubscriptionRepository interface {
	CreateSubscription(ctx context.Context, userID, targetID string) (bool, error)
	DeleteSubscription(ctx context.Context, userID, targetID string) error
	ListSubscriptions(ctx context.Context, userID string, page, limit int) ([]domain.Subscription, int64, error)
	ListSubscribers(ctx context.Context, targetID string, page, limit int) ([]domain.Subscription, int64, error)
	CheckBatchSubscribed(ctx context.Context, userID string, targetIDs []string) (map[string]bool, error)
	GetStats(ctx context.Context, userID string) (domain.Stats, error)
	GetFollowingIDs(ctx context.Context, userID, cursor string, limit int) ([]string, string, bool, error)
	GetSubscriberIDs(ctx context.Context, authorID, cursor string, limit int) ([]string, string, bool, error)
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
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return err
	}
	tid, err := parseUUID(targetID, "target_id")
	if err != nil {
		return err
	}
	if uid == tid {
		return apperr.InvalidArgument(apperr.ReasonSelfSubscribe, "Нельзя подписаться на самого себя")
	}

	created, err := s.repo.CreateSubscription(ctx, uid, tid)
	if err != nil {
		return apperr.Internal("Не удалось оформить подписку", err)
	}

	// публикуем событие только при создании новой подписки, чтобы повторные вызовы не дублировали уведомления
	// TODO(tech-debt): перенести публикацию событий Kafka на transactional outbox
	if created && s.publisher != nil {
		env := kafka.NewEnvelope(
			kafka.TopicSubscriptionCreated,
			logger.RequestIDFromContext(ctx),
			kafka.SubscriptionCreatedPayload{
				SubscriberID: uid,
				TargetID:     tid,
			},
		)
		if err := s.publisher.Publish(ctx, kafka.TopicSubscriptionCreated, tid, env); err != nil {
			logger.FromContext(ctx, s.log).Error("failed to publish subscription.created event",
				slog.String("user_id", uid),
				slog.String("target_id", tid),
				slog.String("error", err.Error()),
			)
		}
	}
	return nil
}

func (s *SubscriptionService) Unsubscribe(ctx context.Context, userID, targetID string) error {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return err
	}
	tid, err := parseUUID(targetID, "target_id")
	if err != nil {
		return err
	}
	if err := s.repo.DeleteSubscription(ctx, uid, tid); err != nil {
		return apperr.Internal("Не удалось отменить подписку", err)
	}
	return nil
}

func (s *SubscriptionService) ListSubscriptions(ctx context.Context, userID string, page, limit int) ([]domain.Subscription, int64, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	items, total, err := s.repo.ListSubscriptions(ctx, uid, page, limit)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить список подписок", err)
	}
	return items, total, nil
}

func (s *SubscriptionService) ListSubscribers(ctx context.Context, targetID string, page, limit int) ([]domain.Subscription, int64, error) {
	tid, err := parseUUID(targetID, "user_id")
	if err != nil {
		return nil, 0, err
	}
	page, limit = normalizePagination(page, limit)
	items, total, err := s.repo.ListSubscribers(ctx, tid, page, limit)
	if err != nil {
		return nil, 0, apperr.Internal("Не удалось получить список подписчиков", err)
	}
	return items, total, nil
}

func (s *SubscriptionService) CheckBatchSubscribed(ctx context.Context, userID string, targetIDs []string) (map[string]bool, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(targetIDs))
	valid := make([]string, 0, len(targetIDs))
	for _, rawID := range targetIDs {
		if u, err := uuid.Parse(rawID); err == nil {
			canonical := u.String()
			if _, dup := seen[canonical]; !dup {
				seen[canonical] = struct{}{}
				valid = append(valid, canonical)
			}
		}
	}
	res, err := s.repo.CheckBatchSubscribed(ctx, uid, valid)
	if err != nil {
		return nil, apperr.Internal("Не удалось проверить подписки", err)
	}
	return res, nil
}

func (s *SubscriptionService) GetStats(ctx context.Context, userID string) (domain.Stats, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return domain.Stats{}, err
	}
	st, err := s.repo.GetStats(ctx, uid)
	if err != nil {
		return domain.Stats{}, apperr.Internal("Не удалось получить статистику подписок", err)
	}
	return st, nil
}

func (s *SubscriptionService) GetFollowingIDs(ctx context.Context, userID, cursor string, limit int) ([]string, string, bool, error) {
	uid, err := parseUUID(userID, "user_id")
	if err != nil {
		return nil, "", false, err
	}
	var canonicalCursor string
	if cursor != "" {
		canonicalCursor, err = parseUUID(cursor, "cursor")
		if err != nil {
			return nil, "", false, err
		}
	}
	limit = normalizeIDsLimit(limit)
	ids, nextCursor, hasMore, err := s.repo.GetFollowingIDs(ctx, uid, canonicalCursor, limit)
	if err != nil {
		return nil, "", false, apperr.Internal("Не удалось получить список подписок", err)
	}
	return ids, nextCursor, hasMore, nil
}

func (s *SubscriptionService) GetSubscriberIDs(ctx context.Context, authorID, cursor string, limit int) ([]string, string, bool, error) {
	aid, err := parseUUID(authorID, "author_id")
	if err != nil {
		return nil, "", false, err
	}
	var canonicalCursor string
	if cursor != "" {
		canonicalCursor, err = parseUUID(cursor, "cursor")
		if err != nil {
			return nil, "", false, err
		}
	}
	limit = normalizeIDsLimit(limit)
	ids, nextCursor, hasMore, err := s.repo.GetSubscriberIDs(ctx, aid, canonicalCursor, limit)
	if err != nil {
		return nil, "", false, apperr.Internal("Не удалось получить список подписчиков", err)
	}
	return ids, nextCursor, hasMore, nil
}

func (s *SubscriptionService) HandleUserDeleted(ctx context.Context, userID string) error {
	u, err := uuid.Parse(userID)
	if err != nil {
		return nil
	}
	return s.repo.DeleteByUserID(ctx, u.String())
}

func parseUUID(val, field string) (string, error) {
	u, err := uuid.Parse(val)
	if err != nil {
		return "", apperr.InvalidArgument(apperr.ReasonInvalidArgument, fmt.Sprintf("Некорректный UUID в поле %s", field))
	}
	return u.String(), nil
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

func normalizeIDsLimit(limit int) int {
	if limit <= 0 {
		return defaultIDsLimit
	}
	if limit > maxIDsLimit {
		return maxIDsLimit
	}
	return limit
}

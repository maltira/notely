package kafka

import (
	"context"
	"log/slog"
	"time"

	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/notification-service/internal/service"
)

const retryAttempts = 5

// TODO(tech-debt): добавить DLQ и блокировку коммита последующих offset в pkg/kafka при отказе обработчика
// NewEventsHandler обрабатывает все доменные события Kafka для создания, рассылки и очистки уведомлений.
func NewEventsHandler(svc *service.NotificationService, log *slog.Logger) pkgkafka.HandlerFunc {
	return func(ctx context.Context, topic string, _, value []byte) error {
		switch topic {
		case pkgkafka.TopicSubscriptionCreated:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.SubscriptionCreatedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid subscription.created payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandleSubscriptionCreated(ctx, env.EventID, env.Payload.SubscriberID, env.Payload.TargetID)
			})

		case pkgkafka.TopicPublicationPublished:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.PublicationPublishedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid publication.published payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandlePublicationPublished(ctx, env.EventID, env.Payload.PublicationID, env.Payload.AuthorID, env.Payload.Title)
			})

		case pkgkafka.TopicPublicationFavorited:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.PublicationFavoritedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid publication.favorited payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandlePublicationFavorited(ctx, env.EventID, env.Payload.PublicationID, env.Payload.AuthorID, env.Payload.ActorID, env.Payload.Title)
			})

		case pkgkafka.TopicPublicationDeleted:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.PublicationDeletedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid publication.deleted payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandlePublicationDeleted(ctx, env.Payload.PublicationID)
			})

		case pkgkafka.TopicUserDeleted:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.UserDeletedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid user.deleted payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandleUserDeleted(ctx, env.Payload.UserID)
			})

		default:
			return nil
		}
	}
}

func withRetry(ctx context.Context, fn func() error) error {
	var err error
	backoff := 250 * time.Millisecond
	for attempt := range retryAttempts {
		if err = fn(); err == nil {
			return nil
		}
		if attempt == retryAttempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
			backoff *= 2
		}
	}
	return err
}

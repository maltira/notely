package kafka

import (
	"context"
	"log/slog"

	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/subscription-service/internal/service"
)

// NewUserDeletedHandler возвращает обработчик событий user.deleted для очистки подписок пользователя.
func NewUserDeletedHandler(svc *service.SubscriptionService, log *slog.Logger) pkgkafka.HandlerFunc {
	return func(ctx context.Context, topic string, _, value []byte) error {
		if topic != pkgkafka.TopicUserDeleted {
			return nil
		}
		env, err := pkgkafka.DecodeEnvelope[pkgkafka.UserDeletedPayload](value)
		if err != nil {
			logger.FromContext(ctx, log).Error("invalid user.deleted payload, skipping", slog.String("error", err.Error()))
			return nil
		}
		return svc.HandleUserDeleted(ctx, env.Payload.UserID)
	}
}

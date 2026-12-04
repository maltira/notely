package kafka

import (
	"context"
	"log/slog"

	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/media-service/internal/service"
)

// NewEventsHandler обрабатывает события user.deleted и publication.deleted для очистки медиа в MinIO и БД.
func NewEventsHandler(svc *service.MediaService, log *slog.Logger) pkgkafka.HandlerFunc {
	return func(ctx context.Context, topic string, _, value []byte) error {
		switch topic {
		case pkgkafka.TopicUserDeleted:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.UserDeletedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid user.deleted payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return svc.HandleUserDeleted(ctx, env.Payload.UserID)

		case pkgkafka.TopicPublicationDeleted:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.PublicationDeletedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid publication.deleted payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return svc.HandlePublicationDeleted(ctx, env.Payload.PublicationID, env.Payload.AuthorID, env.Payload.MediaIDs)

		default:
			return nil
		}
	}
}

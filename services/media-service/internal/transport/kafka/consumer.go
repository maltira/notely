package kafka

import (
	"context"
	"log/slog"
	"time"

	pkgkafka "github.com/maltira/notely/pkg/kafka"
	"github.com/maltira/notely/pkg/logger"
	"github.com/maltira/notely/services/media-service/internal/service"
)

const kafkaRetryAttempts = 3

// NewEventsHandler обрабатывает события user.deleted и publication.deleted с коротким retry на временные сбои.
func NewEventsHandler(svc *service.MediaService, log *slog.Logger) pkgkafka.HandlerFunc {
	return func(ctx context.Context, topic string, _, value []byte) error {
		switch topic {
		case pkgkafka.TopicUserDeleted:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.UserDeletedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid user.deleted payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandleUserDeleted(ctx, env.Payload.UserID)
			})

		case pkgkafka.TopicPublicationDeleted:
			env, err := pkgkafka.DecodeEnvelope[pkgkafka.PublicationDeletedPayload](value)
			if err != nil {
				logger.FromContext(ctx, log).Error("invalid publication.deleted payload, skipping", slog.String("error", err.Error()))
				return nil
			}
			return withRetry(ctx, func() error {
				return svc.HandlePublicationDeleted(ctx, env.Payload.PublicationID, env.Payload.AuthorID, env.Payload.MediaIDs)
			})

		default:
			return nil
		}
	}
}

func withRetry(ctx context.Context, fn func() error) error {
	var err error
	backoff := 200 * time.Millisecond
	for attempt := 0; attempt < kafkaRetryAttempts; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		if attempt == kafkaRetryAttempts-1 {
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

package kafka

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Топики Kafka (создаются явно в kafka-init при KAFKA_AUTO_CREATE_TOPICS_ENABLE=false).
const (
	TopicSubscriptionCreated  = "subscription.created"
	TopicPublicationPublished = "publication.published"
	TopicPublicationFavorited = "publication.favorited"
	TopicPublicationDeleted   = "publication.deleted"
	TopicUserDeleted          = "user.deleted"
)

// Envelope оборачивает любое доменное событие для идемпотентной обработки и корреляции.
type Envelope[T any] struct {
	EventID    string    `json:"event_id"`
	EventType  string    `json:"event_type"`
	OccurredAt time.Time `json:"occurred_at"`
	RequestID  string    `json:"request_id,omitempty"`
	Payload    T         `json:"payload"`
}

// NewEnvelope создаёт новое событие с уникальным event_id и текущей меткой времени UTC.
func NewEnvelope[T any](eventType, requestID string, payload T) Envelope[T] {
	return Envelope[T]{
		EventID:    uuid.NewString(),
		EventType:  eventType,
		OccurredAt: time.Now().UTC(),
		RequestID:  requestID,
		Payload:    payload,
	}
}

// DecodeEnvelope десериализует событие из JSON-массива байт.
func DecodeEnvelope[T any](data []byte) (Envelope[T], error) {
	var env Envelope[T]
	if err := json.Unmarshal(data, &env); err != nil {
		return env, fmt.Errorf("unmarshal kafka envelope: %w", err)
	}
	if env.EventID == "" {
		return env, fmt.Errorf("kafka envelope missing event_id")
	}
	return env, nil
}

type SubscriptionCreatedPayload struct {
	SubscriberID string `json:"subscriber_id"`
	TargetID     string `json:"target_id"`
}

type PublicationPublishedPayload struct {
	PublicationID string `json:"publication_id"`
	AuthorID      string `json:"author_id"`
	Title         string `json:"title"`
}

type PublicationFavoritedPayload struct {
	PublicationID string `json:"publication_id"`
	AuthorID      string `json:"author_id"`
	ActorID       string `json:"actor_id"`
	Title         string `json:"title"`
}

type PublicationDeletedPayload struct {
	PublicationID string   `json:"publication_id"`
	AuthorID      string   `json:"author_id"`
	MediaIDs      []string `json:"media_ids,omitempty"`
}

type UserDeletedPayload struct {
	UserID string `json:"user_id"`
}

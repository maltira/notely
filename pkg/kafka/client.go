package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/maltira/notely/pkg/logger"
	"github.com/twmb/franz-go/pkg/kgo"
)

const HeaderRequestID = "x-request-id"

// Producer публикует JSON-события в Kafka с пробросом x-request-id в заголовки записи.
type Producer struct {
	client *kgo.Client
}

// NewProducer создаёт Kafka producer на базе franz-go.
func NewProducer(brokers []string) (*Producer, error) {
	if len(brokers) == 0 {
		return nil, errors.New("kafka brokers list is empty")
	}
	client, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.RequiredAcks(kgo.AllISRAcks()),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka producer: %w", err)
	}
	return &Producer{client: client}, nil
}

// Publish синхронно публикует событие в указанный топик с ключом партиционирования.
func (p *Producer) Publish(ctx context.Context, topic, key string, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal kafka event: %w", err)
	}

	rec := &kgo.Record{
		Topic: topic,
		Key:   []byte(key),
		Value: payload,
	}
	if reqID := logger.RequestIDFromContext(ctx); reqID != "" {
		rec.Headers = append(rec.Headers, kgo.RecordHeader{
			Key:   HeaderRequestID,
			Value: []byte(reqID),
		})
	}

	if err := p.client.ProduceSync(ctx, rec).FirstErr(); err != nil {
		return fmt.Errorf("produce kafka record to %s: %w", topic, err)
	}
	return nil
}

// Ping проверяет доступность брокеров Kafka.
func (p *Producer) Ping(ctx context.Context) error {
	return p.client.Ping(ctx)
}

// Close закрывает producer с доотправкой буфера.
func (p *Producer) Close() {
	p.client.Close()
}

// HandlerFunc обрабатывает одно сообщение из Kafka.
type HandlerFunc func(ctx context.Context, topic string, key, value []byte) error

// Consumer читает сообщения из набора топиков в consumer group с явным коммитом после обработки.
type Consumer struct {
	client *kgo.Client
	log    *slog.Logger
}

// NewConsumer создаёт Kafka consumer group клиент.
func NewConsumer(brokers []string, groupID string, topics []string, log *slog.Logger) (*Consumer, error) {
	if len(brokers) == 0 {
		return nil, errors.New("kafka brokers list is empty")
	}
	if groupID == "" {
		return nil, errors.New("kafka consumer group id is empty")
	}
	if len(topics) == 0 {
		return nil, errors.New("kafka topics list is empty")
	}
	if log == nil {
		log = slog.Default()
	}

	client, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(groupID),
		kgo.ConsumeTopics(topics...),
		kgo.DisableAutoCommit(),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka consumer: %w", err)
	}
	return &Consumer{client: client, log: log}, nil
}

// Run запускает цикл чтения до отмены контекста и коммитит offset только после успешной обработки.
func (c *Consumer) Run(ctx context.Context, handler HandlerFunc) error {
	for {
		fetches := c.client.PollFetches(ctx)
		if ctx.Err() != nil {
			return nil
		}

		fetches.EachError(func(topic string, partition int32, err error) {
			c.log.Error("kafka fetch error",
				slog.String("topic", topic),
				slog.Int("partition", int(partition)),
				slog.String("error", err.Error()),
			)
		})

		iter := fetches.RecordIter()
		for !iter.Done() {
			rec := iter.Next()
			msgCtx := ctx
			for _, h := range rec.Headers {
				if h.Key == HeaderRequestID && len(h.Value) > 0 {
					msgCtx = logger.WithRequestID(msgCtx, string(h.Value))
					break
				}
			}

			if err := handler(msgCtx, rec.Topic, rec.Key, rec.Value); err != nil {
				logger.FromContext(msgCtx, c.log).Error("kafka message handler failed",
					slog.String("topic", rec.Topic),
					slog.Int64("offset", rec.Offset),
					slog.String("error", err.Error()),
				)
				continue
			}

			if err := c.client.CommitRecords(ctx, rec); err != nil && ctx.Err() == nil {
				logger.FromContext(msgCtx, c.log).Error("kafka commit failed",
					slog.String("topic", rec.Topic),
					slog.Int64("offset", rec.Offset),
					slog.String("error", err.Error()),
				)
			}
		}
	}
}

// Close закрывает consumer и освобождает партиции группы.
func (c *Consumer) Close() {
	c.client.Close()
}

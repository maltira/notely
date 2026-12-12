package config

import (
	"time"

	pkgconfig "github.com/maltira/notely/pkg/config"
)

type Config struct {
	Env                string        `env:"ENV" envDefault:"development"`
	GRPCPort           string        `env:"GRPC_PORT" envDefault:"8004"`
	WSPort             string        `env:"WS_PORT" envDefault:"8014"`
	DatabaseURL        string        `env:"DATABASE_URL,required"`
	KafkaBrokers       []string      `env:"KAFKA_BROKERS,required" envSeparator:","`
	KafkaConsumerGroup string        `env:"KAFKA_CONSUMER_GROUP" envDefault:"notification-service"`
	SubscriptionAddr   string        `env:"SUBSCRIPTION_ADDR" envDefault:"subscription-service:8003"`
	IdentityAddr       string        `env:"IDENTITY_ADDR" envDefault:"identity-service:8001"`
	GRPCTimeout        time.Duration `env:"GRPC_TIMEOUT" envDefault:"5s"`
	WSInternalSecret   string        `env:"WS_INTERNAL_SECRET" envDefault:""`
}

func Load() (*Config, error) {
	var cfg Config
	if err := pkgconfig.Load(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

package config

import (
	"time"

	pkgconfig "github.com/maltira/notely/pkg/config"
)

type Config struct {
	Env                 string        `env:"ENV" envDefault:"development"`
	Port                string        `env:"PORT" envDefault:"8005"`
	DatabaseURL         string        `env:"DATABASE_URL,required"`
	KafkaBrokers        []string      `env:"KAFKA_BROKERS,required" envSeparator:","`
	KafkaConsumerGroup  string        `env:"KAFKA_CONSUMER_GROUP" envDefault:"media-service"`
	MinioEndpoint       string        `env:"MINIO_ENDPOINT" envDefault:"minio:9000"`
	MinioAccessKey      string        `env:"MINIO_ACCESS_KEY,required"`
	MinioSecretKey      string        `env:"MINIO_SECRET_KEY,required"`
	MinioUseSSL         bool          `env:"MINIO_USE_SSL" envDefault:"false"`
	MinioAvatarsBucket  string        `env:"MINIO_AVATARS_BUCKET" envDefault:"avatars"`
	MinioPubsBucket     string        `env:"MINIO_PUBLICATIONS_BUCKET" envDefault:"publications"`
	PublicMediaPrefix   string        `env:"PUBLIC_MEDIA_PREFIX" envDefault:"/media"`
	PendingTTL          time.Duration `env:"PENDING_MEDIA_TTL" envDefault:"24h"`
	CleanupInterval     time.Duration `env:"CLEANUP_INTERVAL" envDefault:"1h"`
}

func Load() (*Config, error) {
	var cfg Config
	if err := pkgconfig.Load(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

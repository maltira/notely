package config

import (
	"time"

	pkgconfig "github.com/maltira/notely/pkg/config"
)

type Config struct {
	Env                string        `env:"ENV" envDefault:"development"`
	Port               string        `env:"PORT" envDefault:"8000"`
	IdentityAddr       string        `env:"IDENTITY_ADDR" envDefault:"identity-service:8001"`
	PublicationAddr      string        `env:"PUBLICATION_ADDR" envDefault:"publication-service:8002"`
	SubscriptionAddr     string        `env:"SUBSCRIPTION_ADDR" envDefault:"subscription-service:8003"`
	NotificationGRPCAddr string        `env:"NOTIFICATION_GRPC_ADDR" envDefault:"notification-service:8004"`
	NotificationWSURL    string        `env:"NOTIFICATION_WS_URL" envDefault:"http://notification-service:8014"`
	MediaAddr            string        `env:"MEDIA_ADDR" envDefault:"media-service:8005"`
	WSInternalSecret     string        `env:"WS_INTERNAL_SECRET" envDefault:""`
	RedisURL           string        `env:"REDIS_URL,required"`
	JWTSecret          string        `env:"JWT_SECRET,required"`
	GRPCTimeout        time.Duration `env:"GRPC_TIMEOUT" envDefault:"5s"`
	TrustedProxies     []string      `env:"TRUSTED_PROXIES" envSeparator:","`
	CORSAllowedOrigins []string      `env:"CORS_ALLOWED_ORIGINS" envSeparator:"," envDefault:"http://localhost:8080,http://localhost:3000"`
	RateLimitAPI       string        `env:"RATE_LIMIT_API" envDefault:"300/1m"`
	RateLimitWrite     string        `env:"RATE_LIMIT_WRITE" envDefault:"60/1m"`
	RateLimitUpload    string        `env:"RATE_LIMIT_UPLOAD" envDefault:"10/1m"`
}

func Load() (*Config, error) {
	var cfg Config
	if err := pkgconfig.Load(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

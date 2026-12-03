package config

import (
	"time"

	pkgconfig "github.com/maltira/notely/pkg/config"
)

type Config struct {
	Env                  string        `env:"ENV" envDefault:"development"`
	Port                 string        `env:"PORT" envDefault:"8001"`
	DatabaseURL          string        `env:"DATABASE_URL,required"`
	RedisURL             string        `env:"REDIS_URL,required"`
	KafkaBrokers         []string      `env:"KAFKA_BROKERS" envSeparator:"," envDefault:"kafka:29092"`
	JWTSecret            string        `env:"JWT_SECRET,required"`
	TOTPEncryptionKey    string        `env:"TOTP_ENCRYPTION_KEY"`
	AccessTokenDuration  time.Duration `env:"ACCESS_TOKEN_DURATION" envDefault:"15m"`
	RefreshTokenDuration time.Duration `env:"REFRESH_TOKEN_DURATION" envDefault:"720h"`
	VerificationTTL      time.Duration `env:"VERIFICATION_TTL" envDefault:"15m"`
	FrontendURL          string        `env:"FRONTEND_URL" envDefault:"http://localhost:8080"`
	SMTPHost             string        `env:"SMTP_HOST" envDefault:"mailpit"`
	SMTPPort             int           `env:"SMTP_PORT" envDefault:"1025"`
	SMTPUser             string        `env:"SMTP_USER" envDefault:"noreply@notely.local"`
	SMTPPass             string        `env:"SMTP_PASS"`
}

func Load() (*Config, error) {
	var cfg Config
	if err := pkgconfig.Load(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

package config

import pkgconfig "github.com/maltira/notely/pkg/config"

type Config struct {
	Env                string   `env:"ENV" envDefault:"development"`
	Port               string   `env:"PORT" envDefault:"8003"`
	DatabaseURL        string   `env:"DATABASE_URL,required"`
	KafkaBrokers       []string `env:"KAFKA_BROKERS,required" envSeparator:","`
	KafkaConsumerGroup string   `env:"KAFKA_CONSUMER_GROUP" envDefault:"subscription-service"`
}

func Load() (*Config, error) {
	var cfg Config
	if err := pkgconfig.Load(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

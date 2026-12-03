package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

// Load заполняет структуру конфигурации из переменных окружения.
func Load[T any](cfg *T) error {
	if err := env.Parse(cfg); err != nil {
		return fmt.Errorf("parse env config: %w", err)
	}
	return nil
}

// ParseRateLimit разбирает строку вида "300/1m" или "10/10s" в лимит и окно времени.
func ParseRateLimit(spec string) (int, time.Duration, error) {
	parts := strings.Split(strings.TrimSpace(spec), "/")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid rate limit format %q: expected <count>/<duration>", spec)
	}

	limit, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || limit <= 0 {
		return 0, 0, fmt.Errorf("invalid rate limit count in %q", spec)
	}

	window, err := time.ParseDuration(strings.TrimSpace(parts[1]))
	if err != nil || window <= 0 {
		return 0, 0, fmt.Errorf("invalid rate limit duration in %q", spec)
	}

	return limit, window, nil
}

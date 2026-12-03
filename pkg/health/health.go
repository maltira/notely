package health

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// CheckFunc проверяет готовность отдельной зависимости (БД, Redis, Kafka).
type CheckFunc func(ctx context.Context) error

// Checker объединяет liveness (/healthz) и readiness (/readyz) проверки сервиса.
type Checker struct {
	mu      sync.RWMutex
	checks  map[string]CheckFunc
	timeout time.Duration
}

// NewChecker создаёт Checker с указанным таймаутом на прогон readiness-проверок.
func NewChecker(timeout time.Duration) *Checker {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &Checker{
		checks:  make(map[string]CheckFunc),
		timeout: timeout,
	}
}

// Add регистрирует именованную проверку зависимости.
func (c *Checker) Add(name string, fn CheckFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks[name] = fn
}

// HealthzHandler отвечает 200 OK, пока процесс жив.
func (c *Checker) HealthzHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}
}

// ReadyzHandler проверяет все зарегистрированные зависимости и отвечает 200 или 503.
func (c *Checker) ReadyzHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c.mu.RLock()
		snapshot := make(map[string]CheckFunc, len(c.checks))
		for k, v := range c.checks {
			snapshot[k] = v
		}
		c.mu.RUnlock()

		ctx, cancel := context.WithTimeout(r.Context(), c.timeout)
		defer cancel()

		details := make(map[string]string, len(snapshot))
		allOK := true
		for name, fn := range snapshot {
			if err := fn(ctx); err != nil {
				allOK = false
				details[name] = err.Error()
			} else {
				details[name] = "ok"
			}
		}

		status := http.StatusOK
		overall := "ok"
		if !allOK {
			status = http.StatusServiceUnavailable
			overall = "degraded"
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": overall,
			"checks": details,
		})
	}
}

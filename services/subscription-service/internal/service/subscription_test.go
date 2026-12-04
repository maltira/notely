package service

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltira/notely/pkg/apperr"
	"github.com/maltira/notely/services/subscription-service/internal/domain"
)

type memSubRepo struct {
	items map[string]domain.Subscription
}

func newMemSubRepo() *memSubRepo {
	return &memSubRepo{items: make(map[string]domain.Subscription)}
}

func key(u, t string) string { return u + ":" + t }

func (m *memSubRepo) CreateSubscription(_ context.Context, userID, targetID string) (bool, error) {
	k := key(userID, targetID)
	if _, exists := m.items[k]; exists {
		return false, nil
	}
	m.items[k] = domain.Subscription{UserID: userID, TargetID: targetID, CreatedAt: time.Now().UTC()}
	return true, nil
}

func (m *memSubRepo) DeleteSubscription(_ context.Context, userID, targetID string) error {
	delete(m.items, key(userID, targetID))
	return nil
}

func (m *memSubRepo) ListSubscriptions(_ context.Context, userID string, _, _ int) ([]domain.Subscription, int64, error) {
	var out []domain.Subscription
	for _, s := range m.items {
		if s.UserID == userID {
			out = append(out, s)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memSubRepo) ListSubscribers(_ context.Context, targetID string, _, _ int) ([]domain.Subscription, int64, error) {
	var out []domain.Subscription
	for _, s := range m.items {
		if s.TargetID == targetID {
			out = append(out, s)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memSubRepo) CheckBatchSubscribed(_ context.Context, userID string, targetIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(targetIDs))
	for _, tid := range targetIDs {
		_, ok := m.items[key(userID, tid)]
		out[tid] = ok
	}
	return out, nil
}

func (m *memSubRepo) GetStats(_ context.Context, userID string) (domain.Stats, error) {
	var st domain.Stats
	for _, s := range m.items {
		if s.TargetID == userID {
			st.FollowersCount++
		}
		if s.UserID == userID {
			st.FollowingCount++
		}
	}
	return st, nil
}

func (m *memSubRepo) GetFollowingIDs(_ context.Context, userID string) ([]string, error) {
	var ids []string
	for _, s := range m.items {
		if s.UserID == userID {
			ids = append(ids, s.TargetID)
		}
	}
	return ids, nil
}

func (m *memSubRepo) GetSubscriberIDs(_ context.Context, authorID string) ([]string, error) {
	var ids []string
	for _, s := range m.items {
		if s.TargetID == authorID {
			ids = append(ids, s.UserID)
		}
	}
	return ids, nil
}

func (m *memSubRepo) DeleteByUserID(_ context.Context, userID string) error {
	for k, s := range m.items {
		if s.UserID == userID || s.TargetID == userID {
			delete(m.items, k)
		}
	}
	return nil
}

type fakePub struct {
	topics []string
}

func (f *fakePub) Publish(_ context.Context, topic, _ string, _ any) error {
	f.topics = append(f.topics, topic)
	return nil
}

func TestSubscriptionLifecycleAndValidation(t *testing.T) {
	ctx := context.Background()
	repo := newMemSubRepo()
	pub := &fakePub{}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := NewSubscriptionService(repo, pub, log)

	u1 := uuid.NewString()
	u2 := uuid.NewString()
	u3 := uuid.NewString()

	// 1. Запрет самоподписки -> 400
	if err := svc.Subscribe(ctx, u1, u1); err == nil {
		t.Fatal("expected error on self-subscribe")
	} else if apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus != 400 {
		t.Fatalf("expected 400, got %d", apperr.FromGRPC(apperr.ToGRPC(err)).HTTPStatus)
	}

	// 2. Невалидный UUID -> 400
	if err := svc.Subscribe(ctx, u1, "bad-uuid"); err == nil {
		t.Fatal("expected error on bad uuid")
	}

	// 3. Идемпотентная подписка: событие публикуется ровно 1 раз
	if err := svc.Subscribe(ctx, u1, u2); err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	if err := svc.Subscribe(ctx, u1, u2); err != nil {
		t.Fatalf("second Subscribe failed: %v", err)
	}
	if len(pub.topics) != 1 || pub.topics[0] != "subscription.created" {
		t.Fatalf("expected 1 subscription.created event, got %v", pub.topics)
	}

	// 4. Батч-проверка и статистика
	batch, err := svc.CheckBatchSubscribed(ctx, u1, []string{u2, u3, "not-a-uuid"})
	if err != nil {
		t.Fatal(err)
	}
	if !batch[u2] || batch[u3] {
		t.Fatalf("unexpected batch result: %+v", batch)
	}
	st2, err := svc.GetStats(ctx, u2)
	if err != nil || st2.FollowersCount != 1 || st2.FollowingCount != 0 {
		t.Fatalf("unexpected stats for u2: %+v err=%v", st2, err)
	}

	// 5. Каскадная очистка по user.deleted
	if err := svc.HandleUserDeleted(ctx, u1); err != nil {
		t.Fatal(err)
	}
	st2, _ = svc.GetStats(ctx, u2)
	if st2.FollowersCount != 0 {
		t.Fatalf("expected 0 followers after user.deleted, got %d", st2.FollowersCount)
	}
}

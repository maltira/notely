package service

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"strings"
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

func (m *memSubRepo) GetFollowingIDs(_ context.Context, userID, cursor string, limit int) ([]string, string, bool, error) {
	var all []string
	for _, s := range m.items {
		if s.UserID == userID && (cursor == "" || s.TargetID > cursor) {
			all = append(all, s.TargetID)
		}
	}
	sort.Strings(all)
	hasMore := len(all) > limit
	if hasMore {
		all = all[:limit]
	}
	var next string
	if hasMore && len(all) > 0 {
		next = all[len(all)-1]
	}
	return all, next, hasMore, nil
}

func (m *memSubRepo) GetSubscriberIDs(_ context.Context, authorID, cursor string, limit int) ([]string, string, bool, error) {
	var all []string
	for _, s := range m.items {
		if s.TargetID == authorID && (cursor == "" || s.UserID > cursor) {
			all = append(all, s.UserID)
		}
	}
	sort.Strings(all)
	hasMore := len(all) > limit
	if hasMore {
		all = all[:limit]
	}
	var next string
	if hasMore && len(all) > 0 {
		next = all[len(all)-1]
	}
	return all, next, hasMore, nil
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

	// 1. Запрет самоподписки (включая UUID в верхнем регистре) -> 400 SELF_SUBSCRIBE
	if err := svc.Subscribe(ctx, u1, strings.ToUpper(u1)); err == nil {
		t.Fatal("expected error on self-subscribe")
	} else {
		appErr := apperr.FromGRPC(apperr.ToGRPC(err))
		if appErr.HTTPStatus != 400 || appErr.Reason != apperr.ReasonSelfSubscribe {
			t.Fatalf("expected 400 SELF_SUBSCRIBE, got %d %s", appErr.HTTPStatus, appErr.Reason)
		}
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

	// 5. Keyset-пагинация GetFollowingIDs и GetSubscriberIDs
	if err := svc.Subscribe(ctx, u1, u3); err != nil {
		t.Fatalf("Subscribe u1->u3 failed: %v", err)
	}
	page1, cursor1, hasMore1, err := svc.GetFollowingIDs(ctx, u1, "", 1)
	if err != nil || len(page1) != 1 || !hasMore1 || cursor1 == "" {
		t.Fatalf("page1 unexpected: ids=%v cursor=%q hasMore=%v err=%v", page1, cursor1, hasMore1, err)
	}
	page2, cursor2, hasMore2, err := svc.GetFollowingIDs(ctx, u1, cursor1, 1)
	if err != nil || len(page2) != 1 || hasMore2 || cursor2 != "" || page2[0] == page1[0] {
		t.Fatalf("page2 unexpected: ids=%v cursor=%q hasMore=%v err=%v", page2, cursor2, hasMore2, err)
	}
	if _, _, _, err := svc.GetSubscriberIDs(ctx, u2, "bad-cursor", 10); err == nil {
		t.Fatal("expected error on invalid cursor")
	}

	// 6. Каскадная очистка по user.deleted
	if err := svc.HandleUserDeleted(ctx, strings.ToUpper(u1)); err != nil {
		t.Fatal(err)
	}
	st2, _ = svc.GetStats(ctx, u2)
	if st2.FollowersCount != 0 {
		t.Fatalf("expected 0 followers after user.deleted, got %d", st2.FollowersCount)
	}
}

package service

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	identityv1 "github.com/maltira/notely/proto/gen/go/identity/v1"
	subscriptionv1 "github.com/maltira/notely/proto/gen/go/subscription/v1"
	"github.com/maltira/notely/services/notification-service/internal/domain"
	"github.com/maltira/notely/services/notification-service/internal/repository"
	"google.golang.org/grpc"
)

type memNotifRepo struct {
	notifs map[string]*domain.Notification
	byKey  map[string]string
	prefs  map[string]domain.Preferences
}

func newMemNotifRepo() *memNotifRepo {
	return &memNotifRepo{
		notifs: make(map[string]*domain.Notification),
		byKey:  make(map[string]string),
		prefs:  make(map[string]domain.Preferences),
	}
}

func (m *memNotifRepo) CreateIfNotExists(_ context.Context, n *domain.Notification) (*domain.Notification, bool, error) {
	k := n.EventID + ":" + n.RecipientID
	if _, dup := m.byKey[k]; dup {
		return nil, false, nil
	}
	cp := *n
	cp.ID = uuid.NewString()
	cp.CreatedAt = time.Now().UTC()
	m.notifs[cp.ID] = &cp
	m.byKey[k] = cp.ID
	res := cp
	return &res, true, nil
}

func (m *memNotifRepo) CreateBatchIfNotExists(ctx context.Context, eventID, actorID, entityID string, nType domain.NotificationType, payloadJSON []byte, recipientIDs []string) ([]domain.Notification, error) {
	var out []domain.Notification
	for _, rid := range recipientIDs {
		c, ok, err := m.CreateIfNotExists(ctx, &domain.Notification{
			EventID:     eventID,
			RecipientID: rid,
			ActorID:     actorID,
			Type:        nType,
			EntityID:    entityID,
			PayloadJSON: payloadJSON,
		})
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, *c)
		}
	}
	return out, nil
}

func (m *memNotifRepo) List(_ context.Context, userID string, _, _ int, unreadOnly bool) ([]domain.Notification, int64, int64, error) {
	var out []domain.Notification
	var unread int64
	for _, n := range m.notifs {
		if n.RecipientID != userID {
			continue
		}
		if !n.IsRead {
			unread++
		}
		if unreadOnly && n.IsRead {
			continue
		}
		out = append(out, *n)
	}
	return out, int64(len(out)), unread, nil
}

func (m *memNotifRepo) GetUnreadCount(_ context.Context, userID string) (int64, error) {
	var cnt int64
	for _, n := range m.notifs {
		if n.RecipientID == userID && !n.IsRead {
			cnt++
		}
	}
	return cnt, nil
}

func (m *memNotifRepo) MarkAsRead(_ context.Context, userID, notificationID string) error {
	n, ok := m.notifs[notificationID]
	if !ok || n.RecipientID != userID {
		return repository.ErrNotFound
	}
	n.IsRead = true
	return nil
}

func (m *memNotifRepo) MarkAllAsRead(_ context.Context, userID string) error {
	for _, n := range m.notifs {
		if n.RecipientID == userID {
			n.IsRead = true
		}
	}
	return nil
}

func (m *memNotifRepo) GetPreferences(_ context.Context, userID string) (domain.Preferences, error) {
	if p, ok := m.prefs[userID]; ok {
		return p, nil
	}
	return domain.DefaultPreferences(userID), nil
}

func (m *memNotifRepo) UpdatePreferences(_ context.Context, userID string, patch domain.PreferencesPatch) (domain.Preferences, error) {
	p, ok := m.prefs[userID]
	if !ok {
		p = domain.DefaultPreferences(userID)
	}
	if patch.OnNewSubscriber != nil {
		p.OnNewSubscriber = *patch.OnNewSubscriber
	}
	if patch.OnNewPublication != nil {
		p.OnNewPublication = *patch.OnNewPublication
	}
	if patch.OnPublicationFavorited != nil {
		p.OnPublicationFavorited = *patch.OnPublicationFavorited
	}
	if patch.SoundEnabled != nil {
		p.SoundEnabled = *patch.SoundEnabled
	}
	p.UpdatedAt = time.Now().UTC()
	m.prefs[userID] = p
	return p, nil
}

func (m *memNotifRepo) GetDisabledUsersForPublication(_ context.Context, userIDs []string) (map[string]bool, error) {
	out := make(map[string]bool)
	for _, uid := range userIDs {
		if p, ok := m.prefs[uid]; ok && !p.OnNewPublication {
			out[uid] = true
		}
	}
	return out, nil
}

func (m *memNotifRepo) DeleteByPublicationID(_ context.Context, pubID string) error {
	for id, n := range m.notifs {
		if n.EntityID == pubID && (n.Type == domain.TypeNewPublication || n.Type == domain.TypePublicationFavorited) {
			delete(m.notifs, id)
		}
	}
	return nil
}

func (m *memNotifRepo) DeleteByUserID(_ context.Context, userID string) error {
	for id, n := range m.notifs {
		if n.RecipientID == userID || n.ActorID == userID {
			delete(m.notifs, id)
		}
	}
	delete(m.prefs, userID)
	return nil
}

type fakeSubLookup struct {
	pages map[string]*subscriptionv1.GetSubscriberIDsResponse
}

func (f *fakeSubLookup) GetSubscriberIDs(_ context.Context, req *subscriptionv1.GetSubscriberIDsRequest, _ ...grpc.CallOption) (*subscriptionv1.GetSubscriberIDsResponse, error) {
	if resp, ok := f.pages[req.GetCursor()]; ok {
		return resp, nil
	}
	return &subscriptionv1.GetSubscriberIDsResponse{}, nil
}

type fakeUserLookup struct {
	users map[string]*identityv1.UserSummary
}

func (f *fakeUserLookup) GetUsersByIDs(_ context.Context, _ *identityv1.GetUsersByIDsRequest, _ ...grpc.CallOption) (*identityv1.GetUsersByIDsResponse, error) {
	return &identityv1.GetUsersByIDsResponse{Users: f.users}, nil
}

type fakePushHub struct {
	online       map[string]bool
	pushed       map[string][]string
	disconnected []string
}

func (f *fakePushHub) HasOnlineUser(userID string) bool { return f.online[userID] }
func (f *fakePushHub) SendToUser(userID string, payload []byte) {
	f.pushed[userID] = append(f.pushed[userID], string(payload))
}
func (f *fakePushHub) DisconnectUser(userID string) {
	f.disconnected = append(f.disconnected, userID)
}

func TestNotificationEventsPreferencesIdempotencyAndFanout(t *testing.T) {
	ctx := context.Background()
	repo := newMemNotifRepo()

	author := uuid.NewString()
	sub1 := uuid.NewString()
	sub2 := uuid.NewString()
	pubID := uuid.NewString()

	subs := &fakeSubLookup{
		pages: map[string]*subscriptionv1.GetSubscriberIDsResponse{
			"":   {SubscriberIds: []string{sub1}, NextCursor: sub1, HasMore: true},
			sub1: {SubscriberIds: []string{sub2}, NextCursor: "", HasMore: false},
		},
	}
	users := &fakeUserLookup{
		users: map[string]*identityv1.UserSummary{
			author: {Id: author, Name: "Author"},
			sub1:   {Id: sub1, Name: "Reader One"},
		},
	}
	hub := &fakePushHub{
		online: map[string]bool{author: true, sub1: true, sub2: true},
		pushed: make(map[string][]string),
	}

	svc := NewNotificationService(repo, subs, users, hub, time.Second, slog.New(slog.NewJSONHandler(io.Discard, nil)))

	// 1. Новая подписка: создаёт уведомление и шлёт WS push; повтор с тем же event_id идемпотентен
	ev1 := uuid.NewString()
	if err := svc.HandleSubscriptionCreated(ctx, ev1, sub1, author); err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleSubscriptionCreated(ctx, ev1, sub1, author); err != nil {
		t.Fatal(err)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, author); cnt != 1 {
		t.Fatalf("expected 1 unread for author, got %d", cnt)
	}
	if len(hub.pushed[author]) != 1 || !strings.Contains(hub.pushed[author][0], `"Reader One"`) {
		t.Fatalf("expected 1 enriched WS push to author, got %v", hub.pushed[author])
	}

	// 2. Отключаем уведомления о новых публикациях для sub2; публикуем пост -> получает только sub1
	disable := false
	if _, err := svc.UpdatePreferences(ctx, sub2, domain.PreferencesPatch{OnNewPublication: &disable}); err != nil {
		t.Fatal(err)
	}
	ev2 := uuid.NewString()
	if err := svc.HandlePublicationPublished(ctx, ev2, pubID, author, "Новая статья"); err != nil {
		t.Fatal(err)
	}
	// повторная доставка того же event_id не создаёт дубль
	if err := svc.HandlePublicationPublished(ctx, ev2, pubID, author, "Новая статья"); err != nil {
		t.Fatal(err)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, sub1); cnt != 1 {
		t.Fatalf("expected 1 unread for sub1, got %d", cnt)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, sub2); cnt != 0 {
		t.Fatalf("expected 0 unread for opted-out sub2, got %d", cnt)
	}
	if len(hub.pushed[sub1]) != 1 || !strings.Contains(hub.pushed[sub1][0], "Новая статья") {
		t.Fatalf("expected 1 WS push to sub1, got %v", hub.pushed[sub1])
	}

	// 3. Избранное от sub1 -> автору приходит уведомление; лайк самому себе игнорируется
	if err := svc.HandlePublicationFavorited(ctx, uuid.NewString(), pubID, author, author, "Новая статья"); err != nil {
		t.Fatal(err)
	}
	if err := svc.HandlePublicationFavorited(ctx, uuid.NewString(), pubID, author, sub1, "Новая статья"); err != nil {
		t.Fatal(err)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, author); cnt != 2 {
		t.Fatalf("expected 2 unread for author, got %d", cnt)
	}

	// 4. Прочтение одного и всех уведомлений
	items, _, _, err := svc.ListNotifications(ctx, author, 1, 20, false)
	if err != nil || len(items) != 2 {
		t.Fatalf("expected 2 notifications, got %d err=%v", len(items), err)
	}
	if err := svc.MarkAsRead(ctx, author, items[0].ID); err != nil {
		t.Fatal(err)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, author); cnt != 1 {
		t.Fatalf("expected 1 unread after MarkAsRead, got %d", cnt)
	}
	if err := svc.MarkAllAsRead(ctx, author); err != nil {
		t.Fatal(err)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, author); cnt != 0 {
		t.Fatalf("expected 0 unread after MarkAllAsRead, got %d", cnt)
	}

	// 5. Удаление публикации чистит уведомления по посту, оставляя подписку
	if err := svc.HandlePublicationDeleted(ctx, pubID); err != nil {
		t.Fatal(err)
	}
	if cnt, _ := svc.GetUnreadCount(ctx, sub1); cnt != 0 {
		t.Fatalf("expected sub1 publication notification deleted, got %d", cnt)
	}

	// 6. Удаление пользователя чистит уведомления и разрывает WS-соединения
	if err := svc.HandleUserDeleted(ctx, author); err != nil {
		t.Fatal(err)
	}
	if len(hub.disconnected) != 1 || hub.disconnected[0] != author {
		t.Fatalf("expected DisconnectUser(author), got %v", hub.disconnected)
	}
}

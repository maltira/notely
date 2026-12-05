package ws

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type fakeUnreadCounter struct{ count int64 }

func (f fakeUnreadCounter) GetUnreadCount(_ context.Context, _ string) (int64, error) {
	return f.count, nil
}

func TestHubMultiTabBroadcastAndDisconnect(t *testing.T) {
	hub := NewHub(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	defer hub.Shutdown()

	secret := "test-internal-secret"
	srv := httptest.NewServer(hub.ServeWS(fakeUnreadCounter{count: 3}, secret))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	uid := uuid.NewString()

	// 1. Без секретного заголовка -> 401
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{HeaderInternalUserID: []string{uid}})
	if err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without internal secret, got err=%v resp=%v", err, resp)
	}

	// 2. Открываем две вкладки одного пользователя
	hdr := http.Header{
		HeaderInternalUserID: []string{uid},
		HeaderInternalSecret: []string{secret},
	}
	c1, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial tab 1 failed: %v", err)
	}
	defer c1.Close()

	c2, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial tab 2 failed: %v", err)
	}
	defer c2.Close()

	// проверяем начальное connected-сообщение с unread_count=3 на обеих вкладках
	for idx, c := range []*websocket.Conn{c1, c2} {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("tab %d initial read failed: %v", idx+1, err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil || m["type"] != "connected" || int(m["unread_count"].(float64)) != 3 {
			t.Fatalf("tab %d unexpected initial msg: %s", idx+1, string(raw))
		}
	}

	// 3. Рассылка уведомления приходит сразу на обе вкладки
	hub.SendToUser(uid, []byte(`{"type":"notification","id":"n-1"}`))
	for idx, c := range []*websocket.Conn{c1, c2} {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := c.ReadMessage()
		if err != nil || !strings.Contains(string(raw), `"n-1"`) {
			t.Fatalf("tab %d expected pushed notification, got %q err=%v", idx+1, string(raw), err)
		}
	}

	// 4. DisconnectUser закрывает обе вкладки
	hub.DisconnectUser(uid)
	if hub.HasOnlineUser(uid) {
		t.Fatal("expected user to be disconnected from hub")
	}
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := c1.ReadMessage(); err == nil {
		t.Fatal("expected tab 1 to be closed after DisconnectUser")
	}
}

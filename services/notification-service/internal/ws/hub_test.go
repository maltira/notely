package ws

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type fakeUnreadCounter struct {
	count int64
	delay time.Duration
}

func (f fakeUnreadCounter) GetUnreadCount(ctx context.Context, _ string) (int64, error) {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return f.count, nil
}

func TestHubMultiTabBroadcastAndDisconnect(t *testing.T) {
	hub := NewHub(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	defer hub.Shutdown(2 * time.Second)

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

func TestHubServeWSRaceWithDisconnectAndShutdown(t *testing.T) {
	hub := NewHub(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	secret := "race-secret"
	srv := httptest.NewServer(hub.ServeWS(fakeUnreadCounter{count: 5, delay: 25 * time.Millisecond}, secret))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	uid := uuid.NewString()
	hdr := http.Header{
		HeaderInternalUserID: []string{uid},
		HeaderInternalSecret: []string{secret},
	}

	var wg sync.WaitGroup
	var connsMu sync.Mutex
	var conns []*websocket.Conn

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
			if err != nil {
				return
			}
			connsMu.Lock()
			conns = append(conns, c)
			connsMu.Unlock()
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, _, _ = c.ReadMessage()
		}()
	}

	// параллельно разрываем подключения во время задержки GetUnreadCount
	time.Sleep(15 * time.Millisecond)
	hub.DisconnectUser(uid)
	time.Sleep(30 * time.Millisecond)
	hub.Shutdown(2 * time.Second)
	wg.Wait()

	for _, c := range conns {
		_ = c.Close()
	}

	// подключение после Shutdown должно закрываться с кодом CloseGoingAway (1001)
	cAfter, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err == nil {
		defer cAfter.Close()
		_ = cAfter.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, rErr := cAfter.ReadMessage()
		var closeErr *websocket.CloseError
		if rErr == nil {
			t.Fatal("expected connection after Shutdown to be closed")
		}
		if ce, ok := rErr.(*websocket.CloseError); ok {
			closeErr = ce
		}
		if closeErr != nil && closeErr.Code != websocket.CloseGoingAway {
			t.Fatalf("expected CloseGoingAway (1001), got %d", closeErr.Code)
		}
	}
}

func TestHubConnectionLimitAndSlowClient(t *testing.T) {
	hub := NewHub(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	hub.maxConnsPerUser = 2
	defer hub.Shutdown(2 * time.Second)

	secret := "limit-secret"
	srv := httptest.NewServer(hub.ServeWS(fakeUnreadCounter{count: 0}, secret))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	uid := uuid.NewString()
	hdr := http.Header{
		HeaderInternalUserID: []string{uid},
		HeaderInternalSecret: []string{secret},
	}

	c1, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial 1 failed: %v", err)
	}
	defer c1.Close()

	c2, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial 2 failed: %v", err)
	}
	defer c2.Close()

	// 3-е подключение сверх лимита должно получать 429
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd connection, got err=%v resp=%v", err, resp)
	}

	// проверяем принудительный разрыв медленного клиента с переполненным каналом send
	slowUID := uuid.NewString()
	serverConnCh := make(chan *websocket.Conn, 1)
	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		serverConnCh <- conn
	}))
	defer rawSrv.Close()

	clientConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(rawSrv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial raw slow server failed: %v", err)
	}
	defer clientConn.Close()

	srvConn := <-serverConnCh
	slowClient := &Client{
		userID: slowUID,
		conn:   srvConn,
		send:   make(chan []byte, 1),
		done:   make(chan struct{}),
	}
	ok, _ := hub.Register(slowClient)
	if !ok {
		t.Fatal("failed to register slow client")
	}

	// 1-е сообщение заполняет буфер, 2-е переполняет и закрывает сокет
	hub.SendToUser(slowUID, []byte(`{"type":"msg","n":1}`))
	hub.SendToUser(slowUID, []byte(`{"type":"msg","n":2}`))

	if hub.HasOnlineUser(slowUID) {
		t.Fatal("expected slow client to be unregistered")
	}
	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := clientConn.ReadMessage(); err == nil {
		t.Fatal("expected slow client socket to be closed")
	}
}

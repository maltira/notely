package ws

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/maltira/notely/pkg/logger"
)

const (
	HeaderInternalUserID = "X-Notely-User-ID"
	HeaderInternalSecret = "X-Notely-Internal-Secret"

	defaultMaxConnsPerUser = 10
	sendBufferSize         = 64
	writeWait              = 10 * time.Second
	pongWait               = 65 * time.Second
	pingPeriod             = 30 * time.Second
	maxReadBytes           = 4096
)

type Client struct {
	userID   string
	conn     *websocket.Conn
	send     chan []byte
	done     chan struct{}
	stopOnce sync.Once
}

func (c *Client) stop() {
	c.stopOnce.Do(func() {
		close(c.done)
	})
}

// Hub управляет активными WebSocket-подключениями пользователей (несколько вкладок/устройств на user_id).
// TODO(tech-debt): добавить разрыв активных WS при блокировке пользователя или отзыве сессий (через событие/PubSub).
type Hub struct {
	mu              sync.RWMutex
	clients         map[string]map[*Client]struct{}
	closed          bool
	maxConnsPerUser int
	wg              sync.WaitGroup
	log             *slog.Logger
}

func NewHub(log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	return &Hub{
		clients:         make(map[string]map[*Client]struct{}),
		maxConnsPerUser: defaultMaxConnsPerUser,
		log:             log,
	}
}

// Register регистрирует клиента в хабе, возвращая (ok, shuttingDown).
func (h *Hub) Register(c *Client) (bool, bool) {
	return h.register(c, 0)
}

func (h *Hub) register(c *Client, wgDelta int) (bool, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false, true
	}
	set := h.clients[c.userID]
	if len(set) >= h.maxConnsPerUser {
		return false, false
	}
	if set == nil {
		set = make(map[*Client]struct{})
		h.clients[c.userID] = set
	}
	set[c] = struct{}{}
	if wgDelta > 0 {
		// инкремент WaitGroup строго под h.mu исключает гонку с h.wg.Wait() в Shutdown
		h.wg.Add(wgDelta)
	}
	return true, false
}

func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	if set, ok := h.clients[c.userID]; ok {
		delete(set, c)
		if len(set) == 0 {
			delete(h.clients, c.userID)
		}
	}
	c.stop()
	h.mu.Unlock()
}

func (h *Hub) HasOnlineUser(userID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients[userID]) > 0
}

func (h *Hub) ActiveConnections(userID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients[userID])
}

// SendToUser неблокирующе рассылает JSON-сообщение во все активные вкладки пользователя.
func (h *Hub) SendToUser(userID string, payload []byte) {
	h.mu.RLock()
	var slow []*Client
	if set, ok := h.clients[userID]; ok {
		for c := range set {
			select {
			case <-c.done:
			case c.send <- payload:
			default:
				slow = append(slow, c)
			}
		}
	}
	h.mu.RUnlock()

	for _, c := range slow {
		h.log.Warn("disconnecting slow websocket client", slog.String("user_id", userID))
		h.Unregister(c)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	}
}

// DisconnectUser принудительно закрывает все активные подключения пользователя (например, при user.deleted).
func (h *Hub) DisconnectUser(userID string) {
	h.mu.Lock()
	set := h.clients[userID]
	delete(h.clients, userID)
	for c := range set {
		c.stop()
	}
	h.mu.Unlock()
}

// Shutdown закрывает все соединения хаба, запрещает новые регистрации и дожидается завершения насосов.
func (h *Hub) Shutdown(timeout time.Duration) {
	h.mu.Lock()
	h.closed = true
	for uid, set := range h.clients {
		for c := range set {
			c.stop()
		}
		delete(h.clients, uid)
	}
	h.mu.Unlock()

	if timeout <= 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		h.log.Warn("timed out waiting for websocket clients to close")
	}
}

type UnreadCounter interface {
	GetUnreadCount(ctx context.Context, userID string) (int64, error)
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	// проверку Origin выполняет api-gateway до проксирования во внутреннюю сеть
	CheckOrigin: func(_ *http.Request) bool { return true },
}

// ServeWS обслуживает внутренний /ws эндпоинт за api-gateway.
func (h *Hub) ServeWS(counter UnreadCounter, internalSecret string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if internalSecret != "" {
			got := r.Header.Get(HeaderInternalSecret)
			if subtle.ConstantTimeCompare([]byte(got), []byte(internalSecret)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}

		rawUID := r.Header.Get(HeaderInternalUserID)
		parsed, err := uuid.Parse(rawUID)
		if err != nil {
			http.Error(w, "invalid user id", http.StatusUnauthorized)
			return
		}
		userID := parsed.String()

		if h.ActiveConnections(userID) >= h.maxConnsPerUser {
			http.Error(w, "too many websocket connections", http.StatusTooManyRequests)
			return
		}

		// считаем начальное число непрочитанных ДО upgrade и Register, чтобы исключить гонку с закрытием канала
		var initMsg []byte
		if counter != nil {
			cCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			unread, cntErr := counter.GetUnreadCount(cCtx, userID)
			cancel()
			if cntErr != nil {
				logger.FromContext(r.Context(), h.log).Warn("failed to fetch initial unread count for ws",
					slog.String("user_id", userID),
					slog.String("error", cntErr.Error()),
				)
			} else if msg, mErr := json.Marshal(map[string]any{
				"type":         "connected",
				"unread_count": unread,
			}); mErr == nil {
				initMsg = msg
			}
		}

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.FromContext(r.Context(), h.log).Warn("websocket upgrade failed", slog.String("error", err.Error()))
			return
		}

		client := &Client{
			userID: userID,
			conn:   conn,
			send:   make(chan []byte, sendBufferSize),
			done:   make(chan struct{}),
		}
		if len(initMsg) > 0 {
			client.send <- initMsg
		}

		ok, shuttingDown := h.register(client, 2)
		if !ok {
			closeCode := websocket.CloseTryAgainLater
			closeReason := "connection limit reached"
			if shuttingDown {
				closeCode = websocket.CloseGoingAway
				closeReason = "server shutting down"
			}
			_ = conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(closeCode, closeReason),
				time.Now().Add(time.Second),
			)
			_ = conn.Close()
			return
		}

		go h.writePump(client)
		h.readPump(client)
	}
}

func (h *Hub) readPump(c *Client) {
	defer func() {
		h.Unregister(c)
		_ = c.conn.Close()
		h.wg.Done()
	}()
	c.conn.SetReadLimit(maxReadBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	for {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (h *Hub) writePump(c *Client) {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
		h.wg.Done()
	}()
	for {
		// приоритетно проверяем немедленную остановку, чтобы не досылать буфер медленному/удалённому клиенту
		select {
		case <-c.done:
			_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
			_ = c.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""))
			return
		default:
		}

		select {
		case <-c.done:
			_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
			_ = c.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""))
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

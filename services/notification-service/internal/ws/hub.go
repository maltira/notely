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
	userID    string
	conn      *websocket.Conn
	send      chan []byte
	closeOnce sync.Once
}

func (c *Client) closeSend() {
	c.closeOnce.Do(func() {
		close(c.send)
	})
}

// Hub управляет активными WebSocket-подключениями пользователей (несколько вкладок/устройств на user_id).
type Hub struct {
	mu              sync.RWMutex
	clients         map[string]map[*Client]struct{}
	closed          bool
	maxConnsPerUser int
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

func (h *Hub) Register(c *Client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	set := h.clients[c.userID]
	if len(set) >= h.maxConnsPerUser {
		return false
	}
	if set == nil {
		set = make(map[*Client]struct{})
		h.clients[c.userID] = set
	}
	set[c] = struct{}{}
	return true
}

func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	if set, ok := h.clients[c.userID]; ok {
		delete(set, c)
		if len(set) == 0 {
			delete(h.clients, c.userID)
		}
	}
	c.closeSend()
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
	}
}

// DisconnectUser принудительно закрывает все активные подключения пользователя (например, при user.deleted).
func (h *Hub) DisconnectUser(userID string) {
	h.mu.Lock()
	set := h.clients[userID]
	delete(h.clients, userID)
	for c := range set {
		c.closeSend()
	}
	h.mu.Unlock()
}

// Shutdown закрывает все соединения хаба и запрещает новые регистрации.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	h.closed = true
	for uid, set := range h.clients {
		for c := range set {
			c.closeSend()
		}
		delete(h.clients, uid)
	}
	h.mu.Unlock()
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

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.FromContext(r.Context(), h.log).Warn("websocket upgrade failed", slog.String("error", err.Error()))
			return
		}

		client := &Client{
			userID: userID,
			conn:   conn,
			send:   make(chan []byte, sendBufferSize),
		}
		if !h.Register(client) {
			_ = conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "connection limit reached"),
				time.Now().Add(time.Second),
			)
			_ = conn.Close()
			return
		}

		// сразу отправляем текущее число непрочитанных уведомлений для синхронизации бейджа
		if counter != nil {
			cCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			unread, cntErr := counter.GetUnreadCount(cCtx, userID)
			cancel()
			if cntErr == nil {
				if msg, mErr := json.Marshal(map[string]any{
					"type":         "connected",
					"unread_count": unread,
				}); mErr == nil {
					select {
					case client.send <- msg:
					default:
					}
				}
			}
		}

		go h.writePump(client)
		h.readPump(client)
	}
}

func (h *Hub) readPump(c *Client) {
	defer func() {
		h.Unregister(c)
		_ = c.conn.Close()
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
	}()
	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""))
				return
			}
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

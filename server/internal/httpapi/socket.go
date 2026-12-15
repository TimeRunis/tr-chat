package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
)

type event struct {
	Version int       `json:"version"`
	Type    string    `json:"type"`
	ID      string    `json:"eventId"`
	At      time.Time `json:"occurredAt"`
	Data    any       `json:"data"`
}

type client struct {
	userID int64
	send   chan event
	stop   context.CancelFunc
}
type hub struct {
	mu      sync.Mutex
	devices map[int64]map[*client]bool
	users   map[int64]map[*client]bool
	service *chat.Service
	closed  bool
	wg      sync.WaitGroup
}

func newHub(service *chat.Service) *hub {
	return &hub{devices: make(map[int64]map[*client]bool), users: make(map[int64]map[*client]bool), service: service}
}

func (h *hub) online(uid int64) *bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return new(len(h.users[uid]) != 0)
}

func (h *hub) activate(id int64, c *client) bool {
	h.mu.Lock()
	if h.closed || !h.devices[id][c] {
		h.mu.Unlock()
		return false
	}
	first := len(h.users[c.userID]) == 0
	if first {
		h.users[c.userID] = map[*client]bool{}
	}
	h.users[c.userID][c] = true
	h.mu.Unlock()
	if first {
		h.announce(c.userID, true)
	}
	return true
}

// Membership is checked on every transition. Never hold the hub lock during SQL.
func (h *hub) announce(uid int64, online bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	peers, err := h.service.PresencePeers(ctx, uid)
	if err != nil {
		slog.Warn("在线状态通知失败", "error", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || online != (len(h.users[uid]) > 0) {
		return
	}
	data := map[string]any{"userId": strconv.FormatInt(uid, 10), "online": online}
	e := event{1, "presence.changed", uuid.NewString(), time.Now().UTC().Truncate(time.Millisecond), data}
	for _, peer := range peers {
		for c := range h.users[peer] {
			c.enqueue(e)
		}
	}
}

func (h *hub) add(id int64, c *client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.wg.Add(1)
	if h.devices[id] == nil {
		h.devices[id] = map[*client]bool{}
	}
	h.devices[id][c] = true
	return true
}

// Caller holds mu. A revoked session can be detached before its writer exits.
func (h *hub) detach(id int64, c *client) bool {
	delete(h.devices[id], c)
	if len(h.devices[id]) == 0 {
		delete(h.devices, id)
	}
	if !h.users[c.userID][c] {
		return false
	}
	delete(h.users[c.userID], c)
	if len(h.users[c.userID]) > 0 {
		return false
	}
	delete(h.users, c.userID)
	return !h.closed
}

func (h *hub) remove(id int64, c *client) {
	h.mu.Lock()
	last := h.detach(id, c)
	h.mu.Unlock()
	if last {
		h.announce(c.userID, false)
	}
	h.wg.Done()
}

func (h *hub) disconnect(id int64) {
	h.mu.Lock()
	var offline int64
	for c := range h.devices[id] {
		if h.detach(id, c) {
			offline = c.userID
		}
		c.stop()
	}
	h.mu.Unlock()
	if offline != 0 {
		h.announce(offline, false)
	}
}

func (h *hub) shutdown() {
	h.mu.Lock()
	h.closed = true
	for _, clients := range h.devices {
		for c := range clients {
			c.stop()
		}
	}
	h.mu.Unlock()
	h.wg.Wait()
}

func (h *hub) notify(device, eventID int64, kind string, created time.Time, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.devices[device] {
		c.enqueue(event{1, kind, strconv.FormatInt(eventID, 10), created, data})
	}
}

func (c *client) enqueue(e event) {
	select {
	case c.send <- e:
	default:
		c.stop()
	}
}

func (a *API) connect(w http.ResponseWriter, r *http.Request, s chat.Session) {
	token, cookie := credentials(r)
	if cookie && r.Header.Get("Origin") == "" {
		problem(w, 403, "ORIGIN_REJECTED", "缺少浏览器来源")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithDeadline(r.Context(), s.ExpiresAt)
	defer cancel()
	c := &client{userID: s.ID, send: make(chan event, 32), stop: cancel}
	if !a.hub.add(s.DeviceID, c) {
		return
	}
	defer a.hub.remove(s.DeviceID, c)
	// Recheck after registration in case logout raced the upgrade.
	if _, err = a.service.Authenticate(ctx, token); err != nil || !a.hub.activate(s.DeviceID, c) {
		return
	}
	ctx = conn.CloseRead(ctx)
	write := func(e event) error {
		timeout, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		return wsjson.Write(timeout, conn, e)
	}
	if write(event{1, "session.ready", uuid.NewString(), time.Now().UTC().Truncate(time.Millisecond), struct{}{}}) != nil {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.send:
			if ctx.Err() != nil || write(e) != nil {
				return
			}
		case <-ticker.C:
			ping, stop := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Ping(ping)
			stop()
			if err != nil {
				return
			}
		}
	}
}

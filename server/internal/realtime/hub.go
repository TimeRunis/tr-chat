package realtime

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/user"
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

type Hub struct {
	mu      sync.Mutex
	devices map[int64]map[*client]bool
	users   map[int64]map[*client]bool
	service *user.Service
	closed  bool
	wg      sync.WaitGroup
}

func New(service *user.Service) *Hub {
	return &Hub{devices: make(map[int64]map[*client]bool), users: make(map[int64]map[*client]bool), service: service}
}

func (h *Hub) Online(uid int64) *bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return new(len(h.users[uid]) != 0)
}

func (h *Hub) activate(id int64, c *client) bool {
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

// Membership is checked on every transition. Never hold the Hub lock during SQL.
func (h *Hub) announce(uid int64, online bool) {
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

func (h *Hub) add(id int64, c *client) bool {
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
func (h *Hub) detach(id int64, c *client) bool {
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

func (h *Hub) remove(id int64, c *client) {
	h.mu.Lock()
	last := h.detach(id, c)
	h.mu.Unlock()
	if last {
		h.announce(c.userID, false)
	}
	h.wg.Done()
}

func (h *Hub) Disconnect(id int64) {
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

func (h *Hub) Shutdown() {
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

func (h *Hub) Notify(device, eventID int64, kind string, created time.Time, data any) {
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

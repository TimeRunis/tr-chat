package realtime

import (
	"context"
	"net/http"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
)

func (h *Hub) Connect(w http.ResponseWriter, r *http.Request, s auth.Session, token string, accounts *auth.Service) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithDeadline(r.Context(), s.ExpiresAt)
	defer cancel()
	c := &client{userID: s.ID, send: make(chan event, 32), stop: cancel}
	if !h.add(s.DeviceID, c) {
		return
	}
	defer h.remove(s.DeviceID, c)
	// Recheck after registration in case logout raced the upgrade.
	if _, err = accounts.Authenticate(ctx, token); err != nil || !h.activate(s.DeviceID, c) {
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

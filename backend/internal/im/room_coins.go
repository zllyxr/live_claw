package im

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

func roomCoinsChannel(room string) string { return "im:v2:room-coins:" + room }

// Only the cumulative gift value is public. Guest viewers do not join an IM
// conversation or subscribe to a user or room chat channel.
func (h *Handler) roomCoinsSocket(w http.ResponseWriter, r *http.Request) {
	room := r.URL.Query().Get("room")
	if len(room) != 26 {
		http.NotFound(w, r)
		return
	}
	var canonical string
	err := h.service.db.QueryRowContext(r.Context(), `SELECT room_no FROM live_rooms WHERE room_no=? AND status=1`, room).Scan(&canonical)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "room unavailable", http.StatusServiceUnavailable)
		return
	}
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	sub := h.redis.Subscribe(ctx, roomCoinsChannel(canonical))
	defer sub.Close()
	if _, err = sub.Receive(ctx); err != nil {
		return
	}
	events := sub.Channel()
	conn.SetReadLimit(256)
	conn.SetReadDeadline(time.Now().Add(70 * time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(70 * time.Second)) })
	go func() { _, _, _ = conn.ReadMessage(); cancel() }()
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err = conn.WriteJSON(map[string]string{"type": "ready"}); err != nil {
		return
	}
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case event, open := <-events:
			if !open {
				return
			}
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if conn.WriteJSON(map[string]string{"votestotal": event.Payload}) != nil {
				return
			}
		case <-ticker.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		}
	}
}

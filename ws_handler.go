package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ──── WebSocket Connection ────

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type PlayerConn struct {
	Conn     *websocket.Conn
	RoomID   string
	PlayerID int  // 1=host, 2=guest
	Token    string
	mu       sync.Mutex
	alive    bool
}

func (p *PlayerConn) WriteJSON(v any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return p.Conn.WriteJSON(v)
}

func (p *PlayerConn) ReadMessage() ([]byte, error) {
	p.Conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	_, msg, err := p.Conn.ReadMessage()
	return msg, err
}

// ──── Game Hub (Room → Players) ────

type RoomHub struct {
	RoomID string
	Host   *PlayerConn
	Guest  *PlayerConn
	mu     sync.RWMutex
}

var (
	hubs   = make(map[string]*RoomHub)
	hubsMu sync.RWMutex
)

func getOrCreateHub(roomID string) *RoomHub {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	if h, ok := hubs[roomID]; ok {
		return h
	}
	h := &RoomHub{RoomID: roomID}
	hubs[roomID] = h
	return h
}

func (h *RoomHub) RegisterPlayer(p *PlayerConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch p.PlayerID {
	case 1:
		if h.Host != nil {
			return false
		}
		h.Host = p
		// Notify host
		p.WriteJSON(map[string]any{"type": "room_joined", "player": 1, "room_id": h.RoomID})
		return true
	case 2:
		if h.Guest != nil {
			return false
		}
		h.Guest = p
		p.WriteJSON(map[string]any{"type": "room_joined", "player": 2, "room_id": h.RoomID})
		// Notify both: game_start
		if h.Host != nil {
			h.Host.WriteJSON(map[string]any{"type": "opponent_joined", "name": "opponent"})
			h.Host.WriteJSON(map[string]any{"type": "game_start"})
			p.WriteJSON(map[string]any{"type": "opponent_joined", "name": "opponent"})
			p.WriteJSON(map[string]any{"type": "game_start"})
			log.Println("[WS] Game started:", h.RoomID)
		}
		return true
	}
	return false
}

func (h *RoomHub) RemovePlayer(playerID int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch playerID {
	case 1:
		h.Host = nil
		// Notify guest
		if h.Guest != nil {
			h.Guest.WriteJSON(map[string]any{"type": "opponent_disconnect", "player": 1})
			go func() {
				time.Sleep(10 * time.Second)
				h.mu.RLock()
				gone := h.Host == nil
				h.mu.RUnlock()
				if gone && h.Guest != nil {
					h.Guest.WriteJSON(map[string]any{"type": "game_over", "winner": 2, "reason": "disconnect"})
				}
			}()
		}
	case 2:
		h.Guest = nil
		if h.Host != nil {
			h.Host.WriteJSON(map[string]any{"type": "opponent_disconnect", "player": 2})
			go func() {
				time.Sleep(10 * time.Second)
				h.mu.RLock()
				gone := h.Guest == nil
				h.mu.RUnlock()
				if gone && h.Host != nil {
					h.Host.WriteJSON(map[string]any{"type": "game_over", "winner": 1, "reason": "disconnect"})
				}
			}()
		}
	}
}

func (h *RoomHub) Broadcast(msg map[string]any, excludePlayer int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.Host != nil && excludePlayer != 1 {
		h.Host.WriteJSON(msg)
	}
	if h.Guest != nil && excludePlayer != 2 {
		h.Guest.WriteJSON(msg)
	}
}

// ──── WebSocket Handler ────

func handleWebSocket(w http.ResponseWriter, r *http.Request) {
	// Extract room_id from URL: /ws/{room_id}
	roomID := strings.TrimPrefix(r.URL.Path, "/ws/")
	playerStr := r.URL.Query().Get("player")
	token := r.URL.Query().Get("token")

	if roomID == "" || playerStr == "" || token == "" {
		http.Error(w, `{"error":"missing room_id, player, or token"}`, 400)
		return
	}

	var playerID int
	if playerStr == "2" {
		playerID = 2
	} else {
		playerID = 1
	}

	// Validate token
	rtMu.RLock()
	info, ok := roomTokens[token]
	rtMu.RUnlock()
	if !ok || !strings.HasPrefix(info, roomID+":") {
		log.Printf("[WS] invalid token for room %s player %d", roomID, playerID)
		http.Error(w, `{"error":"invalid token"}`, 403)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[WS] upgrade error: %v", err)
		return
	}

	pc := &PlayerConn{
		Conn:     conn,
		RoomID:   roomID,
		PlayerID: playerID,
		Token:    token,
		alive:    true,
	}

	hub := getOrCreateHub(roomID)
	if !hub.RegisterPlayer(pc) {
		pc.WriteJSON(map[string]any{"type": "error", "message": "room full"})
		conn.Close()
		return
	}

	defer func() {
		pc.alive = false
		hub.RemovePlayer(playerID)
		conn.Close()
	}()

	log.Printf("[WS] Player %d connected to room %s", playerID, roomID)

	// Read loop
	for {
		msgBytes, err := pc.ReadMessage()
		if err != nil {
			break
		}

		var msg map[string]any
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			continue
		}

		msgType, _ := msg["type"].(string)

		switch msgType {
		case "ping":
			pc.WriteJSON(map[string]any{"type": "pong"})
		case "ready":
			// Broadcast ready to opponent
			hub.Broadcast(map[string]any{"type": "opponent_ready"}, playerID)
		case "ball_update":
			msg["player"] = playerID
			hub.Broadcast(map[string]any{
				"type": "opponent_ball",
				"player": playerID,
				"x":     msg["x"],
				"y":     msg["y"],
			}, playerID)
		case "death":
			hub.Broadcast(map[string]any{
				"type":  "opponent_death",
				"player": playerID,
				"score": msg["score"],
			}, playerID)
			// Update DB score
			if playerID == 1 {
				DB.Exec("UPDATE rooms SET host_deaths=host_deaths+1, host_score=host_score+? WHERE id=?", msg["score"], roomID)
			} else {
				DB.Exec("UPDATE rooms SET guest_deaths=guest_deaths+1, guest_score=guest_score+? WHERE id=?", msg["score"], roomID)
			}
		case "game_over":
			winner := int(msg["winner"].(float64))
			hub.Broadcast(map[string]any{
				"type":   "game_over",
				"winner": winner,
				"reason": msg["reason"],
			}, 0)
		default:
			log.Printf("[WS] Unknown msg type: %s from player %d", msgType, playerID)
		}
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ───── Room Model ─────

type Room struct {
	ID          string `json:"id"`
	HostDevice  string `json:"host_device"`
	HostName    string `json:"host_name"`
	GuestDevice string `json:"guest_device,omitempty"`
	GuestName   string `json:"guest_name,omitempty"`
	HostScore   int    `json:"host_score"`
	GuestScore  int    `json:"guest_score"`
	HostDeaths  int    `json:"host_deaths"`
	GuestDeaths int    `json:"guest_deaths"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
}

type RoomToken struct {
	RoomID string `json:"room_id"`
	Token  string `json:"token"`
	Player int    `json:"player"`
}

// ───── Token / Room Cache ─────

var (
	roomTokens = make(map[string]string) // token → room_id+":"+player
	rtMu       sync.RWMutex
)

func generateRoomCode() string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0/O/1/I/L
	code := make([]byte, 6)
	for i := range code {
		code[i] = chars[rand.Intn(len(chars))]
	}
	return string(code)
}

func generateToken() string {
	const hex = "abcdef0123456789"
	b := make([]byte, 16)
	for i := range b {
		b[i] = hex[rand.Intn(len(hex))]
	}
	return string(b)
}

// ───── Handlers ─────

// POST /rooms — Create room
func handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID string `json:"device_id"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"bad request"}`, 400)
		return
	}
	if body.DeviceID == "" || body.Name == "" {
		http.Error(w, `{"error":"device_id and name required"}`, 400)
		return
	}

	// Try up to 5 times for unique code
	var roomID string
	for i := 0; i < 5; i++ {
		roomID = generateRoomCode()
		var exists int
		if err := DB.QueryRow("SELECT COUNT(*) FROM rooms WHERE id=?", roomID).Scan(&exists); err != nil || exists > 0 {
			continue
		}
		break
	}

	_, err := DB.Exec(
		"INSERT INTO rooms (id, host_device, host_name, status) VALUES (?, ?, ?, 'waiting')",
		roomID, body.DeviceID, body.Name)
	if err != nil {
		log.Println("[Rooms] create error:", err)
		http.Error(w, `{"error":"server error"}`, 500)
		return
	}

	token := generateToken()
	rtMu.Lock()
	roomTokens[token] = roomID + ":1"
	rtMu.Unlock()

	writeJSON(w, RoomToken{RoomID: roomID, Token: token, Player: 1})
}

// GET /rooms — List waiting rooms
func handleListRooms(w http.ResponseWriter, _ *http.Request) {
	rows, err := DB.Query(
		"SELECT id, host_device, host_name, COALESCE(guest_name,''), host_score, guest_score, status, created_at FROM rooms WHERE status='waiting' ORDER BY created_at DESC LIMIT 50")
	if err != nil {
		http.Error(w, `{"error":"query error"}`, 500)
		return
	}
	defer rows.Close()

	var rooms []Room
	for rows.Next() {
		var r Room
		if err := rows.Scan(&r.ID, &r.HostDevice, &r.HostName, &r.GuestName, &r.HostScore, &r.GuestScore, &r.Status, &r.CreatedAt); err == nil {
			rooms = append(rooms, r)
		}
	}
	if rooms == nil {
		rooms = []Room{}
	}
	writeJSON(w, map[string]any{"rooms": rooms})
}

// GET /rooms/:id — Room detail (extracted from URL path)
func handleGetRoom(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/rooms/")
	if id == "" {
		http.Error(w, `{"error":"missing id"}`, 400)
		return
	}
	var r2 Room
	err := DB.QueryRow(
		"SELECT id, host_device, host_name, COALESCE(guest_name,''), host_score, guest_score, host_deaths, guest_deaths, status, created_at FROM rooms WHERE id=?",
		id).Scan(&r2.ID, &r2.HostDevice, &r2.HostName, &r2.GuestName, &r2.HostScore, &r2.GuestScore, &r2.HostDeaths, &r2.GuestDeaths, &r2.Status, &r2.CreatedAt)
	if err != nil {
		http.Error(w, `{"error":"not found"}`, 404)
		return
	}
	writeJSON(w, r2)
}

// POST /rooms/:id/join — Join room
func handleJoinRoom(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/rooms/")
	id = strings.TrimSuffix(id, "/join")

	var body struct {
		DeviceID string `json:"device_id"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"bad request"}`, 400)
		return
	}

	// Check room exists and is waiting
	var status string
	if err := DB.QueryRow("SELECT status FROM rooms WHERE id=?", id).Scan(&status); err != nil {
		http.Error(w, `{"error":"room not found"}`, 404)
		return
	}
	if status != "waiting" {
		http.Error(w, `{"error":"room is not available"}`, 409)
		return
	}

	_, err := DB.Exec(
		"UPDATE rooms SET guest_device=?, guest_name=?, status='playing' WHERE id=?",
		body.DeviceID, body.Name, id)
	if err != nil {
		http.Error(w, `{"error":"server error"}`, 500)
		return
	}

	token := generateToken()
	rtMu.Lock()
	roomTokens[token] = id + ":2"
	rtMu.Unlock()

	writeJSON(w, RoomToken{RoomID: id, Token: token, Player: 2})
}

// DELETE /rooms/:id — Delete room (host only)
func handleDeleteRoom(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/rooms/")
	token := r.URL.Query().Get("token")
	rtMu.RLock()
	info, ok := roomTokens[token]
	rtMu.RUnlock()
	if !ok || !strings.HasPrefix(info, id+":") || !strings.HasSuffix(info, ":1") {
		http.Error(w, `{"error":"unauthorized"}`, 403)
		return
	}

	DB.Exec("DELETE FROM rooms WHERE id=?", id)
	writeJSON(w, map[string]string{"status": "deleted"})
}

// ───── Games ─────

// POST /sessions — Submit game result
func handleSubmitSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RoomID      string `json:"room_id"`
		HostName    string `json:"host_name"`
		GuestName  string `json:"guest_name"`
		Winner      int    `json:"winner"`
		HostScore   int    `json:"host_score"`
		GuestScore int    `json:"guest_score"`
		HostDeaths  int    `json:"host_deaths"`
		GuestDeaths int   `json:"guest_deaths"`
		Duration    int    `json:"duration_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"bad request"}`, 400)
		return
	}

	_, err := DB.Exec(
		`INSERT INTO game_sessions (room_id, host_name, guest_name, winner, host_score, guest_score, host_deaths, guest_deaths, duration_sec)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		body.RoomID, body.HostName, body.GuestName, body.Winner, body.HostScore, body.GuestScore, body.HostDeaths, body.GuestDeaths, body.Duration)
	if err != nil {
		http.Error(w, `{"error":"server error"}`, 500)
		return
	}

	// Mark room as finished
	DB.Exec("UPDATE rooms SET status='finished' WHERE id=?", body.RoomID)

	// Update leaderboard for both players (using a simplified approach)
	if body.HostName != "" {
		upsertLeaderboard(body.RoomID, body.HostName, body.HostScore, body.Winner == 1)
	}
	if body.GuestName != "" {
		upsertLeaderboard(body.RoomID, body.GuestName, body.GuestScore, body.Winner == 2)
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

func upsertLeaderboard(roomID, name string, score int, won bool) {
	deviceID := fmt.Sprintf("auto_%s_%s", roomID, name)
	DB.Exec(
		`INSERT INTO leaderboard (device_id, player_name, best_score, games_played, games_won)
		VALUES (?, ?, ?, 1, ?)
		ON DUPLICATE KEY UPDATE
			player_name=VALUES(player_name),
			best_score=GREATEST(best_score, VALUES(best_score)),
			games_played=games_played+1,
			games_won=games_won+?`,
		deviceID, name, score, boolToInt(won), boolToInt(won))
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// GET /leaderboard — Top 100
func handleLeaderboard(w http.ResponseWriter, _ *http.Request) {
	rows, err := DB.Query(
		"SELECT player_name, best_score, games_played, games_won FROM leaderboard ORDER BY best_score DESC LIMIT 100")
	if err != nil {
		http.Error(w, `{"error":"query error"}`, 500)
		return
	}
	defer rows.Close()

	type Entry struct {
		Name   string `json:"name"`
		Score  int    `json:"score"`
		Played int    `json:"played"`
		Won    int    `json:"won"`
	}
	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Name, &e.Score, &e.Played, &e.Won); err == nil {
			entries = append(entries, e)
		}
	}
	if entries == nil {
		entries = []Entry{}
	}
	writeJSON(w, map[string]any{"leaderboard": entries})
}

// ───── Cleanup ─────

func startRoomCleanup() {
	go func() {
		for {
			time.Sleep(5 * time.Minute)
			cutoff := time.Now().Add(-5 * time.Minute).Format("2006-01-02 15:04:05")
			result, err := DB.Exec("DELETE FROM rooms WHERE status='waiting' AND updated_at < ?", cutoff)
			if err != nil {
				log.Println("[Cleanup] error:", err)
			} else if n, _ := result.RowsAffected(); n > 0 {
				log.Printf("[Cleanup] removed %d stale rooms", n)
			}
		}
	}()
}

// ───── Helpers ─────

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// GenerateRoomID exports for testing; same as generateRoomCode.
func GenerateRoomID() string { return generateRoomCode() }

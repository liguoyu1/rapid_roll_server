package main

import (
	"log"
	"math/rand"
	"net/http"
	"strings"
	"time"
)

func main() {
	rand.Seed(time.Now().UnixNano())

	// Init MySQL
	if err := InitDB(); err != nil {
		log.Println("[Main] WARN: DB init failed (will retry):", err)
	} else {
		startRoomCleanup()
		log.Println("[Main] DB ready")
	}

	// Routes
	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})

	mux.HandleFunc("/rooms", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimSuffix(r.URL.Path, "/")
		switch {
		case r.Method == "POST" && path == "/rooms":
			handleCreateRoom(w, r)
		case r.Method == "GET" && path == "/rooms":
			handleListRooms(w, r)
		case r.Method == "GET" && strings.HasPrefix(path, "/rooms/") && !strings.Contains(path[len("/rooms/"):], "/"):
			handleGetRoom(w, r)
		case r.Method == "POST" && strings.HasSuffix(path, "/join"):
			handleJoinRoom(w, r)
		case r.Method == "DELETE" && strings.HasPrefix(path, "/rooms/") && !strings.Contains(path[len("/rooms/"):], "/"):
			handleDeleteRoom(w, r)
		default:
			http.Error(w, `{"error":"not found"}`, 404)
		}
	})

	mux.HandleFunc("/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			handleSubmitSession(w, r)
		} else {
			http.Error(w, `{"error":"not found"}`, 404)
		}
	})

	mux.HandleFunc("/leaderboard", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			handleLeaderboard(w, r)
		} else {
			http.Error(w, `{"error":"not found"}`, 404)
		}
	})

	mux.HandleFunc("/ws/", handleWebSocket)

	// Static files (privacy policy, etc.)
	mux.HandleFunc("/privacy", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "static/privacy.html")
	})

	// CORS middleware wrapper
	handler := corsMiddleware(mux)

	port := getEnv("PORT", "8080")
	log.Printf("[Main] Listening on :%s", port)
	if err := http.ListenAndServe(":"+port, handler); err != nil {
		log.Fatalf("[Main] Server error: %v", err)
	}
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == "OPTIONS" {
			w.WriteHeader(200)
			return
		}
		next.ServeHTTP(w, r)
	})
}

package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

var DB *sql.DB

func InitDB() error {
	// Priority order for MySQL connection config:
	// 1. MYSQL_URL — full connection URL (Railway standard)
	// 2. MYSQLHOST + MYSQLUSER + MYSQLPASSWORD + MYSQLDATABASE — individual vars
	// 3. RAILWAY_SERVICE_MYSQL_URL + defaults — Railway internal service DNS
	if mysqlURL := getEnv("MYSQL_URL", ""); mysqlURL != "" {
		return connectDB(parseURL(mysqlURL))
	}

	host := getEnv("MYSQLHOST", "localhost")
	port := getEnv("MYSQLPORT", "3306")
	user := getEnv("MYSQLUSER", "root")
	pass := getEnv("MYSQLPASSWORD", "")
	database := getEnv("MYSQLDATABASE", "rapid_roll")

	// Railway v3 internal: use service-to-service DNS
	if getEnv("RAILWAY_SERVICE_MYSQL_URL", "") != "" {
		host = "mysql.railway.internal"
	}

	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?parseTime=true&charset=utf8mb4",
		user, pass, host, port, database)
	return connectDB(dsn)
}

// parseURL converts mysql://user:pass@host:port/dbname → go-sql-driver DSN.
func parseURL(mysqlURL string) string {
	// mysql://root:password@host:3306/dbname
	// Strip protocol prefix
	if len(mysqlURL) > 8 && mysqlURL[:8] == "mysql://" {
		mysqlURL = mysqlURL[8:]
	}
	// Split on @ to get credentials vs host+db
	at := -1
	for i, c := range mysqlURL {
		if c == '@' {
			at = i
			break
		}
	}
	if at < 0 {
		return mysqlURL + "?parseTime=true&charset=utf8mb4"
	}
	userPass := mysqlURL[:at]
	hostPart := mysqlURL[at+1:]

	// Split hostPart on / to get host:port and dbname
	slash := -1
	for i, c := range hostPart {
		if c == '/' {
			slash = i
			break
		}
	}
	var hostPort, dbname string
	if slash >= 0 {
		hostPort = hostPart[:slash]
		dbname = hostPart[slash+1:]
	} else {
		hostPort = hostPart
		dbname = "railway"
	}

	return fmt.Sprintf("%s@tcp(%s)/%s?parseTime=true&charset=utf8mb4",
		userPass, hostPort, dbname)
}

func connectDB(dsn string) error {
	var err error
	DB, err = sql.Open("mysql", dsn)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}

	DB.SetMaxOpenConns(25)
	DB.SetMaxIdleConns(5)
	DB.SetConnMaxLifetime(5 * time.Minute)

	// Retry ping with backoff (MySQL may take time to start)
	maxRetries := 10
	for i := 0; i < maxRetries; i++ {
		if err = DB.Ping(); err == nil {
			break
		}
		log.Printf("[DB] Ping failed (attempt %d/%d): %v", i+1, maxRetries, err)
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return fmt.Errorf("ping db after %d retries: %w", maxRetries, err)
	}

	if err = createTables(); err != nil {
		return fmt.Errorf("create tables: %w", err)
	}

	log.Println("[DB] Connected:", dsn)
	return nil
}

func createTables() error {
	tables := []string{
		`CREATE TABLE IF NOT EXISTS rooms (
			id VARCHAR(8) PRIMARY KEY,
			host_device VARCHAR(64) NOT NULL,
			host_name VARCHAR(64) NOT NULL,
			guest_device VARCHAR(64) DEFAULT NULL,
			guest_name VARCHAR(64) DEFAULT NULL,
			host_score INT DEFAULT 0,
			guest_score INT DEFAULT 0,
			host_deaths INT DEFAULT 0,
			guest_deaths INT DEFAULT 0,
			status ENUM('waiting','playing','finished') DEFAULT 'waiting',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS game_sessions (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			room_id VARCHAR(8) NOT NULL,
			host_name VARCHAR(64),
			guest_name VARCHAR(64),
			winner INT DEFAULT 0,
			host_score INT,
			guest_score INT,
			host_deaths INT,
			guest_deaths INT,
			duration_sec INT,
			finished_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS leaderboard (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			device_id VARCHAR(64) NOT NULL UNIQUE,
			player_name VARCHAR(64) NOT NULL,
			best_score INT DEFAULT 0,
			games_played INT DEFAULT 0,
			games_won INT DEFAULT 0,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		)`,
	}
	for _, s := range tables {
		if _, err := DB.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

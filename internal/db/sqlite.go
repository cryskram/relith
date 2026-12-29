package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func Open(path string) (*sql.DB, error) {
	if path != ":memory:" {
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	// Relith processes share this file. Taking the write lock when a transaction
	// begins lets busy_timeout cover it; upgrading a read later would fail at once.
	database, err := sql.Open("sqlite", path+"?_txlock=immediate&_pragma=busy_timeout(30000)")
	if err != nil {
		return nil, fmt.Errorf("sql open: %w", err)
	}

	if path != ":memory:" {
		if err := enableWAL(database); err != nil {
			database.Close()
			return nil, err
		}
	}

	pragmas := []string{
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA cache_size=-64000",
		"PRAGMA temp_store=MEMORY",
		"PRAGMA mmap_size=268435456",
	}
	for _, p := range pragmas {
		if _, err := database.Exec(p); err != nil {
			database.Close()
			return nil, fmt.Errorf("exec %s: %w", p, err)
		}
	}

	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	database.SetConnMaxLifetime(0)

	if err := database.Ping(); err != nil {
		database.Close()
		return nil, fmt.Errorf("db ping: %w", err)
	}

	return database, nil
}

// enableWAL retries while another process is doing the same to a new database:
// SQLite reports that conflict at once instead of honouring busy_timeout.
func enableWAL(database *sql.DB) error {
	const attempts, pause = 100, 50 * time.Millisecond
	var mode string
	var err error
	for range attempts {
		err = database.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode)
		if err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") {
			break
		}
		time.Sleep(pause)
	}
	if err != nil {
		return fmt.Errorf("enable WAL: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("WAL mode not enabled (got %q)", mode)
	}
	return nil
}

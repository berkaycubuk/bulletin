package store

import (
	_ "embed"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// migrations are idempotent ALTERs applied after the base schema, so databases
// created by an older binary gain columns added later.
var migrations = []string{
	`ALTER TABLE items ADD COLUMN image_url TEXT NOT NULL DEFAULT ''`,
}

// Store wraps the SQLite database connection.
type Store struct {
	db *sql.DB
}

// DefaultPath returns the default database location, honoring $BULLETIN_DB and XDG.
func DefaultPath() string {
	if p := os.Getenv("BULLETIN_DB"); p != "" {
		return p
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			dir = filepath.Join(home, ".config")
		}
	}
	return filepath.Join(dir, "bulletin", "bulletin.db")
}

// Open opens (creating if needed) the database at path and applies the schema.
func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // sqlite: serialize writes, avoids "database is locked"
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	// Migrate databases created before a column existed. ADD COLUMN errors on
	// an already-present column; that's expected on up-to-date schemas.
	for _, alter := range migrations {
		if _, err := db.Exec(alter); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	return &Store{db: db}, nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// --- Domain types ---

type Feed struct {
	ID               int64
	URL              string
	Title            string
	SiteURL          string
	AddedAt          time.Time
	LastFetched      sql.NullTime
	FetchIntervalMin int
	ETag             string
	LastModified     string
	Status           string
	Error            string
	UnreadCount      int // populated by listing queries
}

type Item struct {
	ID          int64
	FeedID      int64
	FeedTitle   string // joined for display
	FeedURL     string // joined; populated by discovery queries
	FeedSiteURL string // joined; populated by discovery queries
	GUID        string
	Link        string
	Title       string
	Author      string
	ContentHTML string
	Summary     string
	ImageURL    string
	PublishedAt sql.NullTime
	FetchedAt   time.Time
	Read        bool
	Starred     bool
}

type Discovery struct {
	ID        int64
	FeedURL   string
	SiteURL   string
	Title     string
	Score     int
	FirstSeen time.Time
	LastSeen  time.Time
	Status    string
}

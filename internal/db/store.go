package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

// Store manages persistence in SQLite.
type Store struct {
	db *sql.DB
}

// Open opens an SQLite database at the given path.
// It sets busy_timeout and WAL mode pragmas. For in-memory databases (":memory:"),
// it initializes schema automatically. For persistent databases, InitSchema should
// be called explicitly by the daemon lifecycle.
func Open(ctx context.Context, dsn string) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite store: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite store: %w", err)
	}

	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000; PRAGMA journal_mode = WAL;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set pragmas: %w", err)
	}

	if dsn == ":memory:" {
		if err := initSchema(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("initialize store schema: %w", err)
		}
	}

	return &Store{db: db}, nil
}

// OpenInMemory opens an in-memory database for testing.
func OpenInMemory(ctx context.Context) (*Store, error) {
	return Open(ctx, ":memory:")
}

// OpenReadOnly opens an existing SQLite database in read-only mode.
// Read-only connections never acquire write locks or run DDL migrations,
// allowing concurrent execution with the background daemon.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	dsn := path
	if !strings.HasPrefix(dsn, "file:") {
		dsn = fmt.Sprintf("file:%s?mode=ro", path)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open read-only sqlite store: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping read-only sqlite store: %w", err)
	}

	_, _ = db.ExecContext(ctx, "PRAGMA busy_timeout = 5000; PRAGMA query_only = ON;")

	return &Store{db: db}, nil
}

// InitSchema initializes schema tables, indexes, and default settings.
// Should be invoked once during daemon startup.
func (s *Store) InitSchema(ctx context.Context) error {
	return initSchema(ctx, s.db)
}

// DB returns the underlying sql.DB instance for raw queries or migrations.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

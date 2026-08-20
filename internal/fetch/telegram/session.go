package telegram

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/gotd/td/crypto"
	"github.com/gotd/td/session"
	_ "modernc.org/sqlite"
)

// LoadTelethonSession reads a Telethon SQLite .session file and converts it into gotd session.Data.
func LoadTelethonSession(ctx context.Context, sessionPath string) (*session.Data, error) {
	dsn := sessionPath
	if !strings.Contains(dsn, "mode=ro") && !strings.Contains(dsn, ":memory:") {
		if strings.Contains(dsn, "?") {
			dsn += "&mode=ro"
		} else {
			dsn += "?mode=ro"
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open telethon session file: %w", err)
	}
	defer func() { _ = db.Close() }()

	const query = `
	SELECT server_address, port, auth_key
	FROM sessions
	LIMIT 1;
	`

	var (
		serverAddr string
		port       int
		authKey    []byte
	)

	err = db.QueryRowContext(ctx, query).Scan(&serverAddr, &port, &authKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no active session found in %q", sessionPath)
	}
	if err != nil {
		return nil, fmt.Errorf("read sessions table: %w", err)
	}

	if len(authKey) != 256 {
		return nil, fmt.Errorf("invalid auth key length in session: got %d bytes, want 256", len(authKey))
	}

	var key crypto.Key
	copy(key[:], authKey)
	authKeyWithID := key.WithID()

	dc := guessDCFromIP(serverAddr)
	addr := fmt.Sprintf("%s:%d", serverAddr, port)

	return &session.Data{
		DC:        dc,
		Addr:      addr,
		AuthKey:   authKeyWithID.Value[:],
		AuthKeyID: authKeyWithID.ID[:],
	}, nil
}

func guessDCFromIP(ip string) int {
	switch {
	case strings.HasPrefix(ip, "149.154.175.50"):
		return 1
	case strings.HasPrefix(ip, "149.154.167.50") || strings.HasPrefix(ip, "149.154.167.51"):
		return 2
	case strings.HasPrefix(ip, "149.154.175.100"):
		return 3
	case strings.HasPrefix(ip, "149.154.167.91"):
		return 4
	case strings.HasPrefix(ip, "91.108.56.165"):
		return 5
	default:
		return 2
	}
}

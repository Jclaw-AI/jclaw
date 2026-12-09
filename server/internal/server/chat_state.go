package server

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jclaw-AI/jclaw/server/internal/chat/mattermost"
	"github.com/Jclaw-AI/jclaw/server/internal/secret"
)

// ChatStateStore keeps the Mattermost bootstrap state in the settings table,
// encrypted with JCLAW_SECRET_KEY.
type ChatStateStore struct {
	DB  *pgxpool.Pool
	Box *secret.Box
}

const chatStateKey = "chat.mattermost"

// Load implements mattermost.StateStore.
func (c *ChatStateStore) Load(ctx context.Context) (mattermost.State, error) {
	var st mattermost.State
	var raw string
	err := c.DB.QueryRow(ctx, `SELECT value #>> '{}' FROM settings WHERE key = $1`, chatStateKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	plain, err := c.Box.Open(raw)
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal([]byte(plain), &st)
}

// Save implements mattermost.StateStore.
func (c *ChatStateStore) Save(ctx context.Context, st mattermost.State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	sealed, err := c.Box.Seal(string(b))
	if err != nil {
		return err
	}
	v, _ := json.Marshal(sealed)
	_, err = c.DB.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, chatStateKey, v)
	return err
}

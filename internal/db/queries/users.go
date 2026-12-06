package queries

import (
	"context"
	"database/sql"
)

type User struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	CreatedAt    int64  `json:"createdAt"`
}

func CreateUser(ctx context.Context, tx *sql.Tx, id, username, passwordHash string, createdAt int64) error {
	return tx.QueryRowContext(ctx, `INSERT INTO users (id, username, password_hash, created_at)
		SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM users) RETURNING id`,
		id, username, passwordHash, createdAt).Scan(&id)
}

func GetUserByUsername(ctx context.Context, db *sql.DB, username string) (*User, string, error) {
	u := &User{}
	var secret string
	err := db.QueryRowContext(ctx, `SELECT id, username, password_hash, created_at,
		COALESCE((SELECT value FROM settings WHERE key = 'session_secret'), '') FROM users WHERE username = ?`, username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt, &secret)
	if err == sql.ErrNoRows {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return u, secret, nil
}

// InitializeUserSessionSecret provides a signing key for legacy accounts without one.
func InitializeUserSessionSecret(ctx context.Context, db *sql.DB, userID, passwordHash, secret string) (string, error) {
	var current string
	err := db.QueryRowContext(ctx, `INSERT INTO settings (key, value)
		SELECT 'session_secret', ? WHERE EXISTS (SELECT 1 FROM users WHERE id = ? AND password_hash = ?)
		ON CONFLICT(key) DO UPDATE SET value = COALESCE(NULLIF(settings.value, ''), excluded.value)
		RETURNING value`, secret, userID, passwordHash).Scan(&current)
	return current, err
}

func GetUserCount(ctx context.Context, db *sql.DB) (int, error) {
	var count int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count)
	return count, err
}

func UpdateUserPassword(ctx context.Context, tx *sql.Tx, userID, oldHash, oldSecret, newHash string) error {
	return tx.QueryRowContext(ctx, `UPDATE users SET password_hash = ?
		WHERE id = ? AND password_hash = ? AND EXISTS (SELECT 1 FROM settings WHERE key = 'session_secret' AND value = ?)
		RETURNING id`, newHash, userID, oldHash, oldSecret).Scan(&userID)
}

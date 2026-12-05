package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	tokenBytes = 32

	// idleTimeout: maximum inactivity of a session.
	idleTimeout = 12 * time.Hour
	// maxLifetime: absolute lifetime of a session.
	maxLifetime = 7 * 24 * time.Hour
	// touchInterval: minimum interval between two updates of last_seen_at.
	touchInterval = time.Minute
)

// ErrSessionNotFound: unknown or expired session.
var ErrSessionNotFound = errors.New("session not found")

// Session is a valid session, with the account it belongs to.
type Session struct {
	AdminID   int64
	Email     string
	CSRF      string
	ExpiresAt time.Time
}

func randomToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random draw: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken returns the SHA-256 of the token; false if the token is not
// base64url without padding of 32 bytes.
func hashToken(token string) ([]byte, bool) {
	if len(token) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(raw) != tokenBytes {
		return nil, false
	}
	sum := sha256.Sum256([]byte(token))
	return sum[:], true
}

// CreateSession opens a session and returns the cookie token and the CSRF
// token. Only the SHA-256 of the token is stored.
func (s *Store) CreateSession(ctx context.Context, adminID int64) (token, csrf string, err error) {
	token, err = randomToken()
	if err != nil {
		return "", "", fmt.Errorf("creating the session: %w", err)
	}
	csrf, err = randomToken()
	if err != nil {
		return "", "", fmt.Errorf("creating the session: %w", err)
	}
	hash, _ := hashToken(token)
	now := s.now()
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM sessions WHERE last_seen_at < $1 OR created_at < $2`,
		now.Add(-idleTimeout), now.Add(-maxLifetime)); err != nil {
		return "", "", fmt.Errorf("creating the session: purge: %w", err)
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO sessions (token_sha256, admin_id, csrf, created_at, last_seen_at)
		 VALUES ($1, $2, $3, $4, $4)`, hash, adminID, csrf, now); err != nil {
		return "", "", fmt.Errorf("creating the session: %w", err)
	}
	return token, csrf, nil
}

// LookupSession returns the session of the token. An expired session is
// deleted. If touch, last_seen_at is updated, at most once per minute;
// the interface polling passes touch as false so as not to prevent
// expiry after 12 h of inactivity.
func (s *Store) LookupSession(ctx context.Context, token string, touch bool) (Session, error) {
	hash, ok := hashToken(token)
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	var (
		sess              Session
		created, lastSeen time.Time
	)
	err := s.pool.QueryRow(ctx,
		`SELECT s.admin_id, a.email, s.csrf, s.created_at, s.last_seen_at
		   FROM sessions s JOIN admins a ON a.id = s.admin_id
		  WHERE s.token_sha256 = $1`, hash).
		Scan(&sess.AdminID, &sess.Email, &sess.CSRF, &created, &lastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrSessionNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("reading the session: %w", err)
	}

	now := s.now()
	if now.Sub(lastSeen) > idleTimeout || now.Sub(created) > maxLifetime {
		if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_sha256 = $1`, hash); err != nil {
			return Session{}, fmt.Errorf("deleting the expired session: %w", err)
		}
		return Session{}, ErrSessionNotFound
	}
	if touch && now.Sub(lastSeen) >= touchInterval {
		if _, err := s.pool.Exec(ctx,
			`UPDATE sessions SET last_seen_at = $2 WHERE token_sha256 = $1 AND last_seen_at < $2`,
			hash, now); err != nil {
			return Session{}, fmt.Errorf("updating the session: %w", err)
		}
		lastSeen = now
	}
	sess.ExpiresAt = minTime(lastSeen.Add(idleTimeout), created.Add(maxLifetime))
	return sess, nil
}

// DeleteSession deletes the session; an unknown token is not an error.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	hash, ok := hashToken(token)
	if !ok {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_sha256 = $1`, hash); err != nil {
		return fmt.Errorf("deleting the session: %w", err)
	}
	return nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/basalith/basalith/internal/auth"
)

var (
	// ErrAdminExists: an account already has this email.
	ErrAdminExists = errors.New("an administrator already has this email")
	// ErrAdminNotFound: no account has this email.
	ErrAdminNotFound = errors.New("administrator not found")
)

// Admin is a console administrator account.
type Admin struct {
	ID           int64
	Email        string
	PasswordHash string
}

func normalizeEmail(email string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(e, "@") {
		return "", errors.New("invalid email: it must contain an @")
	}
	return e, nil
}

// CreateAdmin creates an account; the password is hashed with argon2id.
func (s *Store) CreateAdmin(ctx context.Context, email, password string) error {
	e, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return fmt.Errorf("creating the administrator: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO admins (email, password_hash) VALUES ($1, $2)`, e, hash)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrAdminExists
	}
	if err != nil {
		return fmt.Errorf("creating the administrator: %w", err)
	}
	return nil
}

// SetAdminPassword replaces the password and revokes all the sessions of the
// account.
func (s *Store) SetAdminPassword(ctx context.Context, email, password string) error {
	e, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return fmt.Errorf("changing the password: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("changing the password: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var id int64
	err = tx.QueryRow(ctx,
		`UPDATE admins SET password_hash = $2 WHERE email = $1 RETURNING id`, e, hash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdminNotFound
	}
	if err != nil {
		return fmt.Errorf("changing the password: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE admin_id = $1`, id); err != nil {
		return fmt.Errorf("changing the password: revoking sessions: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("changing the password: %w", err)
	}
	return nil
}

// AdminByEmail returns the account with this email.
func (s *Store) AdminByEmail(ctx context.Context, email string) (Admin, error) {
	e, err := normalizeEmail(email)
	if err != nil {
		return Admin{}, ErrAdminNotFound
	}
	var a Admin
	err = s.pool.QueryRow(ctx,
		`SELECT id, email, password_hash FROM admins WHERE email = $1`, e).
		Scan(&a.ID, &a.Email, &a.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Admin{}, ErrAdminNotFound
	}
	if err != nil {
		return Admin{}, fmt.Errorf("reading the administrator: %w", err)
	}
	return a, nil
}

// HasAdmin tells whether at least one administrator account exists.
func (s *Store) HasAdmin(ctx context.Context) (bool, error) {
	var ok bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM admins)`).Scan(&ok); err != nil {
		return false, fmt.Errorf("reading administrators: %w", err)
	}
	return ok, nil
}
